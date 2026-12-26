package projection

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/proxmox"
)

func pveStore(t *testing.T, dir, node string) *identity.Store {
	t.Helper()
	s, err := identity.OpenProjection(dir, "http://192.0.2.1/inform", profile.Switch48G2, "", identity.Binding{SourceKind: "proxmox", SourceID: "lab-source", ProjectionID: node, Node: node, SourceEndpoint: "https://example.invalid:8006/api2/json"})
	if err != nil {
		t.Fatal(err)
	}
	return s
}
func guest(kind proxmox.GuestKind, id, index int, mac string, state proxmox.RunState) proxmox.Guest {
	return proxmox.Guest{Kind: kind, VMID: id, State: state, NICs: []proxmox.NIC{{Key: proxmox.NICKey{SourceID: "lab-source", Kind: kind, VMID: id, Index: index}, Bridge: "vmbr0", MAC: mac}}}
}
func TestProjectionStableLabelsWithdrawalMigrationAndOverflow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := pveStore(t, dir, "node-a")
	p, err := NewPVE(s, 10*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := guest(proxmox.QEMU, 100, 0, "02:00:00:00:00:01", proxmox.Running)
	a.NICs = append(a.NICs, guest(proxmox.QEMU, 100, 2, "02:00:00:00:00:02", proxmox.Running).NICs[0])
	b := guest(proxmox.LXC, 101, 0, "02:00:00:00:00:03", proxmox.Stopped)
	inventory := func(guests ...proxmox.Guest) proxmox.Inventory {
		return proxmox.Inventory{SourceID: "lab-source", Node: "node-a", ObservedAt: now, Guests: guests}
	}
	if _, err = p.Observe(inventory(b, a), now); err != nil {
		t.Fatal(err)
	}
	first := p.Snapshot(now)
	if len(first.Slots) != 3 || first.Slots[0].Label() != "VM 100 net0 (running)" || first.Slots[1].Label() != "VM 100 net2 (running)" || first.Slots[2].Label() != "CT 101 net0 (stopped)" {
		t.Fatalf("unexpected layout %+v", first)
	}
	a.NICs[0].MAC = "02:00:00:00:00:04"
	a.State = proxmox.Unknown
	if _, err = p.Observe(inventory(a, b), now); err != nil {
		t.Fatal(err)
	}
	second := p.Snapshot(now)
	if second.Slots[0].Key != first.Slots[0].Key || second.Slots[0].Label() != "VM 100 net0 (uncertain)" {
		t.Fatal("MAC change or ordering moved slot")
	}
	if _, err = p.Observe(inventory(b), now); err != nil {
		t.Fatal(err)
	}
	if snap := p.Snapshot(now); snap.Slots[0].Present || snap.Slots[1].Present || !snap.Slots[2].Present {
		t.Fatal("migrated/missing guest was not withdrawn")
	}
	p.Withdraw()
	if snap := p.Snapshot(now); snap.Fresh || snap.Slots[2].Present {
		t.Fatal("outage retained observations")
	}
	if _, err = p.Observe(inventory(a, b), now); err != nil {
		t.Fatal(err)
	}
	if snap := p.Snapshot(now.Add(11 * time.Second)); snap.Fresh || snap.Slots[0].Present {
		t.Fatal("expired evidence retained")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = pveStore(t, dir, "node-a")
	defer s.Close()
	p, err = NewPVE(s, 10*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	if snap := p.Snapshot(now); snap.Fresh || len(snap.Slots) != 3 || snap.Slots[0].Label() != "VM 100 net0 (reserved)" {
		t.Fatal("restart persisted telemetry instead of keys")
	}
	var many []proxmox.Guest
	for i := 0; i < 60; i++ {
		many = append(many, guest(proxmox.QEMU, 200+i, 0, fmt.Sprintf("02:00:00:00:01:%02x", i), proxmox.Running))
	}
	report, err := p.Observe(inventory(many...), now)
	if err != nil || report.Overflow != 16 {
		t.Fatalf("overflow=%+v %v", report, err)
	}
	if snap := p.Snapshot(now); len(snap.Slots) != 47 || snap.Slots[0].Key != first.Slots[0].Key || snap.Slots[3].Key.VMID != 200 {
		t.Fatal("overflow renumbered reservations")
	}
}

func TestProjectionConflictAndNodeMismatch(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := pveStore(t, dir, "node-a")
	defer s.Close()
	const parent = "02:00:00:00:00:01"
	p, err := NewPVE(s, time.Minute, parent)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := guest(proxmox.QEMU, 100, 0, parent, proxmox.Running)
	b := guest(proxmox.LXC, 101, 0, parent, proxmox.Running)
	inv := proxmox.Inventory{SourceID: "lab-source", Node: "node-a", ObservedAt: now, Guests: []proxmox.Guest{a, b}}
	report, err := p.Observe(inv, now)
	if err != nil || report.Conflicts != 2 {
		t.Fatalf("conflicts %v %v", report, err)
	}
	snap := p.Snapshot(now)
	if !snap.UplinkConflict || !snap.Slots[0].Conflict || !snap.Slots[1].Conflict {
		t.Fatal("duplicate parent MAC conflict not suppressed")
	}
	inv.Node = "node-b"
	if _, err = p.Observe(inv, now); !errors.Is(err, ErrInventory) {
		t.Fatal("other node accepted")
	}
	if snap = p.Snapshot(now); snap.Fresh || snap.Slots[0].Present {
		t.Fatal("wrong node left stale observation")
	}
}

func TestPVENodeUptimeFreshness(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store := pveStore(t, dir, "node-a")
	defer store.Close()
	p, err := NewPVE(store, time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var zero uint64
	inv := proxmox.Inventory{SourceID: "lab-source", Node: "node-a", ObservedAt: now, NodeUptimeSeconds: &zero}
	if _, err := p.Observe(inv, now); err != nil {
		t.Fatal(err)
	}
	snapshot := p.Snapshot(now)
	if snapshot.NodeUptimeSeconds == nil || *snapshot.NodeUptimeSeconds != 0 {
		t.Fatal("measured zero was lost")
	}
	zero = 5
	*snapshot.NodeUptimeSeconds = 6
	if next := p.Snapshot(now); next.NodeUptimeSeconds == nil || *next.NodeUptimeSeconds != 0 {
		t.Fatal("observation unexpectedly mutable")
	}
	if p.Snapshot(now.Add(2*time.Second)).NodeUptimeSeconds != nil {
		t.Fatal("expired uptime survived")
	}
	if _, err := p.Observe(inv, now); err != nil {
		t.Fatal(err)
	}
	inv.NodeUptimeSeconds = nil
	if _, err := p.Observe(inv, now); err != nil {
		t.Fatal(err)
	}
	if p.Snapshot(now).NodeUptimeSeconds != nil {
		t.Fatal("missing uptime reused an older value")
	}
}

func TestDeclaredBridgeIdentityWithdrawsOnGuestCollision(t *testing.T) {
	const mac = "00:00:5e:00:53:77"
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s, err := identity.OpenProjection(dir, "http://192.0.2.1/inform", profile.Switch48G2, mac, identity.Binding{SourceKind: "proxmox", SourceID: "lab-source", ProjectionID: "node-a", Node: "node-a", SourceEndpoint: "https://example.invalid:8006/api2/json", Bridge: "vmbr0", BridgeMAC: mac})
	if err != nil {
		t.Fatal(err)
	}
	defer s.Close()
	p, err := NewPVE(s, time.Minute, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	inv := proxmox.Inventory{SourceID: "lab-source", Node: "node-a", ObservedAt: now, Guests: []proxmox.Guest{guest(proxmox.QEMU, 100, 0, "02:00:00:00:00:01", proxmox.Running)}}
	if _, err = p.Observe(inv, now); err != nil {
		t.Fatal(err)
	}
	before := p.Snapshot(now)
	if !before.Fresh || len(before.Slots) != 1 {
		t.Fatal("expected fresh slot")
	}
	inv.Guests[0].NICs[0].MAC = mac
	if _, err = p.Observe(inv, now); !errors.Is(err, ErrBridgeIdentityConflict) {
		t.Fatalf("identity conflict = %v", err)
	}
	after := p.Snapshot(now)
	if after.Fresh || after.Slots[0].Present || after.Slots[0].Key != before.Slots[0].Key {
		t.Fatal("collision left live observations or changed layout")
	}
}
