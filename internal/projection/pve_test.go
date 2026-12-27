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
func TestProjectionCurrentLabelsWithdrawalMigrationAndOverflow(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := pveStore(t, dir, "node-a")
	p, err := NewPVE(s.Current(), 10*time.Second, "")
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
	if snap := p.Snapshot(now); len(snap.Slots) != 1 || snap.Slots[0].Key.VMID != 101 || snap.Slots[0].Slot != 1 || snap.Slots[0].LogicalClient != nil {
		t.Fatal("missing guest not removed/compacted or stopped client emitted")
	}
	p.Withdraw()
	if snap := p.Snapshot(now); snap.Fresh || len(snap.Slots) != 0 {
		t.Fatal("outage retained observations")
	}
	if _, err = p.Observe(inventory(a, b), now); err != nil {
		t.Fatal(err)
	}
	if snap := p.Snapshot(now.Add(11 * time.Second)); snap.Fresh || len(snap.Slots) != 0 {
		t.Fatal("expired evidence retained")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	s = pveStore(t, dir, "node-a")
	defer s.Close()
	p, err = NewPVE(s.Current(), 10*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	if snap := p.Snapshot(now); snap.Fresh || len(snap.Slots) != 0 {
		t.Fatal("restart persisted in-memory position or telemetry")
	}
	var many []proxmox.Guest
	for i := 0; i < 60; i++ {
		many = append(many, guest(proxmox.QEMU, 200+i, 0, fmt.Sprintf("02:00:00:00:01:%02x", i), proxmox.Running))
	}
	report, err := p.Observe(inventory(many...), now)
	if err != nil || report.Overflow != 13 {
		t.Fatalf("overflow=%+v %v", report, err)
	}
	if snap := p.Snapshot(now); len(snap.Slots) != 47 || snap.Slots[0].Key.VMID != 200 || snap.Slots[46].Key.VMID != 246 {
		t.Fatal("overflow retained historical assignments or wrong order")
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
	p, err := NewPVE(s.Current(), time.Minute, parent)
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
	if snap = p.Snapshot(now); snap.Fresh || len(snap.Slots) != 0 {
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
	p, err := NewPVE(store.Current(), time.Second, "")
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
	p, err := NewPVE(s.Current(), time.Minute, "")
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
	if after.Fresh || len(after.Slots) != 0 {
		t.Fatal("collision left live observations or changed layout")
	}
}

func TestPVELogicalClientInventoryEligibilityAndOrdering(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store := pveStore(t, dir, "node-a")
	defer store.Close()
	p, err := NewPVE(store.Current(), time.Minute, "02:00:00:00:00:ff")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := guest(proxmox.QEMU, 110, 10, "02:00:00:00:00:10", proxmox.Running)
	a.NICs = append(a.NICs, guest(proxmox.QEMU, 110, 2, "02:00:00:00:00:02", proxmox.Running).NICs[0])
	a.NICs[0].VLAN = 20
	a.NICs[1].VLAN = 40
	a.NICs[1].Trunks = []proxmox.VLANRange{{First: 50, Last: 60}}
	b := guest(proxmox.LXC, 100, 0, "02:00:00:00:00:01", proxmox.Running)
	stopped := guest(proxmox.LXC, 111, 0, "02:00:00:00:00:11", proxmox.Stopped)
	disabled := guest(proxmox.QEMU, 112, 0, "02:00:00:00:00:12", proxmox.Running)
	disabled.NICs[0].AdministrativelyDown = true
	uncertain := guest(proxmox.LXC, 113, 0, "02:00:00:00:00:13", proxmox.Unknown)
	missingMAC := guest(proxmox.QEMU, 114, 0, "", proxmox.Running)
	inv := proxmox.Inventory{SourceID: "lab-source", Node: "node-a", ObservedAt: now, Guests: []proxmox.Guest{missingMAC, disabled, a, uncertain, b, stopped}}
	if _, err = p.Observe(inv, now); err != nil {
		t.Fatal(err)
	}
	slots := p.Snapshot(now).Slots
	if len(slots) != 7 || slots[0].Key.VMID != 100 || slots[1].Key.Index != 2 || slots[2].Key.Index != 10 {
		t.Fatal("numeric order not deterministic")
	}
	for i, expected := range []PVELogicalClient{{MAC: "02:00:00:00:00:01", VLAN: 1, nonTrunk: true}, {MAC: "02:00:00:00:00:02", VLAN: 1}, {MAC: "02:00:00:00:00:10", VLAN: 20, nonTrunk: true}} {
		if slots[i].LogicalClient == nil || *slots[i].LogicalClient != expected {
			t.Fatal("incorrect logical client/configured access tag")
		}
	}
	for i := 3; i < len(slots); i++ {
		if slots[i].LogicalClient != nil {
			t.Fatal("ineligible NIC emitted a logical client")
		}
	}
	slots[0].LogicalClient.MAC = "changed"
	if p.Snapshot(now).Slots[0].LogicalClient.MAC != "02:00:00:00:00:01" {
		t.Fatal("consumer changed inventory")
	}
	b.NICs[0].MAC = "02:00:00:00:00:99"
	inv.Guests = []proxmox.Guest{b, a}
	if _, err = p.Observe(inv, now); err != nil {
		t.Fatal(err)
	}
	if next := p.Snapshot(now); len(next.Slots) != 3 || next.Slots[0].LogicalClient.MAC != "02:00:00:00:00:99" {
		t.Fatal("current MAC did not replace earlier assignment")
	}
}

func TestPVEDuplicateAcrossOverflowStoppedAndIdentity(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	store := pveStore(t, dir, "node-a")
	defer store.Close()
	const parent = "02:00:00:00:00:ff"
	p, err := NewPVE(store.Current(), time.Minute, parent)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	var guests []proxmox.Guest
	for i := 0; i < 49; i++ {
		guests = append(guests, guest(proxmox.QEMU, 100+i, 0, fmt.Sprintf("02:00:00:01:00:%02x", i), proxmox.Running))
	}
	guests[48].NICs[0].MAC = guests[0].NICs[0].MAC
	guests[48].State = proxmox.Stopped
	guests[1].NICs[0].MAC = store.Current().MAC
	guests[2].NICs[0].MAC = parent
	inv := proxmox.Inventory{SourceID: "lab-source", Node: "node-a", ObservedAt: now, Guests: guests}
	report, err := p.Observe(inv, now)
	if err != nil || report.Overflow != 2 || report.Conflicts != 4 {
		t.Fatal("whole-scope conflict accounting or capacity")
	}
	snap := p.Snapshot(now)
	if len(snap.Slots) != 47 || !snap.UplinkConflict {
		t.Fatal("bad layout or parent/self collision")
	}
	for i := 0; i < 3; i++ {
		if !snap.Slots[i].Conflict || snap.Slots[i].LogicalClient != nil {
			t.Fatal("duplicate/non-unique identity emitted")
		}
	}
	if snap.Slots[46].LogicalClient == nil {
		t.Fatal("47th eligible NIC omitted")
	}
	// Removing the overflow collision releases only that logical conflict;
	// removed NICs never reserve a position.
	inv.Guests = guests[:47]
	if _, err = p.Observe(inv, now); err != nil {
		t.Fatal(err)
	}
	if p.Snapshot(now).Slots[0].LogicalClient == nil {
		t.Fatal("resolved prior conflict not withdrawn")
	}
}

func TestPVEEarlierSnapshotDoesNotEraseNewerInventory(t *testing.T) {
	p, _, _ := newTrafficLayout(t)
	now := time.Now()
	x := trafficInv(now, 3000, 100, 42, 10, 20)
	observeTraffic(t, p, x)
	if early := p.Snapshot(now.Add(-time.Second)); early.Fresh || len(early.Slots) != 0 {
		t.Fatal("early snapshot falsely returned newer evidence")
	}
	if current := p.Snapshot(now); !current.Fresh || len(current.Slots) != 1 || current.Slots[0].LogicalClient == nil || current.Slots[0].Traffic == nil {
		t.Fatal("early snapshot erased current data")
	}
	next := trafficInv(now.Add(2*time.Second), 3002, 102, 42, 20, 40)
	if got := observeTraffic(t, p, next); got == nil || !got.HasRates || got.RXBitsPerSecond != 40 {
		t.Fatal("early snapshot erased rate baseline")
	}
}
