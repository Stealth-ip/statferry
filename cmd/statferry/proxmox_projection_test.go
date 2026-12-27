package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"
)

func TestProxmoxProjectionAdoptionOutageAndRestart(t *testing.T) {
	t.Parallel()
	testProxmoxProjectionAdoptionOutageAndRestart(t, "")
}
func TestProxmoxDeclaredBridgeIdentityWireAndRestart(t *testing.T) {
	t.Parallel()
	testProxmoxProjectionAdoptionOutageAndRestart(t, "00:00:5e:00:53:77")
}
func testProxmoxProjectionAdoptionOutageAndRestart(t *testing.T, explicit string) {
	const sessionKey = "0123456789abcdef0123456789abcdef"
	var phase atomic.Int32
	var runtimeReads atomic.Int32
	startedAt := time.Now()
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken=lab@pve!audit=12345678-1234-1234-1234-123456789abc" {
			t.Error("unexpected request")
			w.WriteHeader(403)
			return
		}
		current := phase.Load()
		if current == 3 {
			w.WriteHeader(403)
			fmt.Fprint(w, privateMarker)
			return
		}
		var body string
		switch r.URL.RequestURI() {
		case "/api2/json/version":
			body = `{"version":"9.3.1"}`
		case "/api2/json/nodes/lab-node/network/vmbr0":
			body = `{"type":"bridge","method":"static","cidr":"192.0.2.10/24","address":"192.0.2.10"}`
		case "/api2/json/nodes/lab-node/status":
			body = fmt.Sprintf(`{"pveversion":"pve-manager/9.3.1/example","uptime":%d}`, 86421+int(time.Since(startedAt).Seconds()))
		case "/api2/json/nodes/lab-node/qemu":
			switch current {
			case 1:
				body = `[{"vmid":100,"status":"stopped"}]`
			case 2:
				body = `[{"vmid":102,"status":"running"}]`
			default:
				body = `[{"vmid":100,"status":"running"}]`
			}
		case "/api2/json/nodes/lab-node/lxc":
			if current == 0 {
				body = `[{"vmid":101,"status":"running"}]`
			} else {
				body = `[{"vmid":101,"status":"stopped"}]`
			}
		case "/api2/json/nodes/lab-node/qemu/100/status/current":
			if current == 1 {
				body = `{"vmid":100,"status":"stopped"}`
			} else {
				body = fmt.Sprintf(`{"vmid":100,"status":"running","qmpstatus":"running","pid":1000,"uptime":%d,"netin":999999,"netout":999999,"nics":{"tap100i0":{"netout":0,"netin":125},"tap100i2":{"netout":252,"netin":0},"tap100i1":{"netout":779,"netin":778}}}`, 1000+int(time.Since(startedAt).Seconds()))
			}
		case "/api2/json/nodes/lab-node/qemu/100/config?current=1":
			body = `{"net0":"virtio=02:00:00:00:00:01,bridge=vmbr0","net2":"virtio=02:00:00:00:00:02,bridge=vmbr0,tag=40"}`
			if current == 5 {
				body = strings.Replace(body, "02:00:00:00:00:01", explicit, 1)
			}
		case "/api2/json/nodes/lab-node/qemu/102/status/current":
			body = `{"vmid":102,"status":"running","qmpstatus":"running"}`
		case "/api2/json/nodes/lab-node/qemu/102/config?current=1":
			body = `{"net0":"virtio=02:00:00:00:00:01,bridge=vmbr0"}`
		case "/api2/json/nodes/lab-node/lxc/101/status/current":
			if current == 0 {
				body = `{"vmid":101,"status":"running","pid":1222}`
			} else {
				body = `{"vmid":101,"status":"stopped"}`
			}
		case "/api2/json/nodes/lab-node/lxc/101/config?current=1":
			body = `{"net0":"name=lxcprivate0,hwaddr=02:00:00:00:00:03,bridge=vmbr0,ip=192.0.2.44/24,type=veth"}`
		case "/api2/json/nodes/lab-node/lxc/101/interfaces":
			runtimeReads.Add(1)
			body = `[{"name":"lxcprivate0","hardware-address":"02:00:00:00:00:03","ip-addresses":[{"ip-address-type":"inet","ip-address":"198.51.100.77","prefix":"24"}]},{"name":"foreign0","hardware-address":"02:00:00:00:00:66","ip-addresses":[{"ip-address-type":"inet","ip-address":"198.51.100.88","prefix":24}]}]`
		default:
			t.Errorf("unexpected PVE endpoint %s", r.URL.RequestURI())
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, body)
	}))
	defer pve.Close()
	var adoptions atomic.Int32
	messages := make(chan map[string]any, 32)
	var controllerURL atomic.Value
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/inform" {
			t.Error("unexpected controller request")
			w.WriteHeader(500)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil || len(body) < 14 {
			t.Error("invalid frame")
			return
		}
		packet, err := wire.Decode(body, sessionKey)
		if err != nil {
			packet, err = wire.Decode(body, wire.DefaultKey)
		}
		if err != nil {
			t.Error("could not decode inform")
			w.WriteHeader(500)
			return
		}
		for _, sensitive := range []string{"198.51.100.77", "198.51.100.88", "lxcprivate0", "foreign0", "02:00:00:00:00:66"} {
			if bytes.Contains(packet.Payload, []byte(sensitive)) {
				t.Error("runtime namespace evidence leaked to the controller")
			}
		}
		var info map[string]any
		if json.Unmarshal(packet.Payload, &info) != nil {
			t.Error("invalid inform")
			w.WriteHeader(500)
			return
		}
		if explicit != "" && (info["mac"] != explicit || info["serial"] != strings.ReplaceAll(explicit, ":", "") || net.HardwareAddr(body[8:14]).String() != explicit) {
			t.Error("declared bridge MAC/serial not used on wire")
		}
		if info["model"] != "USL48" || info["version"] != "7.6.11.17272" || info["hostname"] != "lab-node" {
			t.Error("unexpected profile metadata")
		}
		if info["default"] == true {
			adoptions.Add(1)
			reply := wire.Packet{MAC: [6]byte(body[8:14]), Payload: []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, sessionKey, controllerURL.Load().(string)))}
			data, err := reply.Encode(wire.DefaultKey)
			if err != nil {
				t.Error(err)
				return
			}
			w.Write(data)
			return
		}
		select {
		case messages <- info:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer controller.Close()
	controllerURL.Store(controller.URL + "/inform")
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	id := writeFixture(t, dir, "id", []byte("lab@pve!audit"))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	cfg := fmt.Sprintf(`version: 2
source:
  id: lab-source
  kind: proxmox
  proxmox:
    endpoint: %s
    ca_file: %s
    token_id_file: %s
    token_secret_file: %s
    node: lab-node
    bridges: [vmbr0]
    lxc_runtime: {guest_ids: [101]}
projection:
  id: lab-node
  profile: USL48
  inform_url: %s
  state_dir: %s
  inform_interval: 5s
  uplink: {parent_mac: '02:00:00:00:00:ff', parent_port: 2}
polling: {interval: 1s, timeout: 500ms}
`, pve.URL, ca, id, secret, controllerURL.Load().(string), state)
	if explicit != "" {
		cfg = strings.Replace(cfg, "  profile: USL48", "  profile: USL48\n  bridge_identity: {bridge: vmbr0, mac: '"+explicit+"'}", 1)
	}
	path := writeFixture(t, dir, "config.yaml", []byte(cfg))
	ctx, cancel := context.WithTimeout(t.Context(), 45*time.Second)
	defer cancel()
	var expectedExit int
	start := func() func() string {
		runCtx, stop := context.WithCancel(ctx)
		var out, log bytes.Buffer
		done := make(chan int, 1)
		go func() { done <- run(runCtx, []string{"-config", path}, &out, &log) }()
		var stopped bool
		end := func() string {
			if !stopped {
				if expectedExit == 0 {
					stop()
				}
				if code := <-done; code != expectedExit {
					t.Errorf("service exit %d: %s", code, log.String())
				}
				stopped = true
			}
			return log.String()
		}
		t.Cleanup(func() { end() })
		return end
	}
	end := start()
	var mac any
	var requireRates = true
	await := func(want map[int]string, hint bool) {
		t.Helper()
		for {
			select {
			case msg := <-messages:
				rows, ok := msg["port_table"].([]any)
				if !ok || len(rows) != 52 {
					t.Fatal("missing 52-port geometry")
				}
				for _, r := range rows {
					row := r.(map[string]any)
					idx := int(row["port_idx"].(float64))
					if row["is_uplink"] != (idx == 48) {
						t.Fatal("wrong uplink")
					}
					var expectedMAC string
					vlan := float64(1)
					switch row["name"] {
					case "VM 100 net0 (running)", "VM 102 net0 (running)":
						expectedMAC = "02:00:00:00:00:01"
					case "VM 100 net2 (running)":
						expectedMAC = "02:00:00:00:00:02"
						vlan = 40
					case "CT 101 net0 (running)":
						expectedMAC = "02:00:00:00:00:03"
					}
					table := row["mac_table"].([]any)
					if expectedMAC == "" {
						if len(table) != 0 {
							t.Fatal("ineligible or stale logical client")
						}
					} else {
						if len(table) != 1 {
							t.Fatal("missing or duplicate configured logical client")
						}
						client := table[0].(map[string]any)
						if client["mac"] != expectedMAC || client["static"] != true || client["age"] != float64(0) || client["vlan"] != vlan {
							t.Fatal("wrong logical client or access tag")
						}
						if ip := client["ip"]; expectedMAC == "02:00:00:00:00:03" && ip != "192.0.2.44" || expectedMAC != "02:00:00:00:00:03" && ip != nil {
							t.Fatal("incorrect configured guest IPv4 evidence")
						}
					}
					if (row["up"] == true) != (expectedMAC != "") {
						t.Fatal("logical link must match eligible current logical client")
					}
					if speed := row["speed"]; expectedMAC != "" && speed != float64(1000) || expectedMAC == "" && speed != nil {
						t.Fatal("nominal GbE on incorrect slot")
					}
					for _, field := range []string{"duplex", "full_duplex", "ip", "rx_bytes-r", "tx_bytes-r", "rx_packets", "tx_packets", "rx_errors", "tx_errors", "rx_dropped", "tx_dropped"} {
						if _, ok := row[field]; ok {
							t.Fatalf("invented %s", field)
						}
					}
					switch row["name"] {
					case "VM 100 net0 (running)":
						if row["rx_bytes"] != float64(0) || row["tx_bytes"] != float64(125) {
							t.Fatal("TAP100i0 direction/counters not on wire")
						}
					case "VM 100 net2 (running)":
						if row["rx_bytes"] != float64(252) || row["tx_bytes"] != float64(0) {
							t.Fatal("TAP100i2 direction/counters not on wire")
						}
					default:
						for _, f := range []string{"rx_bytes", "tx_bytes", "rx_rate", "tx_rate"} {
							if _, ok := row[f]; ok {
								t.Fatal("false counters on unrelated slot")
							}
						}
					}
				}
				match := true
				for slot, label := range want {
					if rows[slot-1].(map[string]any)["name"] != label {
						match = false
					}
				}
				if !match {
					continue
				}
				lldp := msg["lldp_table"].([]any)
				if (len(lldp) > 0) != hint {
					continue
				}
				if ip := msg["ip"]; hint && ip != "192.0.2.10" || !hint && ip != nil {
					t.Fatal("management IPv4 was missing or survived expiry")
				}
				if v, ok := msg["uptime"].(float64); hint && (!ok || v < 86421) || !hint && ok {
					t.Fatalf("incorrect fresh/stale node uptime: %v", v)
				}
				if hint {
					link := lldp[0].(map[string]any)
					if link["local_port_idx"] != float64(48) || link["chassis_id"] != "02:00:00:00:00:ff" || link["port_id"] != "eth1" {
						t.Fatal("wrong logical parent hint")
					}
				}
				if requireRates {
					first, second := rows[0].(map[string]any), rows[1].(map[string]any)
					if first["rx_rate"] != float64(0) || first["tx_rate"] != float64(0) || second["rx_rate"] != float64(0) || second["tx_rate"] != float64(0) {
						continue // wait for two fresh same-epoch observations
					}
					requireRates = false
				}
				if mac == nil {
					mac = msg["mac"]
				} else if mac != msg["mac"] {
					t.Fatal("identity changed")
				}
				return
			case <-ctx.Done():
				t.Fatal("inform timeout")
			}
		}
	}
	await(map[int]string{1: "VM 100 net0 (running)", 2: "VM 100 net2 (running)", 3: "CT 101 net0 (running)"}, true)
	if runtimeReads.Load() == 0 {
		t.Fatal("opt-in LXC namespace endpoint not requested")
	}
	phase.Store(1)
	await(map[int]string{1: "VM 100 net0 (stopped)", 2: "VM 100 net2 (stopped)"}, true)
	phase.Store(2)
	await(map[int]string{1: "CT 101 net0 (stopped)", 2: "VM 102 net0 (running)", 3: "Port 3", 4: "Port 4"}, true)
	phase.Store(3)
	await(map[int]string{1: "Port 1", 2: "Port 2", 3: "Port 3", 4: "Port 4"}, false)
	phase.Store(4)
	await(map[int]string{1: "VM 100 net0 (running)", 2: "VM 100 net2 (running)", 3: "CT 101 net0 (stopped)", 4: "Port 4"}, true)
	log := end()
	if strings.Contains(log, privateMarker) || strings.Contains(log, "192.0.2.10") || strings.Contains(log, "192.0.2.44") || strings.Contains(log, "198.51.100.77") || strings.Contains(log, "lxcprivate0") || strings.Contains(log, "02:00:00:00:00:03") || strings.Contains(log, "02:00:00:00:00:01") || !strings.Contains(log, "inventory unavailable") || !strings.Contains(log, "inventory resumed") {
		t.Fatal("incorrect source outage/redaction logging")
	}
	layoutPath := filepath.Join(state, "pve-slots.json")
	if _, err := os.Lstat(layoutPath); !os.IsNotExist(err) {
		t.Fatal("current implementation persisted slots")
	}
	identityData, err := os.ReadFile(filepath.Join(state, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	for _, secret := range []string{"02:00:00:00:00:01", "02:00:00:00:00:03", "running", "192.0.2.44", "198.51.100.77", "lxcprivate0"} {
		if strings.Contains(string(identityData), secret) {
			t.Fatal("inventory leaked into identity")
		}
	}
	// Simulate an upgrade with an opaque legacy slot artifact. New code must
	// retain the exact adoption session and neither read nor rewrite it.
	data := []byte("old layout deliberately opaque")
	if err = os.WriteFile(layoutPath, data, 0600); err != nil {
		t.Fatal(err)
	}
	end = start()
	await(map[int]string{1: "VM 100 net0 (running)", 3: "CT 101 net0 (stopped)", 4: "Port 4"}, true)
	if explicit != "" {
		expectedExit = 1
		phase.Store(5)
		if log := end(); !strings.Contains(log, "configured Proxmox bridge identity conflicts with a visible guest NIC") || strings.Contains(log, explicit) {
			t.Fatal("a newly observed collision did not stop the declared identity session without disclosure")
		}
	} else {
		end()
	}
	if adoptions.Load() != 1 {
		t.Fatalf("readoption occurred: %d", adoptions.Load())
	}
	newData, err := os.ReadFile(layoutPath)
	if err != nil || !bytes.Equal(data, newData) {
		t.Fatal("restart rewrote legacy slot artifact")
	}
}
