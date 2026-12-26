package config

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"statferry/internal/identity"
)

func migrationPVEFixture(t *testing.T) (*CompactConfig, Config, identity.Record, []byte) {
	t.Helper()
	f := newMultiFixture(t)
	if err := os.Chmod(f.root, 0700); err != nil {
		t.Fatal(err)
	}
	oldBody := fmt.Sprintf(`version: 2
source:
  kind: proxmox
  id: old-node
  proxmox:
    endpoint: %s
    ca_file: %s
    token_id_file: %s
    token_secret_file: %s
    node: node-0
    bridges: [vmbr0]
projection:
  id: old-switch
  profile: USL48
  inform_url: http://192.0.2.10:8080/inform
  state_dir: %s
`, f.endpoint, f.ca, f.id, f.secret, f.states[0])
	old, err := LoadDoctor(f.write(t, oldBody))
	if err != nil {
		t.Fatal(err)
	}
	p := old.Projection
	store, err := identity.OpenProjection(old.UniFi.StateDir, old.UniFi.InformURL, p.Model, "", p.Binding)
	if err != nil {
		t.Fatal(err)
	}
	if err = store.SaveSession(identity.Session{Adopted: true, Key: "0123456789abcdef0123456789abcdef", Mode: identity.GCM, ConfigVersion: "fixture"}); err != nil {
		t.Fatal(err)
	}
	record := store.Current()
	store.Close()
	data, err := os.ReadFile(filepath.Join(old.UniFi.StateDir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	body := fmt.Sprintf(`version: 3
state_root: %s
controller: {inform_url: http://192.0.2.10:8080/inform}
sources:
  pve:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id_file: %s, secret_file: %s}
    nodes: [node-0]
`, filepath.Join(f.root, "new-state"), f.endpoint, f.ca, f.id, f.secret)
	cfg, err := LoadDoctor(f.write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	return cfg.Compact, old, record, data
}

func TestCompactMigrationV2GeneratedAndAtomicCommitFault(t *testing.T) {
	target, old, record, oldBytes := migrationPVEFixture(t)
	plan, err := PlanCompactMigration(target, []Config{old})
	if err != nil {
		t.Fatal(err)
	}
	root := string(target.StateRoot)
	if _, err = os.Stat(root); !os.IsNotExist(err) {
		t.Fatal("plan created target")
	}
	// Simulated error before the single atomic publish must leave no
	// partial destination tree. Only the root's normal lock may remain.
	err = applyCompactMigration(plan, func(_ *os.File, _ string) error { return errors.New("injected publish failure") })
	if !errors.Is(err, ErrMigrationCommit) {
		t.Fatalf("wrong fault outcome %v", err)
	}
	entries, err := os.ReadDir(root)
	if err != nil || len(entries) != 1 || entries[0].Name() != ".compact.lock" {
		t.Fatal("failed transaction left partial identities")
	}
	current, err := os.ReadFile(filepath.Join(old.UniFi.StateDir, "identity.json"))
	if err != nil || !bytes.Equal(current, oldBytes) {
		t.Fatal("old identity changed")
	}
	// Retry same exact plan only when no destination records were published.
	if err = ApplyCompactMigration(plan); err != nil {
		t.Fatal(err)
	}
	instance, err := target.PVEInstance("pve", "node-0")
	if err != nil {
		t.Fatal(err)
	}
	store, err := identity.OpenProjection(instance.UniFi.StateDir, instance.UniFi.InformURL, instance.Projection.Model, "", instance.Projection.Binding)
	if err != nil {
		t.Fatal(err)
	}
	imported := store.Current()
	store.Close()
	if imported.MAC != record.MAC || imported.Session != record.Session || imported.Serial != record.Serial || imported.Binding != instance.Projection.Binding {
		t.Fatal("v2 generated identity not preserved")
	}
}

func TestCompactMigrationNoClobberConcurrentTargetAndCrashResidue(t *testing.T) {
	target, old, _, oldBytes := migrationPVEFixture(t)
	plan, err := PlanCompactMigration(target, []Config{old})
	if err != nil {
		t.Fatal(err)
	}
	root := string(target.StateRoot)
	// An unexpected target appearing immediately before commit is never
	// replaced, even after all records have been staged and fsynced.
	err = applyCompactMigration(plan, func(f *os.File, relative string) error {
		existing := filepath.Join(root, "sources")
		if err := os.Mkdir(existing, 0700); err != nil {
			return err
		}
		if err := os.WriteFile(filepath.Join(existing, "sentinel"), []byte("existing-target"), 0600); err != nil {
			return err
		}
		return publishMigrationTree(f, relative)
	})
	if !errors.Is(err, ErrMigrationCommit) {
		t.Fatalf("unexpected target was accepted: %v", err)
	}
	data, err := os.ReadFile(filepath.Join(root, "sources", "sentinel"))
	if err != nil || string(data) != "existing-target" {
		t.Fatal("target was overwritten")
	}
	if _, err := PlanCompactMigration(target, []Config{old}); err == nil {
		t.Fatal("existing target accepted")
	}
	oldData, err := os.ReadFile(filepath.Join(old.UniFi.StateDir, "identity.json"))
	if err != nil || !bytes.Equal(oldData, oldBytes) {
		t.Fatal("old record modified")
	}
	// Separate empty root with a crash residue: normal startup and plan
	// must refuse; the tool never auto-removes an unknown staging directory.
	other := filepath.Join(filepath.Dir(root), "other")
	if err = os.Mkdir(other, 0700); err != nil {
		t.Fatal(err)
	}
	residue := filepath.Join(other, ".migration-interrupted")
	if err = os.Mkdir(residue, 0700); err != nil {
		t.Fatal(err)
	}
	copy := *target
	copy.StateRoot = compactText(other)
	if _, err = copy.CompactStatePreflight(); err == nil {
		t.Fatal("runtime accepted interrupted staging residue")
	}
	if _, err = PlanCompactMigration(&copy, []Config{old}); err == nil {
		t.Fatal("migration accepted interrupted staging residue")
	}
	if _, err = os.Stat(residue); err != nil {
		t.Fatal("unknown residue removed")
	}
}

func TestCompactMigrationHardlinkAndRecordChangeRefused(t *testing.T) {
	target, old, _, _ := migrationPVEFixture(t)
	for _, name := range []string{"identity.json", ".identity.lock"} {
		alias := filepath.Join(filepath.Dir(old.UniFi.StateDir), "alias")
		if err := os.Link(filepath.Join(old.UniFi.StateDir, name), alias); err != nil {
			t.Fatal(err)
		}
		if _, err := PlanCompactMigration(target, []Config{old}); err == nil {
			t.Fatal("hardlinked private old state accepted")
		}
		if err := os.Remove(alias); err != nil {
			t.Fatal(err)
		}
	}
	plan, err := PlanCompactMigration(target, []Config{old})
	if err != nil {
		t.Fatal(err)
	}
	store, err := identity.OpenProjection(old.UniFi.StateDir, old.UniFi.InformURL, old.Projection.Model, "", old.Projection.Binding)
	if err != nil {
		t.Fatal(err)
	}
	session := store.Current().Session
	session.ConfigVersion = "changed-after-plan"
	if err = store.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	store.Close()
	if err = ApplyCompactMigration(plan); err == nil {
		t.Fatal("changed old record after inspection accepted")
	}
	if _, err = os.Stat(string(target.StateRoot)); !os.IsNotExist(err) {
		t.Fatal("failed revalidation created target")
	}
}

func TestCompactMigrationRejectsClusterAndImplicitExpansion(t *testing.T) {
	target, old, _, _ := migrationPVEFixture(t)
	copy := *old.Proxmox
	copy.Cluster = "old-cluster"
	old.Proxmox = &copy
	projection := *old.Projection
	projection.Binding.Cluster = "old-cluster"
	old.Projection = &projection
	if _, err := PlanCompactMigration(target, []Config{old}); !errors.Is(err, ErrMigrationScope) {
		t.Fatal("unsupported cluster guard dropped")
	}
	old.Proxmox.Cluster = ""
	old.Projection.Binding.Cluster = ""
	source := target.Sources["pve"]
	source.Nodes = nil
	target.Sources["pve"] = source
	if _, err := PlanCompactMigration(target, []Config{old}); !errors.Is(err, ErrMigrationScope) {
		t.Fatal("import allowed automatic node expansion")
	}
}

func TestCompactOptionalRouterIdentityAndMeasurementCompatibility(t *testing.T) {
	f := newMultiFixture(t)
	base := compactFixture(f)
	body := strings.Replace(base, "    mode: switch", "    mode: switch\n    identity_mac: '00:11:22:33:44:55'\n    uplink: ether1\n    port_speed: true\n    poe_inventory: true\n    poe_capability_profile: rb5009upr-48v", 1)
	cfg, err := LoadDoctor(f.write(t, body))
	if err != nil {
		t.Fatal(err)
	}
	r, err := cfg.Compact.RouterOSInstance("mikrotik")
	if err != nil {
		t.Fatal(err)
	}
	if r.Switch == nil || r.Switch.MAC != "00:11:22:33:44:55" || r.Projection.Binding.DeviceMAC != r.Switch.MAC || r.Switch.Uplink != "ether1" || !r.RouterOS.PortSpeed || !r.RouterOS.PoEInventory || r.RouterOS.PoECapabilityProfile != PoEProfileRB5009UPr48V {
		t.Fatal("existing typed semantics not translated")
	}
	cases := []string{
		strings.Replace(body, "identity_mac: '00:11:22:33:44:55'", "identity_mac: 'ff:ff:ff:ff:ff:ff'", 1),
		strings.Replace(body, "identity_mac: '00:11:22:33:44:55'", "identity_mac: '02:00:00:00:00:11'", 1),
		strings.Replace(body, "uplink: ether1", "uplink: bridge1", 1),
		strings.Replace(body, "port_speed: true", "port_speed: 'true'", 1),
		strings.Replace(body, "poe_inventory: true", "poe_inventory: false", 1),
		strings.Replace(body, "poe_capability_profile: rb5009upr-48v", "poe_capability_profile: unsupported", 1),
		strings.Replace(body, "mode: switch", "mode: gateway", 1),
		strings.Replace(base, "kind: proxmox", "kind: proxmox\n    port_speed: true", 1),
	}
	for _, s := range cases {
		if _, err := LoadDoctor(f.write(t, s)); err == nil {
			t.Fatal("invalid compatibility option accepted")
		}
	}
}

func TestCompactMigrationPostCommitDurabilityErrorRetainsCompleteTree(t *testing.T) {
	target, old, _, oldBytes := migrationPVEFixture(t)
	plan, err := PlanCompactMigration(target, []Config{old})
	if err != nil {
		t.Fatal(err)
	}
	syncs := 0
	err = applyCompactMigrationWithSync(plan, publishMigrationTree, func(root *os.File) error {
		syncs++
		if syncs == 2 {
			return errors.New("injected post-rename sync failure")
		}
		return root.Sync()
	})
	if !errors.Is(err, ErrMigrationDurability) {
		t.Fatalf("wrong post-commit failure %v", err)
	}
	instance, err := target.PVEInstance("pve", "node-0")
	if err != nil {
		t.Fatal(err)
	}
	if _, err = os.Stat(filepath.Join(instance.UniFi.StateDir, "identity.json")); err != nil {
		t.Fatal("committed complete identity tree was discarded")
	}
	if _, err = target.CompactStatePreflight(); err == nil {
		t.Fatal("uncertain commit residue did not block normal startup")
	}
	if err = ApplyCompactMigration(plan); err == nil {
		t.Fatal("uncertain committed destination was overwritten")
	}
	actual, err := os.ReadFile(filepath.Join(old.UniFi.StateDir, "identity.json"))
	if err != nil || !bytes.Equal(actual, oldBytes) {
		t.Fatal("old state changed on uncertain commit")
	}
}

func TestCompactMigrationParentChainDurabilityAndCancellation(t *testing.T) {
	target, old, _, oldBytes := migrationPVEFixture(t)
	// Nest the absent root several levels to ensure parent entries are
	// captured before MkdirAll; a failed parent sync cannot publish a tree.
	base := string(target.StateRoot)
	target.StateRoot = compactText(filepath.Join(base, "new-parent", "root"))
	plan, err := PlanCompactMigration(target, []Config{old})
	if err != nil {
		t.Fatal(err)
	}
	paths, err := migrationParentPaths(string(target.StateRoot))
	if err != nil {
		t.Fatal(err)
	}
	var want []string
	for p := filepath.Dir(string(target.StateRoot)); ; p = filepath.Dir(p) {
		want = append(want, p)
		if p == "/" {
			break
		}
	}
	if !slices.Equal(paths, want) {
		t.Fatal("missing parent durability chain")
	}
	err = applyCompactMigrationWithIO(context.Background(), plan, publishMigrationTree, func(f *os.File) error { return f.Sync() }, func(paths []string) error {
		if !slices.Equal(paths, want) {
			t.Fatal("root creation hid parent entries")
		}
		return errors.New("injected parent sync failure")
	})
	if !errors.Is(err, ErrMigrationCommit) {
		t.Fatalf("parent sync failure accepted: %v", err)
	}
	if _, err = os.Stat(filepath.Join(string(target.StateRoot), "sources")); !os.IsNotExist(err) {
		t.Fatal("parent sync failure published identities")
	}
	// Cancellation prior to publication, even after private files are
	// staged and synced, removes only our stage and preserves old state.
	ctx, cancel := context.WithCancel(context.Background())
	err = applyCompactMigrationWithContext(ctx, plan, publishMigrationTree, func(f *os.File) error {
		if err := f.Sync(); err != nil {
			return err
		}
		cancel()
		return nil
	})
	if !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel did not stop commit: %v", err)
	}
	entries, err := os.ReadDir(string(target.StateRoot))
	if err != nil || len(entries) != 1 || entries[0].Name() != ".compact.lock" {
		t.Fatal("cancel left partial state")
	}
	actual, err := os.ReadFile(filepath.Join(old.UniFi.StateDir, "identity.json"))
	if err != nil || !bytes.Equal(actual, oldBytes) {
		t.Fatal("old state changed")
	}
}

func TestCompactMigrationRejectsOldStoreDescendantAliasRisk(t *testing.T) {
	target, old, _, _ := migrationPVEFixture(t)
	child := filepath.Join(old.UniFi.StateDir, "subdirectory")
	if err := os.Mkdir(child, 0700); err != nil {
		t.Fatal(err)
	}
	if _, err := PlanCompactMigration(target, []Config{old}); !errors.Is(err, ErrMigrationPath) {
		t.Fatal("old store containing an aliasable child accepted")
	}
	if _, err := os.Stat(string(target.StateRoot)); !os.IsNotExist(err) {
		t.Fatal("unsafe old hierarchy caused destination write")
	}
	if _, err := os.Stat(child); err != nil {
		t.Fatal("old child removed")
	}
}
