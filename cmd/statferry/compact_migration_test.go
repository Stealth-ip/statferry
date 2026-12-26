package main

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	wire "github.com/jamesbraid/unifi-emu/inform"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
)

func TestCompactMigrationRepeatableMixedLegacyAndPVE(t *testing.T) {
	dir, legacy := configFixture(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	const flexMAC = "00:11:22:33:44:55"
	const bridgeMAC = "00:21:22:33:44:55"
	const key = "0123456789abcdef0123456789abcdef"
	oldRouterPath := writeFixture(t, dir, "old-router.yaml", []byte(strings.Replace(withoutPortMappings(legacy), "routeros:\n", "routeros:\n  port_speed: true\n  poe_inventory: true\n  poe_capability_profile: rb5009upr-48v\n", 1)+"mode: switch-only\nswitch:\n  mac: '"+flexMAC+"'\n  uplink: ether1\n  wired_clients: {untagged_vlan: 1}\n"))
	router, err := config.LoadDoctor(oldRouterPath)
	if err != nil {
		t.Fatal(err)
	}
	flex, err := identity.OpenCompanionWithMAC(router.UniFi.StateDir, router.UniFi.InformURL, flexMAC)
	if err != nil {
		t.Fatal(err)
	}
	defer flex.Close()
	if err = flex.SaveSession(identity.Session{Adopted: true, Key: key, Mode: identity.GCM, ConfigVersion: "old-flex"}); err != nil {
		t.Fatal(err)
	}
	flexRecord := flex.Current()
	id := writeFixture(t, dir, "pve-id", []byte("statferry@pve!audit"))
	secret := writeFixture(t, dir, "pve-secret", []byte("12345678-1234-1234-1234-123456789abc"))
	ca := filepath.Join(dir, "ca.pem")
	oldPVEYaml := "version: 3\ninstances:\n"
	var oldPVERecords []identity.Record
	for i, node := range []string{"node-a", "node-b"} {
		state := filepath.Join(dir, "old-"+node)
		if err = os.Mkdir(state, 0700); err != nil {
			t.Fatal(err)
		}
		oldPVEYaml += fmt.Sprintf(`  - source:
      kind: proxmox
      id: pve-old-%d
      proxmox:
        endpoint: https://pve.example.invalid:8006
        ca_file: %s
        token_id_file: %s
        token_secret_file: %s
        node: %s
        bridges: [vmbr0]
`, i, ca, id, secret, node)
		if i == 0 {
			oldPVEYaml += "        guest_ids: [100,101]\n        lxc_runtime: {guest_ids: [101]}\n"
		}
		oldPVEYaml += fmt.Sprintf(`    projection:
      id: old-switch-%d
      profile: USL48
      inform_url: %s
      state_dir: %s
`, i, router.UniFi.InformURL, state)
		if i == 0 {
			oldPVEYaml += "      bridge_identity: {bridge: vmbr0, mac: '" + bridgeMAC + "'}\n      uplink: {parent_mac: '02:00:00:00:00:77', parent_port: 2}\n"
		}
	}
	oldPVEPath := writeFixture(t, dir, "old-pve.yaml", []byte(oldPVEYaml))
	pvecfg, err := config.LoadDoctor(oldPVEPath)
	if err != nil {
		t.Fatal(err)
	}
	for _, s := range pvecfg.Instances {
		p := s.Projection
		store, err := identity.OpenProjection(s.UniFi.StateDir, s.UniFi.InformURL, p.Model, p.Binding.BridgeMAC, p.Binding)
		if err != nil {
			t.Fatal(err)
		}
		if err = store.SaveSession(identity.Session{Adopted: true, Key: key, Mode: identity.CBC, ConfigVersion: "old-pve"}); err != nil {
			t.Fatal(err)
		}
		oldPVERecords = append(oldPVERecords, store.Current())
		store.Close()
		// Historical slot artifacts are deliberately not copied.
		if err = os.WriteFile(filepath.Join(s.UniFi.StateDir, "pve-slots.json"), []byte("legacy slot artifact"), 0600); err != nil {
			t.Fatal(err)
		}
	}
	oldFiles := map[string][]byte{}
	for _, s := range append([]config.Config{router}, pvecfg.Instances...) {
		path := filepath.Join(s.UniFi.StateDir, "identity.json")
		data, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		oldFiles[path] = data
	}
	root := filepath.Join(dir, "compact-state")
	newBody := fmt.Sprintf(`version: 3
state_root: %s
controller: {inform_url: %s, client_ownership: pve-preferred}
sources:
  router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id_file: %s, secret_file: %s}
    mode: switch
    identity_mac: '%s'
    uplink: ether1
    port_speed: true
    poe_inventory: true
    poe_capability_profile: rb5009upr-48v
    wired_clients: {untagged_vlan: 1}
  pve:
    kind: proxmox
    endpoint: https://pve.example.invalid:8006
    ca_file: %s
    auth: {id_file: %s, secret_file: %s}
    nodes: [node-a,node-b]
    node_overrides:
      node-a:
        bridge_identity: {bridge: vmbr0, mac: '%s'}
        guest_ids: [101,100]
        lxc_runtime: {guest_ids: [101]}
        uplink: {parent_mac: '02:00:00:00:00:77', parent_port: 2}
`, root, router.UniFi.InformURL, router.RouterOS.Endpoint, ca, router.RouterOS.UsernameFile, router.RouterOS.PasswordFile, flexMAC, ca, id, secret, bridgeMAC)
	newPath := writeFixture(t, dir, "compact.yaml", []byte(newBody))
	invoke := func(mode string, paths ...string) (int, string) {
		t.Helper()
		args := []string{"-config", newPath}
		for _, p := range paths {
			args = append(args, mode, p)
		}
		var out, logs bytes.Buffer
		code := run(t.Context(), args, &out, &logs)
		result := out.String() + logs.String()
		for _, private := range []string{key, privateMarker, "12345678-1234-1234-1234-123456789abc", dir, flexMAC, bridgeMAC} {
			if strings.Contains(result, private) {
				t.Fatal("migration leaked identity/secret/path")
			}
		}
		return code, result
	}
	if code, result := invoke("-migration-plan", oldRouterPath, oldPVEPath); code != 0 || !strings.Contains(result, "1 RouterOS switch identities, 2 Proxmox node identities") {
		t.Fatalf("plan %d: %s", code, result)
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("plan created target")
	}
	// Plan is read-only even while a legacy process lock is held; import must
	// refuse until every original identity lock is available.
	if code, result := invoke("-migration-import", oldRouterPath, oldPVEPath); code != 1 || !strings.Contains(result, "lock is in use") {
		t.Fatalf("locked import %d %s", code, result)
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("locked old import created target")
	}
	flex.Close()
	// No partial coverage or duplicate input is accepted.
	if code, _ := invoke("-migration-plan", oldRouterPath); code != 1 {
		t.Fatal("incomplete mixed migration accepted")
	}
	if code, _ := invoke("-migration-plan", oldRouterPath, oldPVEPath, oldRouterPath); code != 1 {
		t.Fatal("duplicated source accepted")
	}
	if code, result := invoke("-migration-import", oldRouterPath, oldPVEPath); code != 0 || !strings.Contains(result, "Imported 1 RouterOS switch identities and 2 Proxmox node identities atomically") {
		t.Fatalf("import %d: %s", code, result)
	}
	for path, expected := range oldFiles {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, expected) {
			t.Fatal("old identity bytes changed")
		}
	}
	cfg, err := config.LoadDoctor(newPath)
	if err != nil {
		t.Fatal(err)
	}
	r, err := cfg.Compact.RouterOSInstance("router")
	if err != nil {
		t.Fatal(err)
	}
	targets := []config.Config{r}
	for _, node := range []string{"node-a", "node-b"} {
		s, err := cfg.Compact.PVEInstance("pve", node)
		if err != nil {
			t.Fatal(err)
		}
		targets = append(targets, s)
	}
	originals := append([]identity.Record{flexRecord}, oldPVERecords...)
	for i, s := range targets {
		entries, err := os.ReadDir(s.UniFi.StateDir)
		if err != nil || len(entries) != 1 || entries[0].Name() != "identity.json" {
			t.Fatal("import copied lock or historical artifact")
		}
		p := s.Projection
		explicit := p.Binding.BridgeMAC
		if !p.IsProxmox() {
			explicit = p.Binding.DeviceMAC
		}
		store, err := identity.OpenProjection(s.UniFi.StateDir, s.UniFi.InformURL, p.Model, explicit, p.Binding)
		if err != nil {
			t.Fatal(err)
		}
		imported := store.Current()
		store.Close()
		expected := originals[i]
		if imported.Version != 2 || imported.Binding != p.Binding || imported.MAC != expected.MAC || imported.Serial != expected.Serial || imported.Session != expected.Session || imported.Model != expected.Model || imported.InformURL != expected.InformURL {
			t.Fatal("identity/session not preserved exactly")
		}
	}
	if code, _ := invoke("-migration-import", oldRouterPath, oldPVEPath); code != 1 {
		t.Fatal("existing destination overwritten")
	}
	for path, expected := range oldFiles {
		data, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(data, expected) {
			t.Fatal("old identity bytes changed after refusal")
		}
	}
}

