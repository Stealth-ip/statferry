package config

import (
	"os"
	"path/filepath"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"strings"
	"testing"
)

func TestCompactRouterOSPrimaryIdentityAndScope(t *testing.T) {
	f := newMultiFixture(t)
	if err := os.Chmod(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(f.root, "mixed-state")
	body := strings.Replace(compactFixture(f), "controller:\n", "state_root: "+root+"\ncontroller:\n", 1)
	cfg, err := Load(f.write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.Compact
	if !c.SupportsCompactRuntime() || len(c.PVESourceIDs()) != 1 || len(c.RouterOSSourceIDs()) != 1 {
		t.Fatal("mixed source registry incorrect")
	}
	r, err := c.RouterOSInstance("mikrotik")
	if err != nil {
		t.Fatal(err)
	}
	if r.Mode != ModeSwitchOnly || r.Projection.Model != profile.Flex25G8PoE || r.Projection.Binding.SourceEndpoint != "routeros+tls://192.0.2.1:8729" ||
		r.Switch != nil || r.Companion != nil || r.SNMP != nil || r.IPFIX != nil || r.WANMonitor != nil || r.RouterOS.PortSpeed || r.RouterOS.PoEInventory {
		t.Fatal("legacy optional reads or mapping silently enabled")
	}
	user, secret, err := r.RouterOS.Credentials()
	if err != nil || user != "statferry" || secret == "" {
		t.Fatal("compact mounted auth not resolved")
	}
	if err = c.PrepareStateDirectory(r.UniFi.StateDir); err != nil {
		t.Fatal(err)
	}
	store, err := identity.OpenProjection(r.UniFi.StateDir, r.UniFi.InformURL, r.Projection.Model, "", r.Projection.Binding)
	if err != nil {
		t.Fatal(err)
	}
	mac := store.Current().MAC
	store.Close()
	m, err := c.CompactStatePreflight()
	if err != nil {
		t.Fatal(err)
	}
	all, err := c.ConfiguredInstances()
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := m.PreflightInstances(all)
	if err != nil {
		t.Fatal(err)
	}
	if metadata[r.Projection.Binding.SourceID].KnownMAC != mac {
		t.Fatal("saved RouterOS identity not reserved")
	}
	pve, err := c.PVEInstance("proxmox", "node-b")
	if err != nil {
		t.Fatal(err)
	}
	pveCopy := *pve.Projection
	pve.Projection = &pveCopy
	pve.Projection.Binding.Bridge = "vmbr0"
	pve.Projection.Binding.BridgeMAC = mac
	if _, err = m.InspectInstance(pve); err == nil {
		t.Fatal("cross-kind device MAC collision accepted")
	}
	pve.Projection.Binding.Bridge = ""
	pve.Projection.Binding.BridgeMAC = ""
	pve.Projection.Uplink = &PVEUplink{ParentMAC: mac, ParentPort: 2}
	if _, err = m.PreflightInstances([]Config{r, pve}); err == nil {
		t.Fatal("configured parent collides with router primary")
	}
	// Same physical endpoint under a renamed compact key cannot silently
	// adopt another primary. Same key/mode change also keeps same directory.
	c.Sources["renamed"] = c.Sources["mikrotik"]
	renamed, err := c.RouterOSInstance("renamed")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.InspectInstance(renamed); err == nil {
		t.Fatal("renamed RouterOS source accepted")
	}
	delete(c.Sources, "renamed")
	changed := c.Sources["mikrotik"]
	mode := compactText("gateway")
	changed.Mode = &mode
	c.Sources["mikrotik"] = changed
	gateway, err := c.RouterOSInstance("mikrotik")
	if err != nil {
		t.Fatal(err)
	}
	if gateway.UniFi.StateDir != r.UniFi.StateDir || gateway.Companion != nil || gateway.Projection.Model != profile.GatewayFiber || !gateway.ReportWANLease || r.ReportWANLease {
		t.Fatal("gateway mode translation")
	}
	if _, err = m.InspectInstance(gateway); err == nil {
		t.Fatal("mode change silently accepted")
	}
	// Endpoint change does not alter the path and must retain binding rejection.
	switchMode := compactText("switch")
	changed.Mode = &switchMode
	changed.Endpoint = "192.0.2.2:8729"
	c.Sources["mikrotik"] = changed
	endpoint, err := c.RouterOSInstance("mikrotik")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.InspectInstance(endpoint); err == nil {
		t.Fatal("endpoint change silently accepted")
	}
}
