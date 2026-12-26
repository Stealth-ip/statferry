package config

import (
	"bytes"
	"os"
	"path/filepath"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"strings"
	"testing"
)

// Offline operator cutover copies only the existing bound gateway record
// and its proof to a new empty root. Prior PVE generated identity bytes remain
// untouched; it is not a same-model MAC rewrite or source rename workaround.
func TestCompactTopologyOfflineGatewayTransferAndPairAdmission(t *testing.T) {
	f := newMultiFixture(t)
	if e := os.Chmod(f.root, 0700); e != nil {
		t.Fatal(e)
	}
	oldRoot := filepath.Join(f.root, "old-state")
	newRoot := filepath.Join(f.root, "new-state")
	body := strings.Split(compactFixture(f), "    node_overrides:")[0]
	body = strings.Replace(body, "    mode: switch", "    mode: gateway", 1)
	load := func(root, body string) *CompactConfig {
		t.Helper()
		body = strings.Replace(body, "controller:\n", "state_root: "+root+"\ncontroller:\n", 1)
		cfg, err := Load(f.write(t, body))
		if err != nil {
			t.Fatal(err)
		}
		return cfg.Compact
	}
	old := load(oldRoot, body)
	open := func(c *CompactConfig, s Config) *identity.Store {
		t.Helper()
		if err := c.PrepareStateDirectory(s.UniFi.StateDir); err != nil {
			t.Fatal(err)
		}
		p := s.Projection
		mac := p.Binding.DeviceMAC
		if p.IsProxmox() {
			mac = p.Binding.BridgeMAC
		}
		st, err := identity.OpenProjection(s.UniFi.StateDir, s.UniFi.InformURL, p.Model, mac, p.Binding)
		if err != nil {
			t.Fatal(err)
		}
		return st
	}
	gateway, _ := old.RouterOSInstance("mikrotik")
	st := open(old, gateway)
	if slot, e := st.AutomaticWANSlot(5); e != nil || slot != 5 {
		t.Fatal(slot, e)
	}
	adopted := identity.Session{Adopted: true, Mode: identity.GCM, Key: "0123456789abcdef0123456789abcdef", ConfigVersion: "fixture"}
	if e := st.SaveSession(adopted); e != nil {
		t.Fatal(e)
	}
	oldRecord := st.Current()
	st.Close()
	oldGuests := map[string][]byte{}
	for _, n := range []string{"node-a", "node-b"} {
		g, e := old.PVEInstance("proxmox", n)
		if e != nil {
			t.Fatal(e)
		}
		st = open(old, g)
		if e = st.SaveSession(adopted); e != nil {
			t.Fatal(e)
		}
		st.Close()
		path := filepath.Join(g.UniFi.StateDir, "identity.json")
		raw, e := os.ReadFile(path)
		if e != nil {
			t.Fatal(e)
		}
		oldGuests[path] = raw
	}
	paired := strings.Replace(body, "    mode: gateway", "    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:41', wired_clients: true}", 1) + "    node_overrides:\n      node-a:\n        bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:42'}\n      node-b:\n        bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:43'}\n"
	unsafe := load(oldRoot, paired)
	m, e := unsafe.CompactStatePreflight()
	if e != nil {
		t.Fatal(e)
	}
	all, e := unsafe.ConfiguredInstances()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.PreflightInstances(all); e == nil {
		t.Fatal("old generated PVE identity silently changed")
	}
	next := load(newRoot, paired)
	primary, e := next.RouterOSInstance("mikrotik")
	if e != nil {
		t.Fatal(e)
	}
	companion, e := next.RouterOSCompanionInstance("mikrotik", primary)
	if e != nil {
		t.Fatal(e)
	}
	if primary.Projection.Binding != gateway.Projection.Binding || primary.Projection.Model != profile.GatewayFiber || companion.Projection.Binding == primary.Projection.Binding || companion.Projection.Model != profile.Flex25G8PoE {
		t.Fatal("primary binding changed or pair collision")
	}
	if e = next.PrepareStateDirectory(primary.UniFi.StateDir); e != nil {
		t.Fatal(e)
	}
	for _, name := range []string{"identity.json", ".automatic-wan-layout"} {
		raw, e := os.ReadFile(filepath.Join(gateway.UniFi.StateDir, name))
		if e != nil {
			t.Fatal(e)
		}
		if e = os.WriteFile(filepath.Join(primary.UniFi.StateDir, name), raw, 0600); e != nil {
			t.Fatal(e)
		}
	}
	m, e = next.CompactStatePreflight()
	if e != nil {
		t.Fatal(e)
	}
	all, e = next.ConfiguredInstances()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.PreflightInstances(all); e != nil {
		t.Fatal(e)
	}
	st = open(next, primary)
	if st.Current() != oldRecord {
		t.Fatal("gateway session changed")
	}
	if slot, e := st.AutomaticWANSlot(5); e != nil || slot != 5 {
		t.Fatal(slot, e)
	}
	st.Close()
	for _, s := range all {
		if s.Projection.Model == profile.GatewayFiber {
			continue
		}
		st = open(next, s)
		if st.Current().Session.Adopted {
			t.Fatal("fresh companion/PVE was silently adopted")
		}
		st.Close()
	}
	m, e = next.CompactStatePreflight()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.PreflightInstances(all); e != nil {
		t.Fatal(e)
	}
	for path, raw := range oldGuests {
		after, e := os.ReadFile(path)
		if e != nil || !bytes.Equal(after, raw) {
			t.Fatal("old PVE record changed")
		}
	}
	oldRaw, e := os.ReadFile(filepath.Join(gateway.UniFi.StateDir, "identity.json"))
	if e != nil {
		t.Fatal(e)
	}
	copied, e := os.ReadFile(filepath.Join(primary.UniFi.StateDir, "identity.json"))
	if e != nil || !bytes.Equal(oldRaw, copied) {
		t.Fatal("old gateway record changed")
	}
	// A known port6 conflict fails preflight without rewriting the saved slot.
	st = open(next, primary)
	bad := adopted
	bad.ConfigVersion = "fixture-2"
	bad.VirtualWANSlot = 6
	if e = st.SaveSession(bad); e != nil {
		t.Fatal(e)
	}
	st.Close()
	m, e = next.CompactStatePreflight()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = m.PreflightInstances(all); e == nil {
		t.Fatal("reserved logical WAN slot accepted")
	}
	st = open(next, primary)
	if st.Current().Session.VirtualWANSlot != 6 {
		t.Fatal("preflight mutated WAN slot")
	}
	st.Close()
}