func TestCompactMigrationRefusesIncompatibleTargetWithoutWrites(t *testing.T) {
	dir, legacy := configFixture(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	oldPath := writeFixture(t, dir, "old.yaml", []byte(withoutPortMappings(legacy)+"mode: switch-only\n"))
	old, err := config.LoadDoctor(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := identity.OpenCompanion(old.UniFi.StateDir, old.UniFi.InformURL)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	root := filepath.Join(dir, "target")
	base := fmt.Sprintf(`version: 3
state_root: %s
controller: {inform_url: %s}
sources:
  router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id_file: %s, secret_file: %s}
    mode: switch
`, root, old.UniFi.InformURL, old.RouterOS.Endpoint, old.RouterOS.CAFile, old.RouterOS.UsernameFile, old.RouterOS.PasswordFile)
	for _, tc := range []struct{ name, body string }{
		{"endpoint", strings.Replace(base, old.RouterOS.Endpoint, "different.example.invalid:8729", 1)},
		{"controller", strings.Replace(base, old.UniFi.InformURL, "http://other.example.invalid/inform", 1)},
		{"mode", strings.Replace(base, "mode: switch", "mode: gateway", 1)},
		{"new explicit identity", base + "    identity_mac: '02:00:00:00:00:44'\n"},
		{"new wired scope", base + "    wired_clients: true\n"},
		{"new speed option", base + "    port_speed: true\n"},
		{"new uplink", base + "    uplink: ether1\n"},
		{"nested target", strings.Replace(base, root, filepath.Join(old.UniFi.StateDir, "new"), 1)},
	} {
		t.Run(tc.name, func(t *testing.T) {
			path := writeFixture(t, dir, "new.yaml", []byte(tc.body))
			var out, logs bytes.Buffer
			code := run(t.Context(), []string{"-config", path, "-migration-import", oldPath}, &out, &logs)
			if code != 1 {
				t.Fatal("incompatible migration accepted")
			}
			if _, err = os.Stat(root); !os.IsNotExist(err) {
				t.Fatal("incompatible import created target")
			}
			if _, err = os.Stat(filepath.Join(old.UniFi.StateDir, "new")); !os.IsNotExist(err) {
				t.Fatal("nested old state mutated")
			}
		})
	}
}

func TestCompactDeclaredSwitchExplicitUplinkExistingTelemetryPath(t *testing.T) {
	const mac = "00:11:22:33:44:55"
	const key = "0123456789abcdef0123456789abcdef"
	var missing atomic.Bool
	router, caBytes := mappingRouterFixture(t, &missing, true, "ether1", false, "")
	messages := make(chan map[string]any, 8)
	var controllerURL atomic.Value
	ctl := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		packet, err := wire.Decode(data, key)
		if err != nil {
			packet, err = wire.Decode(data, wire.DefaultKey)
		}
		if err != nil {
			t.Error("invalid inform frame")
			return
		}
		var msg map[string]any
		if json.Unmarshal(packet.Payload, &msg) != nil || msg["mac"] != mac || msg["model"] != "USWED37" {
			t.Error("explicit identity/model not preserved")
			return
		}
		if msg["default"] == true {
			reply := wire.Packet{MAC: packet.MAC, Payload: []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, key, controllerURL.Load().(string)))}
			encoded, _ := reply.Encode(wire.DefaultKey)
			w.Write(encoded)
			return
		}
		select {
		case messages <- msg:
		default:
		}
		w.WriteHeader(204)
	}))
	defer ctl.Close()
	controllerURL.Store(ctl.URL + "/inform")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", caBytes)
	secret := writeFixture(t, dir, "secret", []byte(privateMarker))
	body := fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 1s, timeout: 500ms}
