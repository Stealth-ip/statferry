package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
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
)

func TestCompactPVELifecycleAndScopedDoctor(t *testing.T) {
	const first = "02:00:00:00:10:11"
	const second = "02:00:00:00:10:22"
	const session = "0123456789abcdef0123456789abcdef"
	var phase atomic.Int32
	var forbidden atomic.Int32
	var rejects atomic.Bool
	var withheldSamples int
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken=lab@pve!audit=12345678-1234-1234-1234-123456789abc" {
			t.Error("bad method or auth")
			w.WriteHeader(403)
			return
		}
		stage := phase.Load()
		var body string
		switch r.URL.Path {
		case "/api2/json/nodes":
			if stage == 3 {
				w.WriteHeader(503)
				return
			}
			if stage == 4 {
				body = `[{"node":"b","status":"online"}]`
			} else {
				body = `[{"node":"a","status":"online"},{"node":"b","status":"online"},{"node":"denied","status":"online"}]`
			}
		case "/api2/json/access/permissions":
			if len(r.URL.Query()) != 1 {
				t.Error("non-self permission query")
			}
			path := r.URL.Query().Get("path")
			switch path {
			case "/nodes/a":
				if stage == -1 || stage == 1 || stage == 4 {
					body = `{"/nodes/a":{}}`
				} else {
					body = `{"/nodes/a":{"Sys.Audit":0}}`
				}
			case "/nodes/b":
				body = `{"/nodes/b":{"Sys.Audit":1}}`
			case "/nodes/denied":
				body = `{"/nodes/denied":{"VM.Audit":1}}`
			default:
				t.Error("unapproved ACL")
				w.WriteHeader(500)
				return
			}
		case "/api2/json/version":
			body = `{"version":"9.3.1"}`
		case "/api2/json/cluster/metrics/export":
			if r.URL.Query().Get("node-list") != "a" && r.URL.Query().Get("node-list") != "b" {
				t.Error("unexpected aggregate node")
			}
			w.WriteHeader(http.StatusForbidden)
			return
		default:
			node, ok := strings.CutPrefix(r.URL.Path, "/api2/json/nodes/")
			if !ok {
				t.Error("unapproved path")
				w.WriteHeader(500)
				return
			}
			name, route, _ := strings.Cut(node, "/")
			if name == "denied" || name == "a" && (stage == -1 || stage == 1 || stage == 4) {
				forbidden.Add(1)
				w.WriteHeader(403)
				return
			}
			switch route {
			case "network/vmbr0":
				w.WriteHeader(http.StatusForbidden)
				return
			case "status":
				body = `{"pveversion":"pve-manager/9.3.1/example","uptime":1000}`
			case "qemu":
				if name == "a" && stage == 0 {
					body = `[{"vmid":100,"status":"running"}]`
				} else if name == "a" {
					body = "[]"
				} else if stage == 0 {
					body = `[{"vmid":200,"status":"running"}]`
				} else {
					body = `[{"vmid":100,"status":"running"},{"vmid":200,"status":"running"}]`
				}
			case "lxc":
				body = "[]"
			case "qemu/100/status/current":
				body = `{"vmid":100,"status":"running","qmpstatus":"running"}`
			case "qemu/200/status/current":
				body = `{"vmid":200,"status":"running","qmpstatus":"running"}`
			case "qemu/100/config":
				if r.URL.Query().Get("current") != "1" {
					t.Error("non-current config")
				}
				body = fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0"}`, first)
			case "qemu/200/config":
				body = fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0"}`, second)
			default:
				t.Error("unapproved operation")
				w.WriteHeader(500)
				return
			}
		}
		fmt.Fprintf(w, `{"data":%s}`, body)
	}))
	defer pve.Close()
	var mu sync.Mutex
	adopted := map[string]int{}
	devices := map[string]string{}
	latest := map[string]map[string]bool{}
	rejectsCount := 0
	var controllerURL atomic.Value
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "POST" || r.URL.Path != "/inform" {
			t.Error("invalid inform")
			return
		}
		data, err := io.ReadAll(r.Body)
		if err != nil || len(data) < 14 {
			t.Error("invalid frame")
			return
		}
		packet, err := wire.Decode(data, session)
		if err != nil {
			packet, err = wire.Decode(data, wire.DefaultKey)
		}
		if err != nil {
			t.Error("invalid wire")
			return
		}
		var msg map[string]any
		if json.Unmarshal(packet.Payload, &msg) != nil {
			t.Error("invalid JSON")
			return
		}
		host, _ := msg["hostname"].(string)
		mac, _ := msg["mac"].(string)
		mu.Lock()
		defer mu.Unlock()
		if host != "a" && host != "b" {
			t.Error("unapproved device")
			return
		}
		if old := devices[host]; old != "" && old != mac {
			t.Error("identity changed")
		}
		devices[host] = mac
		var reply wire.Packet
		if msg["default"] == true {
			if msg["uptime"] != float64(1000) {
				t.Error("initial uptime missing")
			}
			adopted[host]++
			reply = wire.Packet{MAC: [6]byte(data[8:14]), Payload: []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, session, controllerURL.Load().(string)))}
			encoded, _ := reply.Encode(wire.DefaultKey)
			w.Write(encoded)
			return
		}
		rows, ok := msg["port_table"].([]any)
		if !ok || len(rows) != 52 {
			t.Error("port layout")
			return
		}
		found := map[string]bool{}
		for _, raw := range rows {
			row := raw.(map[string]any)
			clients := row["mac_table"].([]any)
			if (row["up"] == true) != (len(clients) == 1) {
				t.Error("logical green mismatch")
			}
			for _, raw := range clients {
				m := raw.(map[string]any)["mac"].(string)
				found[m] = true
			}
		}
		if host == "b" && rejects.Load() && found[second] && !found[first] {
			withheldSamples++
		}
		if host == "a" && rejects.Load() && len(found) == 0 {
			rejectsCount++
			w.WriteHeader(404)
			return
		}
		for h, old := range latest {
			if h != host {
				for m := range found {
					if old[m] {
						t.Error("overlapping accepted ownership")
					}
				}
			}
		}
		latest[host] = found
		reply = wire.Packet{MAC: [6]byte(data[8:14]), Payload: []byte(`{"_type":"setstate","cfgversion":"fixture"}`)}
		encoded, _ := reply.Encode(session)
		w.Write(encoded)
	}))
	defer controller.Close()
	controllerURL.Store(controller.URL + "/inform")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	state := filepath.Join(dir, "new-state")
	path := writeFixture(t, dir, "compact.yaml", []byte(fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 5s, timeout: 1s}
controller: {inform_url: %s}
sources:
  source:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id: 'lab@pve!audit', secret_file: %s}
