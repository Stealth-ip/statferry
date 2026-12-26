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
	const disputed = "02:00:00:00:00:24"
	const healthy = "02:00:00:00:00:27"
	const key = "0123456789abcdef0123456789abcdef"
	var missing atomic.Bool
	router, routerCA := mappingRouterFixture(t, &missing, true, "", false, "ownership-fixture", func([]string) {})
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
		if model != profile.Flex25G8PoE && model != profile.Switch48G2 {
			t.Error("unexpected device")
			return
		}
		mu.Lock()
		defer mu.Unlock()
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
    endpoint: %s
    ca_file: %s
    auth: {id: 'lab@pve!audit', secret_file: %s}
`, filepath.Join(dir, "state"), controllerURL.Load(), router, rca, privateMarker, pass, pve.URL, pca, secret)
	path := writeFixture(t, dir, "compact.yaml", []byte(body))
	var out, logs bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &logs); code != 0 || !strings.Contains(out.String(), "Wired client forwarding read: 2 eligible downstream candidates") {
		t.Fatalf("wired doctor %d: %s", code, out.String())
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
	if adopts[profile.Flex25G8PoE] != 1 || adopts[profile.Switch48G2] != 1 {
		t.Error("identity re-adopted during client handoff")
	}
	if strings.Contains(logs.String(), privateMarker) {
		t.Fatal("credential leaked")
	}
}
