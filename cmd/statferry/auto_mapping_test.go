package main

import (
	"bufio"
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/identity"
)

func withoutPortMappings(cfg string) string {
	before, _, _ := strings.Cut(cfg, "\nports:\n")
	return before + "\n"
}

// Seed the pre-plugin wire format without using the current state writer.
func writeLegacyAdoptedState(t *testing.T, dir, endpoint, model, mac, key string, wanSlot int) {
	t.Helper()
	wan := ""
	if wanSlot != 0 {
		wan = fmt.Sprintf(`,"virtual_wan_slot":%d`, wanSlot)
	}
	record := fmt.Sprintf(`{"version":1,"mac":%q,"serial":%q,"model":%q,"inform_url":%q,"session":{"adopted":true,"key":%q,"mode":"gcm","config_version":"fixture-v1"%s}}`,
		mac, strings.ReplaceAll(mac, ":", ""), model, endpoint, key, wan)
	path := writeFixture(t, dir, "identity.json", []byte(record))
	t.Cleanup(func() {
		if current, err := os.ReadFile(path); err != nil || string(current) != record {
			t.Error("legacy adoption record was changed without provisioning")
		}
	})
}

func TestAutomaticConfigOfflineAndSynthetic(t *testing.T) {
	dir, fixture := configFixture(t)
	minimal := withoutPortMappings(fixture)
	for _, tc := range []struct {
		name, extra string
		check       int
	}{
		{"gateway", "report_wan_lease: true\n", 0},
		{"empty ports", "ports: []\n", 0},
		{"snmp", "snmp: {}\n", 1},
		{"ipfix", "ipfix: {}\n", 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, dir, "auto.yaml", []byte(minimal+tc.extra))
			var stdout, stderr bytes.Buffer
			if code := run(context.Background(), []string{"-config", path, "-check"}, &stdout, &stderr); code != tc.check {
				t.Fatalf("offline validation: %d, %s", code, stderr.String())
			}
			if tc.check == 0 {
				stderr.Reset()
				if code := run(context.Background(), []string{"-config", path, "-synthetic"}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "synthetic mode requires explicit ports") {
					t.Fatal("auto mapping allowed in synthetic mode")
				}
			}
		})
	}
	if files, err := os.ReadDir(filepath.Join(dir, "state")); err != nil || len(files) != 0 {
		t.Fatal("offline check created identity state")
	}
}

func TestAutomaticConfigRejectsMissingDefaultBeforeIdentityOrInform(t *testing.T) {
	dir, fixture := configFixture(t)
	var missing atomic.Bool
	missing.Store(true)
	router, ca := automaticRouterFixture(t, &missing)
	writeFixture(t, dir, "ca.pem", ca)
	cfg := strings.Replace(withoutPortMappings(fixture), privateMarker+".example:8729", router, 1)
	path := writeFixture(t, dir, "auto.yaml", []byte(cfg))
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if code := run(ctx, []string{"-config", path}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "automatic mapping failed") || strings.Contains(stderr.String(), privateMarker) || strings.Contains(stderr.String(), router) {
		t.Fatalf("unexpected discovery failure: %d, %s", code, stderr.String())
	}
	if files, err := os.ReadDir(filepath.Join(dir, "state")); err != nil || len(files) != 0 {
		t.Fatal("failed discovery created identity state")
	}
}

