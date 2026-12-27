package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"errors"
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
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func TestCompactMixedSourceRuntimeNoImplicitClientsAndIsolation(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	var missingSwitch, missingGateway, pveDown atomic.Bool
	var fdbReads atomic.Int32
	observer := func(req []string) {
		if len(req) > 0 && (req[0] == "/interface/bridge/host/print" || req[0] == "/ip/arp/print" || req[0] == "/ip/dhcp-server/lease/print") {
			fdbReads.Add(1)
		}
	}
	sw, swCA := mappingRouterFixture(t, &missingSwitch, true, "", false, "", observer)
	gw, gwCA := mappingRouterFixture(t, &missingGateway, true, "", false, "", observer)
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken=lab@pve!audit=12345678-1234-1234-1234-123456789abc" {
			t.Error("unapproved PVE request")
			w.WriteHeader(403)
			return
		}
		if pveDown.Load() {
			w.WriteHeader(403)
			return
		}
		var data string
		switch r.URL.Path {
		case "/api2/json/nodes":
			data = `[{"node":"a","status":"online"}]`
		case "/api2/json/access/permissions":
			if r.URL.Query().Get("path") != "/nodes/a" || len(r.URL.Query()) != 1 {
				t.Error("non-self ACL")
			}
			data = `{"/nodes/a":{"Sys.Audit":0}}`
		case "/api2/json/version":
			data = `{"version":"9.3.1"}`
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
			data = `{"net0":"virtio=02:00:00:00:00:24,bridge=vmbr0"}`
		default:
			t.Error("unapproved PVE operation")
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, data)
	}))
	defer pve.Close()
	var mu sync.Mutex
	adopts := map[string]int{}
	devices := map[string]string{}
	samples := map[string]int{}
	clients := map[string]bool{}
	var controllerURL atomic.Value
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil || len(data) < 14 {
			t.Error("invalid frame")
			return
		}
		packet, err := wire.Decode(data, key)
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
		model, _ := msg["model"].(string)
		mac, _ := msg["mac"].(string)
		if model != profile.Flex25G8PoE && model != profile.GatewayFiber && model != profile.Switch48G2 {
			t.Errorf("unexpected model %q", model)
			return
		}
		mu.Lock()
		defer mu.Unlock()
		if devices[model] != "" && devices[model] != mac {
			t.Error("identity changed")
		}
		for other, m := range devices {
			if other != model && m == mac {
				t.Error("duplicate device MAC")
			}
		}
		devices[model] = mac
		if msg["default"] == true {
			adopts[model]++
			reply := wire.Packet{MAC: packet.MAC, Payload: []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, key, controllerURL.Load().(string)))}
			enc, err := reply.Encode(wire.DefaultKey)
			if err != nil {
				t.Error(err)
				return
			}
			w.Write(enc)
			return
		}
		samples[model]++
		found := bytes.Contains(packet.Payload, []byte("02:00:00:00:00:24"))
		if model != profile.Switch48G2 && found {
			t.Error("compact RouterOS emitted implicit wired-client MAC")
		}
		if model == profile.Switch48G2 {
			clients[model] = found
		}
		reply := wire.Packet{MAC: packet.MAC, Payload: []byte(`{"_type":"setstate","cfgversion":"fixture"}`)}
		enc, err := reply.Encode(key)
		if err != nil {
			t.Error(err)
			return
		}
		w.Write(enc)
	}))
	defer controller.Close()
	controllerURL.Store(controller.URL + "/inform")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	swca := writeFixture(t, dir, "swca", swCA)
	gwca := writeFixture(t, dir, "gwca", gwCA)
	pveca := writeFixture(t, dir, "pveca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	user := writeFixture(t, dir, "router-user", []byte(privateMarker))
	pass := writeFixture(t, dir, "router-pass", []byte(privateMarker))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	state := filepath.Join(dir, "state")
	body := fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 1s, timeout: 500ms}
controller: {inform_url: %s}
sources:
  switch-router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id_file: %s, secret_file: %s}
    mode: switch
  gateway-router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id: %q, secret_file: %s}
    mode: gateway
  pve:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id: 'lab@pve!audit', secret_file: %s}
