package config

import (
	"os"
	"path/filepath"
	"strings"
	"testing"

	"statferry/internal/identity"
)

func TestCompactDerivedScopeAndState(t *testing.T) {
	f := newMultiFixture(t)
	if err := os.Chmod(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	root := filepath.Join(f.root, "compact-state")
	yaml := strings.Replace(compactFixture(f), "controller:\n", "state_root: "+root+"\ncontroller:\n", 1)
	cfg, err := Load(f.write(t, yaml))
	if err != nil {
		t.Fatal(err)
	}
	c := cfg.Compact
	a, err := c.PVEInstance("proxmox", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	b, err := c.PVEInstance("proxmox", "node-b")
	if err != nil {
		t.Fatal(err)
	}
	again, err := c.PVEInstance("proxmox", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if a.Projection.Binding != again.Projection.Binding || a.UniFi.StateDir != again.UniFi.StateDir || a.Projection.Binding.SourceID == b.Projection.Binding.SourceID || a.UniFi.StateDir == b.UniFi.StateDir {
		t.Fatal("unstable or aliased derived identity")
	}
	if a.Projection.Binding.BridgeMAC != "02:00:00:00:00:11" || b.Projection.Binding.BridgeMAC != "" || len(b.Proxmox.Bridges) != 1 || b.Proxmox.Bridges[0] != "vmbr0" || len(a.Proxmox.GuestIDs) != 2 {
		t.Fatal("incorrect translation")
	}
	m, err := c.CompactStatePreflight()
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.PreflightInstances([]Config{a, b}); err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("read only preflight created root")
	}
	lock, err := c.LockCompactRoot()
	if err != nil {
		t.Fatal(err)
	}
	defer lock.Close()
	if second, err := c.LockCompactRoot(); err == nil {
		second.Close()
		t.Fatal("root lock not exclusive")
	}
	if err = c.PrepareStateDirectory(a.UniFi.StateDir); err != nil {
		t.Fatal(err)
	}
	store, err := identity.OpenProjection(a.UniFi.StateDir, a.UniFi.InformURL, a.Projection.Model, a.Projection.Binding.BridgeMAC, a.Projection.Binding)
	if err != nil {
		t.Fatal(err)
	}
	store.Close()
	m, err = c.CompactStatePreflight()
	if err != nil {
		t.Fatal(err)
	}
	metadata, err := m.PreflightInstances([]Config{a, b})
	if err != nil {
		t.Fatal(err)
	}
	if metadata[a.Projection.Binding.SourceID].KnownMAC != "02:00:00:00:00:11" {
		t.Fatal("saved identity was not reserved")
	}
	// A case-changed node name is a different derived path, but must never
	// silently readopt a device while the former exact binding exists.
	alias, err := c.PVEInstance("proxmox", "NODE-A")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.InspectInstance(alias); err == nil {
		t.Fatal("case alias accepted")
	}
	// Renaming the compact source while retaining its same API/node must not
	// create a second generated device identity, even with the old path dormant.
	c.Sources["renamed"] = c.Sources["proxmox"]
	renamed, err := c.PVEInstance("renamed", "node-a")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = m.InspectInstance(renamed); err == nil {
		t.Fatal("same-origin source rename accepted")
	}
	delete(c.Sources, "renamed")
	// A changed bridge MAC or endpoint cannot silently convert saved identity.
	changed := a
	copy := *a.Projection
	changed.Projection = &copy
	changed.Projection.Binding.BridgeMAC = "02:00:00:00:00:12"
	if _, err = m.InspectInstance(changed); err == nil {
		t.Fatal("changed identity binding accepted")
	}
	// A dormant saved MAC is reserved even if that node is not a candidate.
	duplicate := b
	other := *b.Projection
	duplicate.Projection = &other
	duplicate.Projection.Binding.Bridge = "vmbr0"
	duplicate.Projection.Binding.BridgeMAC = a.Projection.Binding.BridgeMAC
	if _, err = m.InspectInstance(duplicate); err == nil {
		t.Fatal("dormant MAC collision accepted")
	}
}
func TestCompactStateRejectsLegacySymlinkAndUnsafeRoot(t *testing.T) {
	f := newMultiFixture(t)
	if err := os.Chmod(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []string{"legacy", "symlink", "world-writable"} {
		t.Run(kind, func(t *testing.T) {
			root := filepath.Join(f.root, kind)
			switch kind {
			case "legacy":
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.WriteFile(filepath.Join(root, "identity.json"), []byte("{}"), 0600); err != nil {
					t.Fatal(err)
				}
			case "symlink":
				if err := os.Symlink(f.root, root); err != nil {
					t.Fatal(err)
				}
			case "world-writable":
				if err := os.Mkdir(root, 0700); err != nil {
					t.Fatal(err)
				}
				if err := os.Chmod(root, 0777); err != nil {
					t.Fatal(err)
				}
			}
			c := CompactConfig{StateRoot: compactText(root)}
			if _, err := c.CompactStatePreflight(); err == nil {
				t.Fatal("unsafe root accepted")
			}
		})
	}
}