func TestMeasuredAutomaticMappingToInform(t *testing.T) {
	for _, companion := range []bool{false, true} {
		t.Run(fmt.Sprintf("companion_%t", companion), func(t *testing.T) {
			const key = "0123456789abcdef0123456789abcdef"
			const gatewayMAC, flexMAC = "02:00:00:00:48:01", "02:00:00:00:48:02"
			dir, fixture := configFixture(t)
			var missing atomic.Bool
			router, ca := automaticRouterFixture(t, &missing)
			writeFixture(t, dir, "ca.pem", ca)
			type port struct {
				Slot      int             `json:"port_idx"`
				TX        *uint64         `json:"tx_bytes"`
				RXPackets *uint64         `json:"rx_packets"`
				Up        *bool           `json:"up"`
				Clients   json.RawMessage `json:"mac_table"`
			}
			type inform struct {
				MAC           string `json:"mac"`
				Model         string `json:"model"`
				ConfigVersion string `json:"cfgversion"`
				Default       *bool  `json:"default"`
				Ports         []port `json:"port_table"`
			}
			msgs := make(chan inform, 64)
			controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path != "/inform" || r.Method != http.MethodPost {
					t.Error("unexpected controller request")
				}
				body, err := io.ReadAll(r.Body)
				if err != nil {
					t.Error(err)
					return
				}
				packet, err := wire.Decode(body, key)
				if err != nil {
					t.Error(err)
					return
				}
				var msg inform
				if err := json.Unmarshal(packet.Payload, &msg); err != nil {
					t.Error(err)
					return
				}
				select {
				case msgs <- msg:
				default:
				}
				w.WriteHeader(http.StatusNoContent)
			}))
			defer controller.Close()
			url := controller.URL + "/inform"
			cfg := strings.Replace(withoutPortMappings(fixture), privateMarker+".example:8729", router, 1)
			cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", url, 1)
			cfg = strings.Replace(cfg, "unifi:\n", "unifi:\n  inform_interval: 5s\n", 1)
			cfg += "polling: {interval: 1s, timeout: 500ms}\n"
			// The saved virtual WAN slot must win over the default 5.
			writeLegacyAdoptedState(t, filepath.Join(dir, "state"), url, "UXGA6AA", gatewayMAC, key, 7)
			var companionMAC string
			if companion {
				lanDir := filepath.Join(dir, "lan")
				if err := os.Mkdir(lanDir, 0700); err != nil {
					t.Fatal(err)
				}
				companionMAC = flexMAC
				writeLegacyAdoptedState(t, lanDir, url, "USWED37", companionMAC, key, 0)
				cfg += fmt.Sprintf("companion:\n  state_dir: %q\n  wired_clients: {untagged_vlan: 1}\n", lanDir)
			}
			path := writeFixture(t, dir, "auto.yaml", []byte(cfg))
			var stdout, stderr bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
			exit := make(chan int, 1)
			go func() { exit <- run(ctx, []string{"-config", path}, &stdout, &stderr) }()
			defer func() {
				cancel()
				if code := <-exit; code != 0 {
					t.Errorf("service exit %d: %s", code, stderr.String())
				}
			}()
			await := func(measured bool) {
				t.Helper()
				gatewayOK, companionOK := false, !companion
				for !gatewayOK || !companionOK {
					select {
					case msg := <-msgs:
						if msg.ConfigVersion != "fixture-v1" || msg.Default == nil || *msg.Default {
							t.Fatal("inform did not resume the legacy adopted session")
						}
						switch msg.MAC {
						case gatewayMAC:
							if msg.Model != "UXGA6AA" {
								t.Fatal("gateway inform changed its model")
							}
							var mapped bool
							for _, row := range msg.Ports {
								if row.Slot == 7 {
									mapped = row.TX != nil
									if mapped && (*row.TX != 13 || row.RXPackets == nil || *row.RXPackets != 0) {
										t.Fatal("missing measured WAN bytes or zero packets")
									}
									if !mapped && row.RXPackets != nil {
										t.Fatal("reported a packet counter without fresh WAN bytes")
									}
								}
								if row.Slot == 5 && row.TX != nil {
									t.Fatal("changed saved WAN slot")
								}
							}
							if mapped != measured {
								continue
							}
							for _, row := range msg.Ports {
								if row.Slot == 1 {
									if companion && row.TX != nil {
										t.Fatal("duplicate aggregate LAN counter")
									}
									if !companion && measured && (row.TX == nil || *row.TX != 17) {
										t.Fatal("missing bridge counter")
									}
									if !measured && row.TX != nil {
										t.Fatal("reported stale bridge counter")
									}
								}
							}
							gatewayOK = true
						case companionMAC:
							if msg.Model != "USWED37" {
								t.Fatal("companion inform changed its model")
							}
							if len(msg.Ports) != 10 {
								continue
							}
							if (msg.Ports[1].TX != nil) != measured {
								continue
							}
							if measured && (*msg.Ports[1].TX != 27 || string(msg.Ports[1].Clients) != `[{"mac":"02:00:00:00:00:24","age":0,"vlan":1,"static":false}]`) {
								t.Fatalf("missing automatic companion slot or bridge client: %+v", msg.Ports[1])
							}
							if !measured && string(msg.Ports[1].Clients) != "[]" {
								t.Fatal("stale client persisted")
							}
							if msg.Ports[0].TX != nil {
								t.Fatal("WAN included in LAN slots")
							}
							companionOK = true
						default:
							t.Fatal("unexpected device identity")
						}
					case <-ctx.Done():
						t.Fatalf("timed out awaiting measurement=%t", measured)
					}
				}
			}
			await(true)
			missing.Store(true)
			await(false)
			missing.Store(false)
			await(true)
		})
	}
}

