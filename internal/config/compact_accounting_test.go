package config

import (
	"strings"
	"testing"
)

func TestCompactConntrackObservedOptInAndStrictScope(t *testing.T) {
	f := newMultiFixture(t)
	base := compactFixture(f)
	paired := strings.Replace(base, "    mode: switch", "    mode: gateway\n    companion: {identity_mac: '02:00:00:00:00:31', wired_clients: {untagged_vlan: 1}}", 1)
	bare := strings.Replace(paired, "    mode: gateway", "    mode: gateway\n    client_accounting: conntrack-observed", 1)
	opt := strings.Replace(bare, "controller:\n", "controller:\n  api: {endpoint: "+f.endpoint+", username: reader, password_file: "+f.secret+", ca_file: "+f.ca+"}\n", 1)
	for _, tc := range []struct {
		name, body string
		want       bool
	}{
		{"omitted", paired, false}, {"explicit", opt, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(f.write(t, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			primary, err := cfg.Compact.RouterOSInstance("mikrotik")
			if err != nil {
				t.Fatal(err)
			}
			if (primary.ClientAccounting == ClientAccountingConntrackObserved) != tc.want || (primary.ControllerAPI != nil) != tc.want {
				t.Fatal("wrong opt-in state")
			}
			companion, err := cfg.Compact.RouterOSCompanionInstance("mikrotik", primary)
			if err != nil {
				t.Fatal(err)
			}
			if companion.ClientAccounting != "" || companion.ControllerAPI != nil {
				t.Fatal("accounting leaked into switch projection")
			}
		})
	}
	for _, body := range []string{
		bare,
		strings.Replace(opt, "username: reader", "username: 42", 1),
		strings.Replace(opt, "username: reader", "key_file: "+f.secret, 1),
		strings.Replace(opt, "username: reader", "username: reader, site: '../default'", 1),
		strings.Replace(opt, "    client_accounting: conntrack-observed\n", "", 1),
		strings.Replace(opt, "untagged_vlan: 1", "untagged_vlan: 2", 1),
		strings.Replace(opt, "endpoint: "+f.endpoint, "endpoint: "+f.endpoint+"/api", 1),
		strings.Replace(opt, "https://", "http://", 1),
		strings.Replace(opt, "password_file: "+f.secret, "password_file: /nonexistent/unifi-password", 1),
		strings.Replace(base, "    mode: switch", "    mode: switch\n    client_accounting: conntrack-observed", 1),
		strings.Replace(opt, "    companion: {identity_mac: '02:00:00:00:00:31', wired_clients: {untagged_vlan: 1}}\n", "", 1),
		strings.Replace(opt, "wired_clients: {untagged_vlan: 1}", "wired_clients: true", 1),
		strings.Replace(opt, "wired_clients: {untagged_vlan: 1}", "wired_clients: false", 1),
		strings.Replace(opt, "conntrack-observed", "true", 1),
		strings.Replace(opt, "conntrack-observed", "unknown", 1),
		strings.Replace(base, "    kind: proxmox", "    kind: proxmox\n    client_accounting: conntrack-observed", 1),
		strings.Replace(opt, "  proxmox:", "  second-router:\n    kind: routeros\n    endpoint: 192.0.2.2:8729\n    ca_file: "+f.ca+"\n    auth: {id: statferry, secret_file: "+f.secret+"}\n    mode: gateway\n  proxmox:", 1),
	} {
		if _, err := Load(f.write(t, body)); err == nil {
			t.Fatal("unsupported accounting configuration accepted")
		}
	}
}