`, state, controllerURL.Load(), pve.URL, ca, secret)))
	var out, logs bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-check"}, &out, &logs); code != 0 {
		t.Fatal(out.String(), logs.String())
	}
	out.Reset()
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &logs); code != 0 || !strings.Contains(out.String(), "2 eligible, 1 unavailable") || !strings.Contains(out.String(), "PASS Proxmox node 2") {
		t.Fatalf("partial doctor %d %s", code, out.String())
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("doctor created state")
	}
	mu.Lock()
	if len(devices) != 0 {
		t.Error("doctor informed")
	}
	mu.Unlock()
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	s := compactSupervisor{config: cfg.Compact, coord: projection.NewDynamicPVEMulti(), active: map[compactNodeKey]*compactInformWorker{}, indexes: map[compactNodeKey]int{}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer func() {
		s.stopWorkers(ctx, nil, false)
		if s.root != nil {
			s.root.close()
		}
	}()
	step := func() {
		t.Helper()
		if err := s.reconcile(ctx); err != nil {
			t.Fatal(err)
		}
	}
	wait := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(12 * time.Second)
		for {
			mu.Lock()
			ok := check()
			mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				t.Fatal("controller observation timeout")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	phase.Store(-1)
	step()
	if len(s.active) != 1 {
		t.Fatal("initial denied node became active")
	}
	phase.Store(0)
	step()
	if len(s.active) != 2 {
		t.Fatalf("active=%d", len(s.active))
	}
	wait(func() bool { return latest["a"][first] && latest["b"][second] })
	// ACL loss must withdraw A without any subsequent guest read. Rejected
	// omission (404) must continue to block the migrated VM on B.
	rejects.Store(true)
	phase.Store(1)
	step()
	if len(s.active) != 1 || s.active[compactNodeKey{"source", "a"}] != nil {
		t.Fatal("failed ACL worker not stopped")
	}
	wait(func() bool {
		return rejectsCount > 0 && withheldSamples > 0 && latest["b"][second] && !latest["b"][first]
	})
	// Reappearance reuses A's immutable state. Its accepted empty frame
	// releases the old claim, allowing B's next frame to include the guest.
	phase.Store(2)
	rejects.Store(false)
	step()
	wait(func() bool { return !latest["a"][first] && latest["b"][first] && latest["b"][second] })
	mu.Lock()
	if adopted["a"] != 1 || adopted["b"] != 1 {
		t.Errorf("unexpected re-adoption %v", adopted)
	}
	mu.Unlock()
	// Failure to list nodes does not remove prior independently authorized
	// working members; a valid disappearance does.
	phase.Store(3)
	step()
	if len(s.active) != 2 {
		t.Fatal("unknown membership removed existing worker")
	}
	phase.Store(4)
	step()
	if len(s.active) != 1 {
		t.Fatal("valid disappearance did not stop worker")
	}
	if forbidden.Load() != 0 {
		t.Error("guest or status request after denied scope")
	}
}

func TestCompactPVEAdmissionOverflowDoesNotChooseSubset(t *testing.T) {
	var forbidden atomic.Int32
	var listed atomic.Int32
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var payload string
		switch r.URL.Path {
		case "/api2/json/nodes":
			nodes := []map[string]string{}
			for i := 0; i < 9; i++ {
				nodes = append(nodes, map[string]string{"node": fmt.Sprintf("node-%d", i), "status": "online"})
			}
			b, _ := json.Marshal(nodes)
			payload = string(b)
		case "/api2/json/access/permissions":
			path := r.URL.Query().Get("path")
			payload = fmt.Sprintf(`{%q:{"Sys.Audit":1}}`, path)
		default:
			if strings.HasSuffix(r.URL.Path, "/status") {
				listed.Add(1)
				payload = `{"pveversion":"pve-manager/9.3.1/x"}`
			} else {
				forbidden.Add(1)
				w.WriteHeader(500)
				return
			}
		}
		fmt.Fprintf(w, `{"data":%s}`, payload)
	}))
	defer pve.Close()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	state := filepath.Join(dir, "new-state")
	path := writeFixture(t, dir, "compact.yaml", []byte(fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 5s, timeout: 2s}
controller: {inform_url: http://127.0.0.1:1234/inform}
sources:
  source:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id: 'lab@pve!audit', secret_file: %s}
`, state, pve.URL, ca, secret)))
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	var out bytes.Buffer
	if code := runCompactPVEDoctor(t.Context(), cfg.Compact, &out); code != 1 || !strings.Contains(out.String(), "1 to 8 admitted nodes") {
		t.Fatalf("overflow doctor %d %s", code, out.String())
	}
	s := compactSupervisor{config: cfg.Compact, coord: projection.NewDynamicPVEMulti(), active: map[compactNodeKey]*compactInformWorker{}, indexes: map[compactNodeKey]int{}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	if err = s.reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(s.active) != 0 || len(s.indexes) != 0 || s.root != nil && s.root.lock != nil || forbidden.Load() != 0 || listed.Load() != 18 {
		t.Fatal("overflow chose subset or performed an inventory/state operation")
	}
	if _, err = os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("overflow created root")
	}
}

