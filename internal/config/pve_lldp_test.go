package config

import (
	"strings"
	"testing"
)

func TestCompactPVELLDPOptInValidationAndTranslation(t *testing.T) {
	f := newMultiFixture(t)
	body := strings.Replace(compactFixture(f), "    kind: proxmox\n", "    kind: proxmox\n    native_vlan: 20\n", 1)
	good := "        lldp: {exporter_url: 'https://metrics.example.invalid:9100', interface: eno1, ca_file: " + f.ca + "}\n"
	c, err := Load(f.write(t, body+good))
	if err != nil {
		t.Fatal(err)
	}
	a, err := c.Compact.PVEInstance("proxmox", "node-a")
	if err != nil || a.PVELLDP == nil || a.PVELLDP.Interface != "eno1" || a.Proxmox.NativeVLAN != 20 || a.Projection.Binding.BridgeMAC != "02:00:00:00:00:11" || a.Projection.Uplink == nil {
		t.Fatal("missing observer, explicit bridge identity, or retained hint")
	}
	b, err := c.Compact.PVEInstance("proxmox", "node-b")
	if err != nil || b.PVELLDP != nil || b.Proxmox.NativeVLAN != 20 {
		t.Fatal("observer leaked to an unconfigured node")
	}
	for _, bad := range []string{
		strings.Replace(good, "https://", "http://", 1),
		strings.Replace(good, "metrics.example", "a:b@metrics.example", 1),
		strings.Replace(good, ":9100", ":9100/elsewhere", 1),
		strings.Replace(good, ":9100", ":9100?foo=bar", 1),
		strings.Replace(good, ":9100", ":9100#y", 1),
		strings.Replace(good, "eno1", "vmbr0", 1),
		strings.Replace(good, "eno1", "${ENV_VAR}", 1),
		strings.Replace(good, "eno1", "true", 1),
		strings.Replace(good, "eno1", "abcdefghijklmnopqrstuvwxyz", 1),
		strings.Replace(good, "}", ", insecure: true}", 1),
		strings.Replace(good, f.ca, "/not-present/lldp-ca", 1),
	} {
		if _, err := Load(f.write(t, body+bad)); err == nil {
			t.Errorf("invalid observer accepted: %s", bad)
		}
	}
	noIdentity := strings.Replace(body, "        bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:11'}\n", "", 1)
	if _, err := Load(f.write(t, noIdentity+good)); err == nil {
		t.Fatal("observer accepted without an explicit bridge identity")
	}
}