controller: {inform_url: %s}
sources:
  router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id: %q, secret_file: %s}
    mode: switch
    identity_mac: '%s'
    uplink: ether1
    port_speed: true
    poe_inventory: true
    poe_capability_profile: rb5009upr-48v
`, filepath.Join(dir, "state"), controllerURL.Load(), router, ca, privateMarker, secret, mac)
	path := writeFixture(t, dir, "compact.yaml", []byte(body))
	ctx, cancel := context.WithTimeout(t.Context(), 12*time.Second)
	defer cancel()
	var out, logs bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"-config", path}, &out, &logs) }()
	select {
	case msg := <-messages:
		rows := msg["port_table"].([]any)
		for i, raw := range rows {
			row := raw.(map[string]any)
			if row["is_uplink"] != (i == 0) {
				t.Fatal("explicit ether1 uplink not mapped")
			}
		}
	case <-ctx.Done():
		t.Fatal("declared switch did not inform")
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("compact explicit switch exited %d: %s", code, logs.String())
	}
}

func TestCompactMigrationRefusesLegacyAutoWiredScopeEvenWithEqualSettings(t *testing.T) {
	dir, legacy := configFixture(t)
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	oldPath := writeFixture(t, dir, "old.yaml", []byte(withoutPortMappings(legacy)+"mode: switch-only\nswitch: {wired_clients: {untagged_vlan: 1}}\n"))
	old, err := config.LoadDoctor(oldPath)
	if err != nil {
		t.Fatal(err)
	}
	store, err := identity.OpenCompanion(old.UniFi.StateDir, old.UniFi.InformURL)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	root := filepath.Join(dir, "target")
	body := fmt.Sprintf(`version: 3
state_root: %s
controller: {inform_url: %s}
sources:
  router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id_file: %s, secret_file: %s}
    mode: switch
    wired_clients: {untagged_vlan: 1}
`, root, old.UniFi.InformURL, old.RouterOS.Endpoint, old.RouterOS.CAFile, old.RouterOS.UsernameFile, old.RouterOS.PasswordFile)
	path := writeFixture(t, dir, "new.yaml", []byte(body))
	for _, mode := range []string{"-migration-plan", "-migration-import"} {
		var out, logs bytes.Buffer
		if code := run(t.Context(), []string{"-config", path, mode, oldPath}, &out, &logs); code != 1 || !strings.Contains(out.String(), "legacy automatic switch wired clients may include routed-only clients") {
			t.Fatalf("silent narrowing %d %s", code, out.String())
		}
		if _, err = os.Stat(root); !os.IsNotExist(err) {
			t.Fatal("unsupported wired scope created target")
		}
	}
}