func TestCompactPVEConfirmedDeviceCollisionStopsWithoutInform(t *testing.T) {
	const own = "02:00:00:00:12:34"
	const client = "02:00:00:00:12:35"
	const session = "0123456789abcdef0123456789abcdef"
	var conflict atomic.Bool
	var posts atomic.Int32
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		var data string
		switch r.URL.Path {
		case "/api2/json/nodes":
			data = `[{"node":"a","status":"online"}]`
		case "/api2/json/access/permissions":
			data = `{"/nodes/a":{"Sys.Audit":1}}`
		case "/api2/json/version":
			data = `{"version":"9.3.1"}`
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
			data = `{"pveversion":"pve-manager/9.3.1/x","uptime":1000}`
		case "/api2/json/nodes/a/qemu":
			data = `[{"vmid":100,"status":"running"}]`
		case "/api2/json/nodes/a/lxc":
			data = "[]"
		case "/api2/json/nodes/a/qemu/100/status/current":
			data = `{"vmid":100,"status":"running","qmpstatus":"running"}`
		case "/api2/json/nodes/a/qemu/100/config":
			mac := client
			if conflict.Load() {
				mac = own
			}
			data = fmt.Sprintf(`{"net0":"virtio=%s,bridge=vmbr0"}`, mac)
		default:
			t.Error("unapproved API request")
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, data)
	}))
	defer pve.Close()
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || len(data) < 14 {
			t.Error("wrong frame")
			return
		}
		if _, err := wire.Decode(data, session); err != nil {
			t.Error("not existing adopted session")
			return
		}
		posts.Add(1)
		reply := wire.Packet{MAC: [6]byte(data[8:14]), Payload: []byte(`{"_type":"setstate","cfgversion":"fixture"}`)}
		encoded, _ := reply.Encode(session)
		w.Write(encoded)
	}))
	defer controller.Close()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	stateRoot := filepath.Join(dir, "state")
	path := writeFixture(t, dir, "compact.yaml", []byte(fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 5s, timeout: 2s}
controller: {inform_url: %s/inform, inform_interval: 1m}
sources:
  source:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id: 'lab@pve!audit', secret_file: %s}
    node_overrides:
      a:
        bridge_identity: {bridge: vmbr0, mac: '%s'}
