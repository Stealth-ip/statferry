package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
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
	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func TestProxmoxMultiCLIIndependenceAndHandoff(t *testing.T) {
	t.Parallel()
	const firstMAC = "02:00:00:00:00:11"
	const secondMAC = "02:00:00:00:00:22"
	const sessionKey = "0123456789abcdef0123456789abcdef"
	var requests, phase atomic.Int32
	var rejectWithdrawal atomic.Bool
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken=lab@pve!audit=12345678-1234-1234-1234-123456789abc" {
			t.Error("unexpected source request")
			w.WriteHeader(403)
			return
		}
		path := r.URL.RequestURI()
		if path == "/api2/json/version" {
			fmt.Fprint(w, `{"data":{"version":"9.3.1"}}`)
			return
		}
		node, ok := strings.CutPrefix(path, "/api2/json/nodes/")
		if !ok {
			t.Error("unexpected API path")
			w.WriteHeader(500)
			return
		}
		name, route, _ := strings.Cut(node, "/")
		if name != "node-a" && name != "node-b" {
			t.Error("unexpected node")
			w.WriteHeader(500)
			return
		}
		current := phase.Load()
		if name == "node-a" && current == 0 {
			w.WriteHeader(403)
			return
		}
		var body string
		switch route {
		case "network/vmbr0":
			w.WriteHeader(http.StatusForbidden)
			return
		case "status":
			body = `{"pveversion":"pve-manager/9.3.1/example","uptime":10000}`
		case "qemu":
			if name == "node-a" && current < 2 {
				body = `[{"vmid":100,"status":"running"}]`
			} else if name == "node-a" {
				body = "[]"
			} else if current >= 2 {
				body = `[{"vmid":100,"status":"running"},{"vmid":200,"status":"running"}]`
			} else {
				body = `[{"vmid":200,"status":"running"}]`
			}
		case "lxc":
			body = "[]"
		case "qemu/100/status/current":
			body = `{"vmid":100,"status":"running","qmpstatus":"running"}`
		case "qemu/200/status/current":
			body = `{"vmid":200,"status":"running","qmpstatus":"running"}`
		case "qemu/100/config?current=1":
			body = fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0","description":"%s"}`, firstMAC, privateMarker)
		case "qemu/200/config?current=1":
			body = fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0"}`, secondMAC)
		default:
			t.Error("unexpected PVE operation")
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, body)
	}))
	defer pve.Close()
	var mu sync.Mutex
	adopted := map[string]int{}
	devices := map[string]string{}
	latest := map[string]map[string]int{}
	var rejected, siblingSamples int
	var controllerURL atomic.Value
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/inform" {
			t.Error("unexpected controller request")
			w.WriteHeader(500)
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || len(data) < 14 {
			t.Error("invalid frame")
			w.WriteHeader(500)
			return
		}
		packet, err := wire.Decode(data, sessionKey)
		if err != nil {
			packet, err = wire.Decode(data, wire.DefaultKey)
		}
		if err != nil {
			t.Error("invalid encoded frame")
			w.WriteHeader(500)
			return
		}
		var msg map[string]any
		if json.Unmarshal(packet.Payload, &msg) != nil {
			t.Error("invalid JSON")
			w.WriteHeader(500)
			return
		}
		if bytes.Contains(packet.Payload, []byte(privateMarker)) {
			t.Error("private config leaked")
		}
		host, _ := msg["hostname"].(string)
		mac, _ := msg["mac"].(string)
		mu.Lock()
		defer mu.Unlock()
		if host != "node-a" && host != "node-b" {
			t.Error("unknown projected node")
			w.WriteHeader(500)
			return
		}
		if old := devices[host]; old != "" && old != mac {
			t.Error("identity changed")
		}
		devices[host] = mac
		if msg["default"] == true {
			if msg["uptime"] != float64(10000) || msg["port_table"] != nil {
				t.Error("first unadopted frame omitted measured uptime or included inventory")
			}
			adopted[host]++
			reply := wire.Packet{MAC: [6]byte(data[8:14]), Payload: []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, sessionKey, controllerURL.Load().(string)))}
			encoded, err := reply.Encode(wire.DefaultKey)
			if err != nil {
				t.Error(err)
				return
			}
			w.Write(encoded)
			return
		}
		rows, ok := msg["port_table"].([]any)
		if !ok || len(rows) != 52 {
			t.Error("invalid port geometry")
			w.WriteHeader(500)
			return
		}
		found := map[string]int{}
		for _, raw := range rows {
			row := raw.(map[string]any)
			port := int(row["port_idx"].(float64))
			if row["is_uplink"] != (port == 48) {
				t.Error("invalid uplink assignment")
			}
			table := row["mac_table"].([]any)
			if (row["up"] == true) != (len(table) == 1) {
				t.Error("logical link must match fully eligible ownership")
			}
			if speed := row["speed"]; len(table) == 1 && speed != float64(1000) || len(table) != 1 && speed != nil {
				t.Error("nominal GbE did not match logical ownership")
			}
			for _, field := range []string{"duplex", "full_duplex"} {
				if _, ok := row[field]; ok {
					t.Errorf("invented %s", field)
				}
			}
			for _, rawClient := range table {
				client := rawClient.(map[string]any)
				m := client["mac"].(string)
				if m != firstMAC && m != secondMAC {
					t.Error("unapproved logical MAC")
				}
				if client["static"] != true {
					t.Error("not logical static assignment")
				}
				found[m] = port
			}
		}
		if host == "node-a" && rejectWithdrawal.Load() && found[firstMAC] == 0 {
			rejected++
			w.WriteHeader(404)
			return
		}
		if host == "node-b" && rejectWithdrawal.Load() && found[secondMAC] != 0 {
			siblingSamples++
		}
		for other, current := range latest {
			if other != host {
				for m := range found {
					if current[m] != 0 {
						t.Error("overlapping accepted logical MAC ownership")
					}
				}
			}
		}
		latest[host] = found
		reply := wire.Packet{MAC: [6]byte(data[8:14]), Payload: []byte(`{"_type":"setstate","cfgversion":"fixture"}`)}
		encoded, err := reply.Encode(sessionKey)
		if err != nil {
			t.Error(err)
			w.WriteHeader(500)
			return
		}
		w.Write(encoded)
	}))
	defer controller.Close()
	controllerURL.Store(controller.URL + "/inform")
	dir := t.TempDir()
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	id := writeFixture(t, dir, "id", []byte("lab@pve!audit"))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	stateA, stateB := filepath.Join(dir, "a"), filepath.Join(dir, "b")
	for _, d := range []string{stateA, stateB} {
		if err := os.Mkdir(d, 0700); err != nil {
			t.Fatal(err)
		}
	}
	cfg := "version: 3\ninstances:\n"
	for i, node := range []string{"node-a", "node-b"} {
		state := []string{stateA, stateB}[i]
		cfg += fmt.Sprintf(`  - source:
      id: %s-source
      kind: proxmox
      proxmox:
        endpoint: %s
        ca_file: %s
        token_id_file: %s
        token_secret_file: %s
        node: %s
        bridges: [vmbr0]
    projection:
      id: %s-switch
      profile: USL48
      inform_url: %s
      state_dir: %s
      inform_interval: 5s
`, node, pve.URL, ca, id, secret, node, node, controllerURL.Load().(string), state)
		if i == 0 {
			cfg += "      bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:77'}\n"
		}
		cfg += "    polling: {interval: 1s, timeout: 500ms}\n"
	}
	path := writeFixture(t, dir, "multi.yaml", []byte(cfg))
	var out, logs bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-check"}, &out, &logs); code != 0 || requests.Load() != 0 {
		t.Fatalf("check %d: %s %s", code, out.String(), logs.String())
	}
	out.Reset()
	logs.Reset()
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &logs); code != 1 || !strings.Contains(out.String(), "instance 2 of 2") || !strings.Contains(out.String(), "1 running, 0 stopped, 0 uncertain") {
		t.Fatalf("doctor %d: %s %s", code, out.String(), logs.String())
	}
	for _, d := range []string{stateA, stateB} {
		if entries, err := os.ReadDir(d); err != nil || len(entries) != 0 {
			t.Fatal("doctor wrote state")
		}
	}
	if len(adopted) != 0 {
		t.Fatal("doctor sent inform")
	}
	ctx, cancel := context.WithTimeout(t.Context(), 55*time.Second)
	defer cancel()
	out.Reset()
	logs.Reset()
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"-config", path}, &out, &logs) }()
	defer func() {
		cancel()
		if code := <-done; code != 0 {
			t.Errorf("multi service exit %d: %s", code, logs.String())
		}
	}()
	await := func(description string, condition func() bool) {
		t.Helper()
		for {
			mu.Lock()
			satisfied := condition()
			mu.Unlock()
			if satisfied {
				return
			}
			select {
			case <-ctx.Done():
				t.Fatalf("timeout: %s", description)
			case <-time.After(25 * time.Millisecond):
			}
		}
	}
	await("B online while A unavailable", func() bool { return latest["node-b"][secondMAC] == 1 })
	if entries, err := os.ReadDir(stateA); err != nil || len(entries) != 0 {
		t.Fatal("deferred explicit identity wrote state")
	}
	phase.Store(1)
	await("A recovered and independently adopted", func() bool { return latest["node-a"][firstMAC] == 1 })
	rejectWithdrawal.Store(true)
	phase.Store(2)
	await("A withdrawal rejected; B's unrelated guest continues", func() bool { return rejected >= 1 && siblingSamples >= 1 && latest["node-b"][secondMAC] == 2 })
	mu.Lock()
	if latest["node-b"][firstMAC] != 0 {
		t.Error("handoff occurred without acceptance")
	}
	mu.Unlock()
	rejectWithdrawal.Store(false)
	await("accepted old owner withdrawal enables B handoff", func() bool {
		return latest["node-a"][firstMAC] == 0 && latest["node-b"][firstMAC] == 1 && latest["node-b"][secondMAC] == 2
	})
	mu.Lock()
	if adopted["node-a"] != 1 || adopted["node-b"] != 1 || devices["node-a"] != "00:00:5e:00:53:77" || devices["node-a"] == devices["node-b"] {
		t.Error("wrong identity/adoption cardinality")
	}
	mu.Unlock()
	for _, d := range []string{stateA, stateB} {
		if _, err := os.Stat(filepath.Join(d, "pve-slots.json")); !os.IsNotExist(err) {
			t.Error("slot persistence created")
		}
	}
}

func TestExplicitMultiActivationRejectsExpiredInitialCohort(t *testing.T) {
	state := t.TempDir()
	w := pveMultiWorker{settings: config.Config{
		Projection: &config.Projection{Binding: identity.Binding{BridgeMAC: "00:00:5e:00:53:77"}},
		Polling:    config.Polling{Interval: time.Second, Timeout: 500 * time.Millisecond},
		UniFi:      config.UniFi{StateDir: state},
	}}
	old := pveInitialPoll{inventory: proxmox.Inventory{ObservedAt: time.Now().Add(-3 * time.Second)}}
	if err := w.activate(old); !errors.Is(err, projection.ErrInventory) || w.state != nil {
		t.Fatalf("expired cohort proof activated state: %v", err)
	}
	if entries, err := os.ReadDir(state); err != nil || len(entries) != 0 {
		t.Fatal("expired proof wrote identity state")
	}
}
