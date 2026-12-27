package config

import (
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"statferry/internal/source"
)

func compactFixture(f multiFixture) string {
	return fmt.Sprintf(`version: 3
controller:
  inform_url: http://unifi.example.invalid:8080/inform
sources:
  mikrotik:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: %s
    auth:
      id: statferry
      secret_file: %s
    mode: switch
  proxmox:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth:
      id_file: %s
      secret_file: %s
    node_overrides:
      node-a:
        bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:11'}
        guest_ids: [100,101]
        lxc_runtime: {guest_ids: [101]}
        uplink: {parent_mac: '02:00:00:00:00:22', parent_port: 2}
`, f.ca, f.secret, f.endpoint, f.ca, f.id, f.secret)
}
func TestCompactV3DefaultsAndExplicitOptionsDoNotActivate(t *testing.T) {
	f := newMultiFixture(t)
	body := compactFixture(f)
	absentRoot := filepath.Join(f.root, "not-created")
	for _, tc := range []struct {
		name, config string
		root         string
		polling      Polling
		interval     time.Duration
	}{
		{"default", body, defaultCompactStateRoot, Polling{30 * time.Second, 15 * time.Second}, 5 * time.Second},
		{"overrides", strings.Replace(body, "controller:\n", "state_root: "+absentRoot+"\npolling: {interval: 45s, timeout: 25s}\ncontroller:\n  inform_interval: 8s\n  client_ownership: pve-preferred\n", 1), absentRoot, Polling{45 * time.Second, 25 * time.Second}, 8 * time.Second},
	} {
		t.Run(tc.name, func(t *testing.T) {
			cfg, err := Load(f.write(t, tc.config))
			if err != nil {
				t.Fatal(err)
			}
			if cfg.Compact == nil || cfg.Instances != nil || cfg.Projection != nil || cfg.Proxmox != nil || cfg.RouterOS != (RouterOS{}) {
				t.Fatal("compact config translated into runtime")
			}
			c := cfg.Compact
			if string(c.StateRoot) != tc.root || c.Polling != tc.polling || c.Controller.InformInterval != tc.interval || len(c.Sources) != 2 {
				t.Fatal("compact defaults lost")
			}
			p, r := c.Sources["proxmox"], c.Sources["mikrotik"]
			if p.Kind != source.Proxmox || r.Kind != source.RouterOS || p.Nodes != nil || len(p.Bridges) != 1 || p.Bridges[0] != "vmbr0" || len(p.NodeOverrides) != 1 {
				t.Fatal("auto-discovery or bridge defaults lost")
			}
			if p.Auth.ID != nil || p.Auth.IDFile == nil || r.Auth.ID == nil || r.Auth.IDFile != nil {
				t.Fatal("auth selection lost")
			}
			if _, _, err := LoadRouterOS(f.write(t, tc.config)); err == nil {
				t.Fatal("legacy diagnostic accepted compact")
			}
			if _, err := os.Stat(absentRoot); !os.IsNotExist(err) {
				t.Fatal("check created state root")
			}
		})
	}
}
func TestCompactV3StrictShapeAndSanitizedFailures(t *testing.T) {
	f := newMultiFixture(t)
	base := compactFixture(f)
	replace := func(a, b string) string { return strings.Replace(base, a, b, 1) }
	cases := map[string]string{
		"mixed instances":           base + "instances: []\n",
		"mixed legacy":              base + "routeros: {}\n",
		"unknown controller":        replace("  inform_url:", "  hidden: true\n  inform_url:"),
		"unknown source":            replace("    kind: routeros", "    kind: routeros\n    token: private-secret-value"),
		"unknown override":          replace("      node-a:", "      node-a:\n        identity: private-secret-value"),
		"missing controller":        "version: 3\nsources: {}\n",
		"missing sources":           "version: 3\ncontroller: {inform_url: http://unifi:8080/inform}\n",
		"empty sources":             replace("sources:\n", "sources: {}\nunused:\n"),
		"duplicate source":          replace("  proxmox:\n", "  mikrotik:\n"),
		"nonstring key":             replace("  mikrotik:\n", "  123:\n"),
		"bad source key":            replace("  mikrotik:\n", "  ../unsafe:\n"),
		"uppercase source":          replace("  mikrotik:\n", "  MikroTik:\n"),
		"alias":                     replace("    kind: routeros", "    kind: &ref routeros"),
		"null":                      replace("    mode: switch", "    mode: null"),
		"second doc":                base + "---\nversion: 2\n",
		"numeric username":          replace("id: statferry", "id: 123"),
		"both auth choices":         replace("id: statferry", "id: statferry\n      id_file: "+f.id),
		"neither auth choice":       replace("      id: statferry\n", ""),
		"inline secret":             replace("      secret_file: "+f.secret, "      secret: private-secret-value"),
		"missing secret file":       replace("      secret_file: "+f.secret, "      secret_file: /missing/private-secret-value"),
		"relative path":             replace("      secret_file: "+f.secret, "      secret_file: private-secret-value"),
		"bad CA":                    replace("ca_file: "+f.ca, "ca_file: /missing/private-secret-value"),
		"PVE root ID":               replace("      id_file: "+f.id, "      id: 'root@pam!private-secret-value'"),
		"bad PVE ID":                replace("      id_file: "+f.id, "      id: private-secret-value"),
		"bad PVE secret":            replace("      id_file: "+f.id+"\n      secret_file: "+f.secret, "      id_file: "+f.id+"\n      secret_file: "+f.id),
		"missing RouterOS mode":     replace("    mode: switch\n", ""),
		"unsupported RouterOS mode": replace("    mode: switch", "    mode: switch-only"),
		"unsupported kind":          replace("kind: routeros", "kind: docker"),
		"wrong kind field":          replace("    mode: switch", "    mode: switch\n    nodes: []"),
		"wrong PVE field":           replace("    kind: proxmox", "    kind: proxmox\n    mode: gateway"),
		"invalid RouterOS endpoint": replace("192.0.2.1:8729", "http://private-secret-value@example:8729"),
		"invalid PVE endpoint":      replace(f.endpoint, f.endpoint+"/api2/json"),
		"invalid controller":        replace("http://unifi.example.invalid:8080/inform", "http://private-secret-value@unifi/inform"),
		"invalid state root":        replace("controller:\n", "state_root: /\ncontroller:\n"),
		"traversal state root":      replace("controller:\n", "state_root: /var/lib/../private-secret-value\ncontroller:\n"),
		"invalid timings":           replace("controller:\n", "polling: {interval: 0s, timeout: 5s}\ncontroller:\n"),
		"invalid inform":            replace("controller:\n", "controller:\n  inform_interval: 0s\n"),
		"timeout PVE bound":         replace("controller:\n", "polling: {interval: 2m, timeout: 90s}\ncontroller:\n"),
		"invalid ownership":         replace("controller:\n", "controller:\n  client_ownership: private-secret-value\n"),
		"empty nodes":               replace("    node_overrides:", "    nodes: []\n    node_overrides:"),
		"duplicate nodes":           replace("    node_overrides:", "    nodes: [node-a,node-a]\n    node_overrides:"),
		"bad node":                  replace("      node-a:", "      ../bad:"),
		"numeric node":              replace("      node-a:", "      123:"),
		"outside explicit scope":    replace("    node_overrides:", "    nodes: [node-b]\n    node_overrides:"),
		"bad bridge":                replace("bridge: vmbr0", "bridge: vmbr9"),
		"empty bridges":             replace("    node_overrides:", "    bridges: []\n    node_overrides:"),
		"invalid bridge identity":   replace("02:00:00:00:00:11", "ff:ff:ff:ff:ff:ff"),
		"numeric interval":          replace("controller:\n", "polling: {interval: 30, timeout: 15s}\ncontroller:\n"),
		"fractional ID":             replace("guest_ids: [100,101]", "guest_ids: [100.5,101]"),
		"string ID":                 replace("guest_ids: [100,101]", "guest_ids: ['100',101]"),
		"float parent port":         replace("parent_port: 2", "parent_port: 2.5"),
		"invalid guest IDs":         replace("guest_ids: [100,101]", "guest_ids: [100,100]"),
		"invalid LXC scope":         replace("lxc_runtime: {guest_ids: [101]}", "lxc_runtime: {guest_ids: [102]}"),
		"parent conflict":           replace("02:00:00:00:00:22", "02:00:00:00:00:11"),
	}
	for name, body := range cases {
		t.Run(name, func(t *testing.T) {
			_, err := Load(f.write(t, body))
			if err == nil {
				t.Fatal("invalid compact config accepted")
			}
			for _, secret := range []string{"private-secret-value", f.ca, f.id, f.secret, f.root} {
				if strings.Contains(err.Error(), secret) {
					t.Fatalf("private value emitted in validation error: %v", err)
				}
			}
		})
	}
}
func TestCompactV3NodeAndSourceBounds(t *testing.T) {
	f := newMultiFixture(t)
	base := compactFixture(f)
	extra := fmt.Sprintf(`  duplicate-pve:
    kind: proxmox
    endpoint: %s/
    ca_file: %s
    auth: {id_file: %s, secret_file: %s}
`, f.endpoint, f.ca, f.id, f.secret)
	if _, err := Load(f.write(t, base+extra)); err == nil {
		t.Fatal("duplicate canonical PVE endpoint accepted")
	}
	nodes := strings.Replace(base, "    node_overrides:", "    nodes: [node-a,node-b,node-c,node-d,node-e,node-f,node-g,node-h,node-i]\n    node_overrides:", 1)
	if _, err := Load(f.write(t, nodes)); err == nil {
		t.Fatal("more than 8 nodes accepted")
	}
	many := base
	for i := 0; i < 7; i++ {
		many += fmt.Sprintf(`  router-%d:
    kind: routeros
    endpoint: 192.0.2.%d:8729
    ca_file: %s
    auth: {id: statferry, secret_file: %s}
    mode: gateway
`, i, i+20, f.ca, f.secret)
	}
	if _, err := Load(f.write(t, many)); err == nil {
		t.Fatal("more than 8 sources accepted")
	}
}