func TestCompactCompanionStrictConfig(t *testing.T) {
	f := newMultiFixture(t)
	base := compactFixture(f)
	for _, a := range []string{
		"    mode: switch\n    companion: {identity_mac: '02:00:00:00:00:41'}",
		"    mode: gateway\n    companion: {}",
		"    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:11'}",
		"    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:41', wired_clients: {untagged_vlan: '1'}}",
		"    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:41', unsupported: true}",
	} {
		if _, e := Load(f.write(t, strings.Replace(base, "    mode: switch", a, 1))); e == nil {
			t.Fatalf("invalid companion accepted: %s", a)
		}
	}
}

func TestCompactCompanionRejectsManagedParentBeforeState(t *testing.T) {
	f := newMultiFixture(t)
	body := strings.Replace(compactFixture(f), "    mode: switch", "    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:22'}", 1)
	if _, e := Load(f.write(t, body)); e == nil {
		t.Fatal("managed companion parent accepted")
	}
	// Reverse YAML source order; semantic validation is order-independent.
	parts := strings.SplitN(body, "  mikrotik:\n", 2)
	parts2 := strings.SplitN(parts[1], "  proxmox:\n", 2)
	reversed := parts[0] + "  proxmox:\n" + parts2[1] + "  mikrotik:\n" + parts2[0]
	if _, e := Load(f.write(t, reversed)); e == nil {
		t.Fatal("managed parent accepted in reverse order")
	}
}

func TestCompactCompanionPreflightRejectsSiblingSymlink(t *testing.T) {
	f := newMultiFixture(t)
	if e := os.Chmod(f.root, 0700); e != nil {
		t.Fatal(e)
	}
	root := filepath.Join(f.root, "state")
	body := strings.Replace(compactFixture(f), "controller:\n", "state_root: "+root+"\ncontroller:\n", 1)
	body = strings.Replace(body, "    mode: switch", "    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:41'}", 1)
	cfg, e := Load(f.write(t, body))
	if e != nil {
		t.Fatal(e)
	}
	base := filepath.Join(root, "sources", "mikrotik", "routeros")
	if e = os.MkdirAll(filepath.Join(base, "companion"), 0700); e != nil {
		t.Fatal(e)
	}
	outside := filepath.Join(f.root, "outside")
	if e = os.Mkdir(outside, 0700); e != nil {
		t.Fatal(e)
	}
	if e = os.Symlink(outside, filepath.Join(base, "primary")); e != nil {
		t.Fatal(e)
	}
	if _, e = cfg.Compact.CompactStatePreflight(); e == nil {
		t.Fatal("sibling symlink accepted")
	}
	rows, e := os.ReadDir(outside)
	if e != nil || len(rows) != 0 {
		t.Fatal("unsafe sibling caused write")
	}
}
