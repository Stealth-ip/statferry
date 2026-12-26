package config

import (
	"strings"
	"testing"
)

func TestCompactWiredClientsExplicitSwitchOnlyStrictShape(t *testing.T) {
	f := newMultiFixture(t)
	base := compactFixture(f)
	for _, tc := range []struct {
		name, field    string
		valid, enabled bool
		vlan           int
		bridge         string
	}{
		{"true", "true", true, true, 0, ""},
		{"false", "false", true, false, 0, ""},
		{"empty object", "{}", true, true, 0, ""},
		{"explicit native", "{bridge: bridge1, untagged_vlan: 1}", true, true, 1, "bridge1"},
		{"zero fallback", "{untagged_vlan: 0}", true, true, 0, ""},
		{"string boolean", "'true'", false, false, 0, ""},
		{"uppercase boolean", "TRUE", false, false, 0, ""},
		{"unknown", "{mac: '02:00:00:00:00:01'}", false, false, 0, ""},
		{"wrong bridge", "{bridge: 1}", false, false, 0, ""},
		{"wrong vlan", "{untagged_vlan: '1'}", false, false, 0, ""},
		{"negative vlan", "{untagged_vlan: -1}", false, false, 0, ""},
		{"large vlan", "{untagged_vlan: 4095}", false, false, 0, ""},
		{"duplicate vlan", "{untagged_vlan: 1, untagged_vlan: 2}", false, false, 0, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			body := strings.Replace(base, "    mode: switch", "    mode: switch\n    wired_clients: "+tc.field, 1)
			cfg, err := Load(f.write(t, body))
			if (err == nil) != tc.valid {
				t.Fatalf("validity=%v err=%v", tc.valid, err)
			}
			if !tc.valid {
				return
			}
			r, err := cfg.Compact.RouterOSInstance("mikrotik")
			if err != nil {
				t.Fatal(err)
			}
			enabled := r.Switch != nil && r.Switch.WiredClients != nil
			if enabled != tc.enabled {
				t.Fatal("opt-in changed")
			}
			if enabled && (r.Switch.WiredClients.Bridge != tc.bridge || r.Switch.WiredClients.UntaggedVLAN != tc.vlan) {
				t.Fatal("mapping defaults changed")
			}
		})
	}
	for _, body := range []string{
		strings.Replace(base, "    mode: switch", "    mode: gateway\n    wired_clients: true", 1),
		strings.Replace(base, "    kind: proxmox", "    kind: proxmox\n    wired_clients: true", 1),
	} {
		if _, err := Load(f.write(t, body)); err == nil {
			t.Fatal("non-switch wired client setting accepted")
		}
	}
	policy := strings.Replace(base, "controller:\n", "controller:\n  client_ownership: pve-preferred\n", 1)
	cfg, err := Load(f.write(t, policy))
	if err != nil || !cfg.Compact.SupportsCompactRuntime() || !cfg.Compact.PreferPVEClients() {
		t.Fatal("explicit mixed policy not activated")
	}
}