func TestCompactV3DynamicKeysAreNotSchemaFieldNames(t *testing.T) {
	f := newMultiFixture(t)
	for _, sourceName := range []string{"timeout", "interval"} {
		for _, nodeName := range []string{"guest_ids", "parent_port", "inform_interval", "timeout"} {
			body := strings.Replace(compactFixture(f), "  mikrotik:\n", "  "+sourceName+":\n", 1)
			body = strings.Replace(body, "      node-a:", "      "+nodeName+":", 1)
			result, err := Load(f.write(t, body))
			if err != nil {
				t.Fatalf("valid dynamic names should not be interpreted as schema keys: %v", err)
			}
			if _, ok := result.Compact.Sources[sourceName]; !ok {
				t.Fatal("source key changed")
			}
			if _, ok := result.Compact.Sources["proxmox"].NodeOverrides[nodeName]; !ok {
				t.Fatal("node key changed")
			}
		}
	}
}

func TestCompactPVENativeVLANStrictScopeAndInheritance(t *testing.T) {
	f := newMultiFixture(t)
	base := compactFixture(f)
	sourceField := func(s, value string) string {
		return strings.Replace(s, "    kind: proxmox\n", "    kind: proxmox\n    native_vlan: "+value+"\n", 1)
	}
	nodeField := func(s, field string) string {
		return strings.Replace(s, "      node-a:\n", "      node-a:\n        "+field+"\n", 1)
	}
	withOtherBridge := func(s string) string {
		s = nodeField(s, "bridges: [vmbr1]")
		return strings.Replace(s, "bridge_identity: {bridge: vmbr0", "bridge_identity: {bridge: vmbr1", 1)
	}
	for _, tc := range []struct {
		name, body   string
		wantA, wantB int
	}{
		{"unknown by default", base, 0, 0},
		{"source inherited", sourceField(base, "1"), 1, 1},
		{"override supersedes", nodeField(sourceField(base, "1"), "native_vlan: 4094"), 4094, 1},
		{"new bridge does not inherit", withOtherBridge(sourceField(base, "1")), 0, 1},
		{"new bridge independently scoped", nodeField(withOtherBridge(sourceField(base, "1")), "native_vlan: 20"), 20, 1},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings, err := Load(f.write(t, tc.body))
			if err != nil {
				t.Fatal(err)
			}
			for node, want := range map[string]int{"node-a": tc.wantA, "node-b": tc.wantB} {
				instance, err := settings.Compact.PVEInstance("proxmox", node)
				if err != nil || instance.Proxmox.NativeVLAN != want {
					t.Fatal("native VLAN escaped configured bridge scope or changed defaults")
				}
			}
		})
	}
	for _, bad := range []string{"0", "-1", "4095", "1.5", "null", "true", "'1'", "0x1", "01"} {
		for _, input := range []string{sourceField(base, bad), nodeField(base, "native_vlan: "+bad)} {
			if _, err := Load(f.write(t, input)); err == nil {
				t.Fatalf("accepted invalid native_vlan %q", bad)
			}
		}
	}
	cases := []string{
		strings.Replace(sourceField(base, "1"), "    node_overrides:", "    bridges: [vmbr0,vmbr1]\n    node_overrides:", 1),
		nodeField(nodeField(base, "native_vlan: 1"), "bridges: [vmbr0,vmbr1]"),
		strings.Replace(base, "    mode: switch", "    mode: switch\n    native_vlan: 1", 1),
	}
	for _, input := range cases {
		if _, err := Load(f.write(t, input)); err == nil {
			t.Fatal("accepted ambiguous or RouterOS native_vlan")
		}
	}
}