`, state, controllerURL.Load(), sw, swca, user, pass, gw, gwca, privateMarker, pass, pve.URL, pveca, secret)
	path := writeFixture(t, dir, "config.yaml", []byte(body))
	var out, logs bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &logs); code != 0 || !strings.Contains(out.String(), "PASS Proxmox node 1") || !strings.Contains(out.String(), "RouterOS source 2") {
		t.Fatalf("mixed doctor %d: %s", code, out.String())
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("doctor created state")
	}
	mu.Lock()
	if len(devices) != 0 {
		t.Error("doctor informed")
	}
	mu.Unlock()
	missingSwitch.Store(true)
	ctx, cancel := context.WithTimeout(t.Context(), 40*time.Second)
	defer cancel()
	done := make(chan int, 1)
	out.Reset()
	go func() { done <- run(ctx, []string{"-config", path}, &out, &logs) }()
	wait := func(check func() bool) {
		t.Helper()
		deadline := time.Now().Add(13 * time.Second)
		for {
			mu.Lock()
			ok := check()
			mu.Unlock()
			if ok {
				return
			}
			if time.Now().After(deadline) {
				cancel()
				t.Fatal("mixed inform observation timeout")
			}
			time.Sleep(50 * time.Millisecond)
		}
	}
	wait(func() bool {
		return samples[profile.GatewayFiber] > 0 && samples[profile.Switch48G2] > 0 && clients[profile.Switch48G2]
	})
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	swConfig, err := cfg.Compact.RouterOSInstance("switch-router")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(swConfig.UniFi.StateDir); !os.IsNotExist(err) {
		t.Fatal("unavailable mapping created state")
	}
	missingSwitch.Store(false)
	wait(func() bool { return samples[profile.Flex25G8PoE] > 0 })
	mu.Lock()
	a, b := samples[profile.Flex25G8PoE], samples[profile.GatewayFiber]
	mu.Unlock()
	pveDown.Store(true)
	wait(func() bool {
		return !clients[profile.Switch48G2] && samples[profile.Flex25G8PoE] > a && samples[profile.GatewayFiber] > b
	})
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("runtime failed %d: %s", code, logs.String())
	}
	if fdbReads.Load() != 0 {
		t.Fatal("compact runtime performed implicit FDB/client query")
	}
	mu.Lock()
	defer mu.Unlock()
	if len(devices) != 3 || adopts[profile.GatewayFiber] != 1 || adopts[profile.Flex25G8PoE] != 1 || adopts[profile.Switch48G2] != 1 {
		t.Fatalf("unexpected model/adoption count %v", adopts)
	}
	if strings.Contains(logs.String(), privateMarker) {
		t.Fatal("credential leaked")
	}
}

func TestCompactRouterAdmissionPendingPVEClaimRetriesWithoutStoppingSibling(t *testing.T) {
	var mac string
	const key = "0123456789abcdef0123456789abcdef"
	var missing atomic.Bool
	// Existing RB5009 mapping fixture; no controller traffic until admission.
	endpoint, caBytes := mappingRouterFixture(t, &missing, true, "", false, "")
	var posts atomic.Int32
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		packet, err := wire.Decode(data, key)
		if err != nil {
			t.Error("router re-adopted or invalid frame")
			return
		}
		var msg map[string]any
		if json.Unmarshal(packet.Payload, &msg) != nil || msg["model"] != profile.Flex25G8PoE || msg["mac"] != mac {
			t.Error("unexpected router identity")
		}
		posts.Add(1)
		w.WriteHeader(http.StatusNoContent)
	}))
	defer controller.Close()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", caBytes)
	secret := writeFixture(t, dir, "secret", []byte(privateMarker))
	body := fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 1s, timeout: 500ms}
controller: {inform_url: %s/inform}
sources:
  router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id: %q, secret_file: %s}
    mode: switch
`, filepath.Join(dir, "state"), controller.URL, endpoint, ca, privateMarker, secret)
	path := writeFixture(t, dir, "compact.yaml", []byte(body))
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	instance, err := cfg.Compact.RouterOSInstance("router")
	if err != nil {
		t.Fatal(err)
	}
	if err = cfg.Compact.PrepareStateDirectory(instance.UniFi.StateDir); err != nil {
		t.Fatal(err)
	}
	state, err := identity.OpenProjection(instance.UniFi.StateDir, instance.UniFi.InformURL, instance.Projection.Model, "", instance.Projection.Binding)
	if err != nil {
		t.Fatal(err)
	}
	// Use the actual generated identity; a configured explicit MAC has a
	// separate immutable binding and must never masquerade as generated.
	mac = state.Current().MAC
	if err = state.SaveSession(identity.Session{Adopted: true, Key: key, Mode: identity.CBC}); err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	// Simulate a guest claim already sent before the new primary MAC was
	// discovered/generated. The healthy sibling's unrelated client remains.
	coord := projection.NewDynamicPVEMulti()
	pveBinding := identity.Binding{SourceKind: "proxmox", SourceID: "pve-a", ProjectionID: "pve-switch", Node: "node-a", SourceEndpoint: "https://pve.example.invalid:8006/api2/json"}
	pveMAC := "02:00:00:00:73:02"
	scope := projection.PVEMultiScope{Binding: pveBinding, Origin: "https://pve.example.invalid:8006", KnownMAC: pveMAC, MaxAge: 10 * time.Second}
	idx, err := coord.AddScope(scope)
	if err != nil {
		t.Fatal(err)
	}
	if err = coord.Register(idx, identity.Record{Model: profile.Switch48G2, MAC: pveMAC, Binding: pveBinding}); err != nil {
		t.Fatal(err)
	}
	makeGuest := func(id int, mac string) proxmox.Guest {
		return proxmox.Guest{Kind: proxmox.QEMU, VMID: id, State: proxmox.Running, NICs: []proxmox.NIC{{Key: proxmox.NICKey{SourceID: pveBinding.SourceID, Kind: proxmox.QEMU, VMID: id, Index: 0}, MAC: mac, Bridge: "vmbr0"}}}
	}
	observe := func(guests ...proxmox.Guest) {
		t.Helper()
		now := time.Now()
		if _, err = coord.Observe(idx, proxmox.Inventory{SourceID: pveBinding.SourceID, Node: pveBinding.Node, ObservedAt: now, Guests: guests}, now); err != nil {
			t.Fatal(err)
		}
	}
	sibling := makeGuest(200, "02:00:00:00:73:03")
	observe(makeGuest(100, mac), sibling)
	snap, finish, _ := coord.Prepare(idx, time.Now())
	if len(snap.Slots) != 2 || snap.Slots[0].LogicalClient == nil || snap.Slots[1].LogicalClient == nil {
		t.Fatal("test did not create pending claim")
	}
	finish(false)
	observe(sibling)
	root := &compactIdentityRoot{config: cfg.Compact, coord: coord}
	defer root.close()
	if duplicate, _, err := root.open(instance, nil, func() bool { return true }); !errors.Is(err, errCompactDeviceAdmission) || !errors.Is(err, identity.ErrInUse) {
		if duplicate != nil {
			duplicate.Close()
		}
		t.Fatalf("per-device lock not isolated: %v", err)
	}
	state.Close()

	ctx, cancel := context.WithTimeout(t.Context(), 8*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- runCompactRouterOSWorker(ctx, instance, nil, root, slog.New(slog.NewTextHandler(io.Discard, nil)), "fixture")
	}()
	// Allow at least one failed admission and retry. Healthy PVE continues
	// preparing independent logical rows; an unknown ACK retains old MAC.
	time.Sleep(1300 * time.Millisecond)
	select {
	case e := <-done:
		t.Fatalf("local admission stopped worker: %v", e)
	default:
	}
	if posts.Load() != 0 {
		t.Fatal("router informed before exact withdrawal ACK")
	}
	snap, ack, _ := coord.Prepare(idx, time.Now())
	if len(snap.Slots) != 1 || snap.Slots[0].LogicalClient == nil {
		t.Fatal("healthy sibling suppressed by pending router admission")
	}
	ack(false)
	time.Sleep(1200 * time.Millisecond)
	if posts.Load() != 0 {
		t.Fatal("failed omission released old claim")
	}
	snap, ack, _ = coord.Prepare(idx, time.Now())
	if len(snap.Slots) != 1 || snap.Slots[0].LogicalClient == nil {
		t.Fatal("healthy sibling lost")
	}
	ack(true)
	deadline := time.Now().Add(3 * time.Second)
	for posts.Load() == 0 && time.Now().Before(deadline) {
		time.Sleep(20 * time.Millisecond)
	}
	if posts.Load() != 1 {
		t.Fatal("router did not resume with saved identity after accepted omission")
	}
	cancel()
	if err = <-done; err != nil {
		t.Fatal(err)
	}
}
