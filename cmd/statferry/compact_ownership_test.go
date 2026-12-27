package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"
	"statferry/internal/profile"
)

func TestCompactPreferredClientOwnershipBidirectionalWireACK(t *testing.T) {
	testCompactPreferredClientOwnership(t, false, false)
}
func TestCompactGatewayCompanionPreferredClientOwnershipBidirectionalWireACK(t *testing.T) {
	testCompactPreferredClientOwnership(t, true, false)
}
func TestCompactConntrackOptInWithoutNativeLANProofRemainsInactive(t *testing.T) {
	testCompactPreferredClientOwnership(t, true, true)
}
func testCompactPreferredClientOwnership(t *testing.T, paired, accounting bool) {
	const disputed = "02:00:00:00:00:24"
	const healthy = "02:00:00:00:00:27"
	const key = "0123456789abcdef0123456789abcdef"
	var missing atomic.Bool
	fault := "ownership-fixture"
	if paired {
		fault = "ownership-companion-fixture"
	}
	router, routerCA := mappingRouterFixture(t, &missing, true, "", false, fault, func(words []string) {
		if accounting && (words[0] == "/ip/firewall/connection/print" || words[0] == "/ip/settings/print") {
			t.Error("conntrack query issued without native LAN proof")
		}
	})
	var phase atomic.Int32
	var refuseRouter, refusePVE atomic.Bool
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken=lab@pve!audit=12345678-1234-1234-1234-123456789abc" {
			t.Error("invalid PVE request")
			w.WriteHeader(403)
			return
		}
		p := phase.Load()
		var body string
		switch r.URL.Path {
		case "/api2/json/nodes":
			body = `[{"node":"a","status":"online"}]`
		case "/api2/json/access/permissions":
			body = `{"/nodes/a":{"Sys.Audit":1}}`
		case "/api2/json/version":
			body = `{"version":"9.3.1"}`
		case "/api2/json/cluster/metrics/export":
			if r.URL.Query().Get("node-list") != "a" {
				t.Error("unexpected aggregate node")
			}
			w.WriteHeader(http.StatusForbidden)
			return
		case "/api2/json/nodes/a/network/vmbr0":
			w.WriteHeader(http.StatusForbidden)
			return
		case "/api2/json/nodes/a/status":
			body = `{"pveversion":"pve-manager/9.3.1/x","uptime":1000}`
		case "/api2/json/nodes/a/qemu":
			if p == 0 {
				body = "[]"
			} else if p < 3 {
				body = `[{"vmid":100,"status":"running"}]`
			} else {
				body = `[{"vmid":100,"status":"stopped"}]`
			}
		case "/api2/json/nodes/a/lxc":
			body = "[]"
		case "/api2/json/nodes/a/qemu/100/status/current":
			if p < 3 {
				body = `{"vmid":100,"status":"running","qmpstatus":"running"}`
			} else {
				body = `{"vmid":100,"status":"stopped"}`
			}
		case "/api2/json/nodes/a/qemu/100/config":
			body = `{"net0":"virtio=02:00:00:00:00:24,bridge=vmbr0"}`
		default:
			t.Error("unexpected PVE access")
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, body)
	}))
	defer pve.Close()
	var mu sync.Mutex
	latest := map[string]map[string]bool{}
	adopts := map[string]int{}
	devices := map[string]string{}
	linked := map[string]bool{}
	wanMeasured, lanAssociationMeasured := false, false
	routerRejected, pveRejected, pveWithheld, routerWithheld := 0, 0, 0, 0
	var controllerURL atomic.Value
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		packet, err := wire.Decode(body, key)
		if err != nil {
			packet, err = wire.Decode(body, wire.DefaultKey)
		}
		if err != nil {
			t.Error("invalid wire frame")
			return
		}
		var msg map[string]any
		if json.Unmarshal(packet.Payload, &msg) != nil {
			t.Error("invalid JSON")
			return
		}
		model, _ := msg["model"].(string)
		if model != profile.Flex25G8PoE && model != profile.Switch48G2 && !(paired && model == profile.GatewayFiber) {
			t.Error("unexpected device")
			return
		}
		mu.Lock()
		defer mu.Unlock()
		mac, _ := msg["mac"].(string)
		if devices[model] != "" && devices[model] != mac {
			t.Error("device identity changed")
		}
		devices[model] = mac
		if paired && model == profile.Flex25G8PoE && mac != "02:00:00:00:00:2a" {
			t.Error("wrong companion binding")
		}
		if paired && model == profile.Switch48G2 && mac != "02:00:00:00:00:29" {
			t.Error("wrong bridge binding")
		}
		if msg["default"] == true {
			adopts[model]++
			reply := wire.Packet{MAC: packet.MAC, Payload: []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, key, controllerURL.Load().(string)))}
			encoded, _ := reply.Encode(wire.DefaultKey)
			w.Write(encoded)
			return
		}
		rows, ok := msg["port_table"].([]any)
		if !ok {
			t.Error("missing port table")
			return
		}
		found := map[string]bool{}
		if paired && model == profile.GatewayFiber {
			if table, ok := msg["if_table"].([]any); ok {
				for _, raw := range table {
					w := raw.(map[string]any)
					if w["ip"] == "1.1.1.15" && w["rx_bytes"] == float64(23) && w["tx_bytes"] == float64(13) {
						wanMeasured = true
					}
					if w["name"] == "eth5" {
						if w["ip"] != "192.0.2.1" || w["netmask"] != "255.255.255.0" || w["up"] != true || w["mac"] != mac || msg["ip"] != "192.0.2.2" || w["rx_bytes"] != nil || w["tx_bytes"] != nil || w["speed"] != nil {
							t.Error("incorrect logical LAN association")
						} else {
							lanAssociationMeasured = true
						}
					}
				}
			}
		}
		if paired && (model == profile.GatewayFiber || model == profile.Flex25G8PoE) {
			peer := profile.GatewayFiber
			localSlot := float64(10)
			if model == profile.GatewayFiber {
				peer = profile.Flex25G8PoE
				localSlot = 6
			}
			lldp, _ := msg["lldp_table"].([]any)
			for _, raw := range lldp {
				r := raw.(map[string]any)
				if r["chassis_id"] == devices[peer] && r["local_port_idx"] == localSlot && r["chassis_descr"] == "StatFerry logical uplink" {
					linked[model] = true
				}
			}
			for _, raw := range rows {
				r := raw.(map[string]any)
				if r["port_idx"] == localSlot && r["speed"] != nil {
					t.Error("fabricated logical uplink speed")
				}
				if model == profile.GatewayFiber && r["rx_bytes"] == float64(15) {
					t.Error("duplicate aggregate LAN counter")
				}
			}
		}
		for _, raw := range rows {
			row := raw.(map[string]any)
			table, _ := row["mac_table"].([]any)
			for _, entry := range table {
				m := entry.(map[string]any)["mac"].(string)
				if found[m] {
					t.Error("duplicate client row in one frame")
				}
				found[m] = true
				if m != disputed && m != healthy {
					t.Error("unexpected client MAC")
				}
				if m == disputed && entry.(map[string]any)["ip"] != "192.0.2.24" {
					t.Error("fresh same-MAC RouterOS IPv4 did not survive ownership transfer")
				}
				if model == profile.Switch48G2 && entry.(map[string]any)["static"] != true {
					t.Error("PVE row lost logical provenance")
				}
			}
		}
		if model == profile.Flex25G8PoE && refuseRouter.Load() && !found[disputed] && found[healthy] {
			routerRejected++
			if routerRejected%2 == 1 {
				w.WriteHeader(404)
			} else {
				w.WriteHeader(204)
			}
			return
		}
		if model == profile.Switch48G2 && refusePVE.Load() && !found[disputed] {
			pveRejected++
			if pveRejected%2 == 1 {
				w.WriteHeader(404)
			} else {
				w.WriteHeader(204)
			}
			return
		}
		if model == profile.Switch48G2 && refuseRouter.Load() && !found[disputed] {
			pveWithheld++
		}
		if model == profile.Flex25G8PoE && refusePVE.Load() && !found[disputed] && found[healthy] {
			routerWithheld++
		}
		for other, old := range latest {
			if other != model {
				for mac := range found {
					if old[mac] {
						t.Error("overlapping accepted cross-source client ownership")
					}
				}
			}
		}
		latest[model] = found
		reply := wire.Packet{MAC: packet.MAC, Payload: []byte(`{"_type":"setstate","cfgversion":"fixture"}`)}
		encoded, _ := reply.Encode(key)
		w.Write(encoded)
	}))
	defer controller.Close()
	controllerURL.Store(controller.URL + "/inform")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	rca := writeFixture(t, dir, "router-ca", routerCA)
	pca := writeFixture(t, dir, "pve-ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	pass := writeFixture(t, dir, "pass", []byte(privateMarker))
	secret := writeFixture(t, dir, "pve-secret", []byte("12345678-1234-1234-1234-123456789abc"))
	body := fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 1s, timeout: 500ms}