// The TLS fixture accepts only read-only commands, with exact projections.
// Changing the route table invalidates the running auto mapping.
func automaticRouterFixture(t *testing.T, missing *atomic.Bool) (string, []byte) {
	t.Helper()
	return automaticRouterFixtureWithInventory(t, missing, false)
}

func automaticRouterFixtureWithInventory(t *testing.T, missing *atomic.Bool, full bool) (string, []byte) {
	t.Helper()
	return mappingRouterFixture(t, missing, full, "", false, "")
}

func mappingRouterFixture(t *testing.T, missing *atomic.Bool, full bool, bridgedPort string, bridgedDefault bool, fault string, observed ...func([]string)) (string, []byte) {
	t.Helper()
	return mappingRouterFixtureWithReplies(t, missing, full, bridgedPort, bridgedDefault, fault, nil, observed...)
}
func mappingRouterFixtureWithReplies(t *testing.T, missing *atomic.Bool, full bool, bridgedPort string, bridgedDefault bool, fault string, override func([]string) ([][]string, bool), observed ...func([]string)) (string, []byte) {

	t.Helper()
	return routerTLSFixtureMode(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if !serveRouterSteps(t, conn, reader, measuredPollSteps("")[:1]) {
			return
		}
		if err := conn.SetDeadline(time.Time{}); err != nil {
			return
		}
		for {
			request, err := readFixtureSentence(reader)
			if err != nil {
				return
			}
			for _, observe := range observed {
				observe(request)
			}
			steps := []routerStep{
				{[]string{"/system/resource/print", "=.proplist=cpu-load,total-memory,free-memory,uptime,board-name"}, [][]string{{"!re", "=cpu-load=41", "=total-memory=2048", "=free-memory=512", "=uptime=2m53s", "=board-name=RB5009UPr+S+IN"}, {"!done"}}},
				{[]string{"/interface/print", "=stats=", "=.proplist=name,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,rx-drop,tx-drop"}, [][]string{
					{"!re", "=name=wan-test", "=running=true", "=rx-byte=23", "=tx-byte=13", "=rx-packet=0"},
					{"!re", "=name=lan-test", "=running=true", "=rx-byte=15", "=tx-byte=17"},
					{"!re", "=name=renamed-lan", "=running=true", "=rx-byte=10", "=tx-byte=27"},
					{"!done"},
				}},
				{[]string{"/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled"}, [][]string{
					{"!re", "=.id=*1", "=name=wan-test", "=default-name=ether1", "=running=true"},
					{"!re", "=.id=*2", "=name=renamed-lan", "=default-name=ether2", "=running=true"},
					{"!done"},
				}},
				{[]string{"/interface/bridge/port/print", "=.proplist=bridge,interface,disabled,invalid"}, [][]string{{"!re", "=bridge=lan-test", "=interface=renamed-lan"}, {"!done"}}},
				{[]string{"/interface/bridge/print", "=.proplist=name,disabled,invalid"}, [][]string{{"!re", "=name=lan-test", "=disabled=false"}, {"!done"}}},
				{[]string{"/interface/bridge/host/print", "=.proplist=bridge,on-interface,mac-address,vid,dynamic,local,disabled,invalid"}, [][]string{{"!re", "=bridge=lan-test", "=on-interface=renamed-lan", "=mac-address=02:00:00:00:00:24", "=dynamic=true"}, {"!done"}}},
				{[]string{"/ip/arp/print", "=.proplist=address,mac-address,interface,vrf,status,complete,disabled,invalid,published"}, [][]string{{"!done"}}},
				wiredDHCPServerStep("", nil),
				netwatchConfigStep(nil),
				{[]string{"/ip/dhcp-client/print", "=.proplist=interface,status,disabled,address", "?interface=wan-test"}, [][]string{{"!done"}}},
				emptyLLDPStep(), emptySTPStep(),
				{[]string{"/system/health/print", "=.proplist=name,value,type"}, [][]string{{"!done"}}},
			}
			if fault == "gateway-lease-fixture" || fault == "gateway-lease-denied" || fault == "ownership-companion-fixture" {
				for i := range steps {
					if steps[i].request[0] != "/ip/dhcp-client/print" {
						continue
					}
					if fault == "gateway-lease-denied" {
						steps[i].replies = [][]string{{"!trap", "=message=fixture denied optional WAN lease"}, {"!done"}}
					} else {
						steps[i].replies = [][]string{{"!re", "=interface=wan-test", "=status=bound", "=disabled=false", "=address=1.1.1.15/24"}, {"!done"}}
					}
				}
			}
			if fault == "ownership-fixture" || fault == "ownership-companion-fixture" {
				steps[6].replies = [][]string{{"!re", "=interface=lan-test", "=vrf=main", "=status=reachable", "=complete=true", "=address=192.0.2.24", "=mac-address=02:00:00:00:00:24"}, {"!done"}}
				steps[5].replies = append(steps[5].replies[:1],
					[]string{"!re", "=bridge=lan-test", "=on-interface=renamed-lan", "=mac-address=02:00:00:00:00:27", "=dynamic=true"},
					// Contradictory/stale FDB says bridge member, but current mapping
					// confirms ether3 is an up physical port outside the bridge.
					[]string{"!re", "=bridge=lan-test", "=on-interface=ether3", "=mac-address=02:00:00:00:00:28", "=dynamic=true"},
					[]string{"!done"})
			}
			if fault == "ownership-companion-fixture" {
				steps = append(steps, routerStep{[]string{"/ip/address/print", "=.proplist=address,interface,actual-interface,disabled,invalid", "?interface=lan-test"}, [][]string{{"!re", "=interface=lan-test", "=actual-interface=lan-test", "=address=192.0.2.1/24", "=disabled=false", "=invalid=false"}, {"!done"}}})
				rows := steps[5].replies[:len(steps[5].replies)-1]
				rows = append(rows, []string{"!re", "=bridge=lan-test", "=on-interface=renamed-lan", "=mac-address=02:00:00:00:00:29", "=dynamic=true"})
				steps[5].replies = append(rows, []string{"!done"})
			}
			if full {
				steps[2].replies[0][3] = "=default-name=sfp-sfpplus1"
				rows := steps[1].replies[:len(steps[1].replies)-1]
				inventory := steps[2].replies[:len(steps[2].replies)-1]
				for _, n := range []int{1, 3, 4, 5, 6, 7, 8} {
					name := fmt.Sprintf("ether%d", n)
					rows = append(rows, []string{"!re", "=name=" + name, "=running=true", "=rx-byte=20", fmt.Sprintf("=tx-byte=%d", 100+n)})
					inventory = append(inventory, []string{"!re", fmt.Sprintf("=.id=*%X", n+10), "=name=" + name, "=default-name=" + name, "=running=true"})
				}
				steps[1].replies = append(rows, []string{"!done"})
				steps[2].replies = append(inventory, []string{"!done"})
				steps = append(steps, routerStep{[]string{"/interface/ethernet/monitor", "=numbers=*1", "=once=", "=.proplist=name,status,rate,full-duplex,sfp-module-present,sfp-rx-power,sfp-tx-power,sfp-temperature,sfp-vendor-name"}, [][]string{{"!re", "=name=wan-test", "=status=link-ok", "=rate=1Gbps", "=full-duplex=true", "=sfp-module-present=true", "=sfp-rx-power=-21", "=sfp-tx-power=-6", "=sfp-temperature=42", "=sfp-vendor-name=Fixture"}, {"!done"}}})
			}
			if fault == "ownership-companion-fixture" {
				steps = append(steps, routerStep{[]string{"/interface/ethernet/monitor", "=numbers=*2,*1", "=once=", "=.proplist=name,status,rate,full-duplex,sfp-module-present,sfp-rx-power,sfp-tx-power,sfp-temperature,sfp-vendor-name"}, [][]string{{"!done"}}})
			}
			if full && bridgedPort == "" && len(observed) > 0 {
				// The compact source doctor uses the same optional physical capability
				// probes as the existing standalone doctor; never imply wired clients.
				steps = append(steps,
					routerStep{[]string{"/interface/ethernet/monitor", "=numbers=*B,*D,*E,*F,*10,*11,*12,*2,*1", "=once=", "=.proplist=name,status,rate,full-duplex,sfp-module-present,sfp-rx-power,sfp-tx-power,sfp-temperature,sfp-vendor-name"}, [][]string{{"!done"}}},
					routerStep{[]string{"/interface/ethernet/poe/print", "=.proplist=.id,name,poe-out"}, [][]string{{"!done"}}},
				)
			}
			if bridgedPort != "" {
				if !missing.Load() {
					rows := steps[3].replies[:1]
					bridgeRow := []string{"!re", "=bridge=lan-test", "=interface=" + bridgedPort}
					if fault == "disabled" {
						bridgeRow = append(bridgeRow, "=disabled=true")
					}
					rows = append(rows, bridgeRow)
					switch fault {
					case "duplicate member":
						rows = append(rows, []string{"!re", "=bridge=other-test", "=interface=" + bridgedPort})
					case "logical member":
						rows = append(rows, []string{"!re", "=bridge=lan-test", "=interface=bond-test"})
					}
					steps[3].replies = append(rows, []string{"!done"})
				}
				if fault == "duplicate factory port" {
					rows := steps[2].replies[:len(steps[2].replies)-1]
					steps[2].replies = append(rows, []string{"!re", "=.id=*99", "=name=ether1-copy", "=default-name=ether1", "=running=true"}, []string{"!done"})
				}
				steps[5].replies = append(steps[5].replies[:1],
					[]string{"!re", "=bridge=lan-test", "=on-interface=" + bridgedPort, "=mac-address=02:00:00:00:00:25", "=dynamic=true"},
					[]string{"!re", "=bridge=lan-test", "=on-interface=ether8", "=mac-address=02:00:00:00:00:26", "=dynamic=true"},
					[]string{"!done"})
				steps = append(steps,
					routerStep{[]string{"/interface/ethernet/monitor", "=numbers=*B,*D,*E,*F,*10,*11,*12,*2,*1", "=once=", "=.proplist=name,status,rate,full-duplex,sfp-module-present,sfp-rx-power,sfp-tx-power,sfp-temperature,sfp-vendor-name"}, [][]string{{"!done"}}},
					routerStep{[]string{"/interface/ethernet/poe/print", "=.proplist=.id,name,poe-out"}, [][]string{{"!done"}}},
				)
			}
			extended := steps[2]
			extended.request = []string{"/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled,loop-protect-status"}
			steps = append(steps, extended)
			var routes [][]string
			if bridgedDefault {
				routes = [][]string{{"!re", "=dst-address=0.0.0.0/0", "=routing-table=main", "=active=true", "=immediate-gw=192.0.2.1%lan-test"}}
			} else if bridgedPort == "" && !missing.Load() {
				routes = [][]string{{"!re", "=dst-address=0.0.0.0/0", "=routing-table=main", "=active=true", "=immediate-gw=192.0.2.1%wan-test"}}
			}
			if bridgedPort != "" && request[0] == "/ip/route/print" {
				t.Errorf("explicit L2 mapping queried routes despite available physical bridge data")
			}
			if fault == "ownership-companion-fixture" && !missing.Load() {
				routes = append(routes, []string{"!re", "=dst-address=192.0.2.0/24", "=routing-table=main", "=active=true", "=immediate-gw=lan-test"})
			}
			steps = append(steps, activeRoutesStep(routes))
			var replies [][]string
			handled := false
			if override != nil {
				replies, handled = override(request)
			}
			if !handled {
				i := slices.IndexFunc(steps, func(step routerStep) bool { return slices.Equal(step.request, request) })
				if i < 0 {
					t.Errorf("unexpected RouterOS command: %v", request)
					return
				}
				replies = steps[i].replies
			}
			for _, reply := range replies {
				var encoded []byte
				for _, word := range reply {
					encoded = append(append(encoded, byte(len(word))), word...)
				}
				encoded = append(encoded, 0)
				if _, err := conn.Write(encoded); err != nil {
					return
				}
			}
		}
	}, override != nil)
}