`, stateRoot, controller.URL, pve.URL, ca, secret, own)))
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := cfg.Compact.PVEInstance("source", "a")
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.Compact.PrepareStateDirectory(instance.UniFi.StateDir); err != nil {
		t.Fatal(err)
	}
	store, err := identity.OpenProjection(instance.UniFi.StateDir, instance.UniFi.InformURL, instance.Projection.Model, own, instance.Projection.Binding)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSession(identity.Session{Adopted: true, Key: session, Mode: identity.CBC}); err != nil {
		t.Fatal(err)
	}
	store.Close()
	s := compactSupervisor{config: cfg.Compact, coord: projection.NewDynamicPVEMulti(), active: map[compactNodeKey]*compactInformWorker{}, indexes: map[compactNodeKey]int{}, logger: slog.New(slog.NewTextHandler(io.Discard, nil))}
	defer func() {
		s.stopWorkers(t.Context(), nil, false)
		if s.root != nil {
			s.root.close()
		}
	}()
	if err = s.reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	deadline := time.Now().Add(2 * time.Second)
	for posts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(10 * time.Millisecond)
	}
	if posts.Load() != 1 {
		t.Fatal("first adopted inform not observed")
	}
	// No scheduled next send for 60s. A collision now must cancel the worker
	// and retain claims without the otherwise immediate empty withdrawal.
	conflict.Store(true)
	if err = s.reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	if len(s.active) != 0 || posts.Load() != 1 {
		t.Fatalf("conflicting identity still informed: %d posts", posts.Load())
	}
}