controller: {inform_url: %s, client_ownership: pve-preferred}
sources:
  router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id: %q, secret_file: %s}
    mode: switch
    wired_clients: {untagged_vlan: 1}
  pve:
    kind: proxmox
    native_vlan: 1
    endpoint: %s
    ca_file: %s
    auth: {id: 'lab@pve!audit', secret_file: %s}
`, filepath.Join(dir, "state"), controllerURL.Load(), router, rca, privateMarker, pass, pve.URL, pca, secret)
	if paired {
		body = strings.Replace(body, "    mode: switch\n    wired_clients: {untagged_vlan: 1}", "    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:2a', wired_clients: {untagged_vlan: 1}}", 1)
		body += "    node_overrides:\n      a:\n        bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:29'}\n"
	}
	if accounting {
		body = strings.Replace(body, "    mode: gateway", "    mode: gateway\n    client_accounting: conntrack-observed", 1)
		body = strings.Replace(body, "client_ownership: pve-preferred}", "client_ownership: pve-preferred, api: {endpoint: "+pve.URL+"/proxy/network/integration, key_file: "+secret+", ca_file: "+pca+"}}", 1)
	}
	path := writeFixture(t, dir, "compact.yaml", []byte(body))
	var out, logs bytes.Buffer
	count := 2
	if paired {
		count = 3
	}
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &logs); code != 0 || !strings.Contains(out.String(), fmt.Sprintf("Wired client forwarding read: %d eligible downstream candidates", count)) {
		t.Fatalf("wired doctor %d: %s", code, out.String())
	}
	if accounting && !strings.Contains(out.String(), "no connection rows queried") {
		t.Fatal("doctor did not disclose inactive accounting")
	}
	if _, err := os.Stat(filepath.Join(dir, "state")); !os.IsNotExist(err) {
		t.Fatal("doctor created state")
	}
	mu.Lock()
	if len(adopts) != 0 {
		t.Error("doctor informed")
	}
	mu.Unlock()
	out.Reset()
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"-config", path}, &out, &logs) }()
	wait := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(23 * time.Second)
		for {
			mu.Lock()
			ok := check()
			mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				cancel()
				<-done
				t.Fatalf("ownership observation timeout; phase %d", phase.Load())
			}
			time.Sleep(40 * time.Millisecond)
		}
	}
	wait(func() bool { return latest[profile.Flex25G8PoE][disputed] && latest[profile.Flex25G8PoE][healthy] })
	refuseRouter.Store(true)
	phase.Store(1)
	// Two distinct rejected HTTP outcomes and a contemporary PVE withheld
	// frame: this proves the exact accepted omission gate, not only delay.
	wait(func() bool { return routerRejected >= 2 && pveWithheld >= 1 && !latest[profile.Switch48G2][disputed] })
	refuseRouter.Store(false)
	phase.Store(2)
	wait(func() bool {
		return latest[profile.Switch48G2][disputed] && !latest[profile.Flex25G8PoE][disputed] && latest[profile.Flex25G8PoE][healthy]
	})
	refusePVE.Store(true)
	phase.Store(3)
	wait(func() bool { return pveRejected >= 2 && routerWithheld >= 1 && !latest[profile.Flex25G8PoE][disputed] })
	refusePVE.Store(false)
	phase.Store(4)
	wait(func() bool {
		return latest[profile.Flex25G8PoE][disputed] && latest[profile.Flex25G8PoE][healthy] && !latest[profile.Switch48G2][disputed]
	})
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("mixed ownership runtime exited %d: %s", code, logs.String())
	}
	mu.Lock()
	defer mu.Unlock()
	if paired && (adopts[profile.GatewayFiber] != 1 || !linked[profile.GatewayFiber] || !linked[profile.Flex25G8PoE] || !wanMeasured || !lanAssociationMeasured) {
		t.Error("paired gateway missing reciprocal logical topology")
	}
	if adopts[profile.Flex25G8PoE] != 1 || adopts[profile.Switch48G2] != 1 {
		t.Error("identity re-adopted during client handoff")
	}
	if accounting && !strings.Contains(logs.String(), "optional observed accounting configured") {
		t.Fatal("runtime did not disclose optional accounting scope")
	}
	if strings.Contains(logs.String(), privateMarker) {
		t.Fatal("credential leaked")
	}
}