func TestAutomaticLayoutFreshAdoptAndRestart(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	dir, fixture := configFixture(t)
	var missing atomic.Bool
	router, ca := automaticRouterFixture(t, &missing)
	writeFixture(t, dir, "ca.pem", ca)
	type message struct {
		MAC     string `json:"mac"`
		Default bool   `json:"default"`
	}
	messages := make(chan message, 16)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		for _, auth := range []string{key, wire.DefaultKey} {
			packet, err := wire.Decode(body, auth)
			if err != nil {
				continue
			}
			var msg message
			if err := json.Unmarshal(packet.Payload, &msg); err != nil {
				continue
			}
			if msg.Default && auth == wire.DefaultKey {
				reply := wire.Packet{MAC: packet.MAC, Payload: []byte(`{"_type":"cmd","cmd":"adopt","key":"` + key + `"}`)}
				encoded, err := reply.Encode(auth)
				if err != nil {
					t.Error(err)
					return
				}
				_, _ = w.Write(encoded)
			} else if !msg.Default && auth == key {
				w.WriteHeader(http.StatusNoContent)
			} else {
				t.Error("unexpected fixture adoption state")
			}
			messages <- msg
			return
		}
		t.Error("could not decode fixture inform")
	}))
	defer controller.Close()
	url := controller.URL + "/inform"
	cfg := strings.Replace(withoutPortMappings(fixture), privateMarker+".example:8729", router, 1)
	cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", url, 1)
	cfg = strings.Replace(cfg, "unifi:\n", "unifi:\n  inform_interval: 5s\n", 1)
	cfg += "polling: {interval: 1s, timeout: 500ms}\n"
	path := writeFixture(t, dir, "auto.yaml", []byte(cfg))
	var adoptedMAC string
	for i := 0; i < 2; i++ {
		ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
		exit := make(chan int, 1)
		var stdout, stderr bytes.Buffer
		go func() { exit <- run(ctx, []string{"-config", path}, &stdout, &stderr) }()
		for {
			select {
			case msg := <-messages:
				if msg.Default {
					if i == 1 {
						t.Error("automatic restart attempted readoption")
					}
					continue
				}
				if i == 0 {
					adoptedMAC = msg.MAC
				} else if msg.MAC != adoptedMAC {
					t.Error("automatic restart changed identity")
				}
			case <-ctx.Done():
				t.Error("fresh adoption/restart did not send adopted inform")
			}
			break
		}
		cancel()
		if code := <-exit; code != 0 {
			t.Fatalf("service failed: %d, %s", code, stderr.String())
		}
	}
	// Simulate an older adopted identity with no automatic-layout proof.
	// This state must not silently assume the old YAML used slot 5.
	store, err := identity.Open(filepath.Join(dir, "state"), url)
	if err != nil {
		t.Fatal(err)
	}
	before := store.Current()
	if before.Session.VirtualWANSlot != 0 {
		t.Fatal("fixture unexpectedly assigned a controller WAN slot")
	}
	if err := store.ClearAutomaticWANLayout(); err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	if code := run(ctx, []string{"-config", path}, &stdout, &stderr); code != 1 || !strings.Contains(stderr.String(), "retain explicit ports") {
		t.Fatalf("legacy mapping not refused: %d, %s", code, stderr.String())
	}
	if len(messages) != 0 {
		t.Fatal("legacy unknown layout sent inform")
	}
	store, err = identity.Open(filepath.Join(dir, "state"), url)
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if store.Current() != before {
		t.Fatal("failed legacy conversion changed identity")
	}
}
