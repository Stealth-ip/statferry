package projection

import (
	"fmt"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/proxmox"
)

const multiMAC = "02:00:00:00:01:01"

func multiScopes(secondOrigin string) []PVEMultiScope {
	firstOrigin := "https://pve.example.invalid:443"
	if secondOrigin == "" {
		secondOrigin = firstOrigin
	}
	return []PVEMultiScope{
		{Binding: identity.Binding{SourceKind: "proxmox", SourceID: "scope-a", ProjectionID: "proj-a", Node: "node-a", SourceEndpoint: firstOrigin + "/api2/json"}, Origin: firstOrigin, KnownMAC: "02:00:00:00:00:aa", ParentMAC: "02:00:00:00:00:ff", MaxAge: 10 * time.Second},
		{Binding: identity.Binding{SourceKind: "proxmox", SourceID: "scope-b", ProjectionID: "proj-b", Node: "node-b", SourceEndpoint: secondOrigin + "/api2/json"}, Origin: secondOrigin, KnownMAC: "02:00:00:00:00:bb", ParentMAC: "02:00:00:00:00:ff", MaxAge: 10 * time.Second},
	}
}
func newMultiFixture(t *testing.T, secondOrigin string) (*PVEMulti, []PVEMultiScope) {
	t.Helper()
	scopes := multiScopes(secondOrigin)
	c, err := NewPVEMulti(scopes)
	if err != nil {
		t.Fatal(err)
	}
	for i, s := range scopes {
		if err := c.Register(i, identity.Record{Model: profile.Switch48G2, MAC: s.KnownMAC, Binding: s.Binding}); err != nil {
			t.Fatal(err)
		}
	}
	return c, scopes
}
func multiInv(scopes []PVEMultiScope, i int, now time.Time, guests ...proxmox.Guest) proxmox.Inventory {
	for j := range guests {
		for k := range guests[j].NICs {
			guests[j].NICs[k].Key.SourceID = scopes[i].Binding.SourceID
		}
	}
	return proxmox.Inventory{SourceID: scopes[i].Binding.SourceID, Node: scopes[i].Binding.Node, ObservedAt: now, Guests: guests}
}
func multiObserve(t *testing.T, c *PVEMulti, i int, inv proxmox.Inventory) {
	t.Helper()
	if _, err := c.Observe(i, inv, inv.ObservedAt); err != nil {
		t.Fatal(err)
	}
}
func hasLogical(s PVESnapshot) bool {
	for _, slot := range s.Slots {
		if slot.LogicalClient != nil || slot.Traffic != nil {
			return true
		}
	}
	return false
}
func TestMultiPVEHandoffRequiresExactAcceptedWithdrawal(t *testing.T) {
	c, scopes := newMultiFixture(t, "")
	now := time.Now()
	a := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
	multiObserve(t, c, 0, multiInv(scopes, 0, now, a))
	multiObserve(t, c, 1, multiInv(scopes, 1, now))
	// Reserve before the first frame has been accepted. An uncertain response
	// might have published it; the peer must wait despite an empty poll.
	s, finish, _ := c.Prepare(0, now)
	if !hasLogical(s) {
		t.Fatal("initial owner suppressed")
	}
	later := now.Add(time.Second)
	multiObserve(t, c, 0, multiInv(scopes, 0, later))
	multiObserve(t, c, 1, multiInv(scopes, 1, later, a))
	if b, ack, r := c.Prepare(1, later); hasLogical(b) || r.WaitingForWithdrawal != 1 {
		t.Fatal("in-flight ownership not reserved")
	} else {
		ack(true)
	}
	// A second caller cannot acknowledge an empty frame while first is in
	// flight and release claims out of wire order.
	empty, staleACK, _ := c.Prepare(0, later)
	if hasLogical(empty) {
		t.Fatal("concurrent prepare exposed claims")
	}
	staleACK(true)
	finish(false) // transport loss/timeout: potential ownership remains
	_, badACK, _ := c.Prepare(0, later)
	badACK(false) // withdrawal 404/unknown response
	if b, ack, _ := c.Prepare(1, later); hasLogical(b) {
		t.Fatal("failed withdrawal released owner")
	} else {
		ack(true)
	}
	// Accepted empty frame releases ONLY the earlier exact claim.
	empty, goodACK, _ := c.Prepare(0, later)
	if hasLogical(empty) {
		t.Fatal("withdrawal frame was not empty")
	}
	goodACK(true)
	if b, ack, _ := c.Prepare(1, later); !hasLogical(b) {
		t.Fatal("accepted omission did not release migrated guest")
	} else {
		ack(true)
	}
	// A stale double-ACK cannot erase a later revision.
	staleACK(true)
	goodACK(true)
}
func TestMultiPVEGlobalScopeConflictsAndIndependentSiblings(t *testing.T) {
	now := time.Now()
	for _, differentOrigin := range []bool{false, true} {
		origin := ""
		if differentOrigin {
			origin = "https://unrelated.example.invalid:443"
		}
		c, scopes := newMultiFixture(t, origin)
		a := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
		b := guest(proxmox.LXC, 100, 0, "02:00:00:00:01:02", proxmox.Running)
		healthy := guest(proxmox.LXC, 200, 0, "02:00:00:00:01:03", proxmox.Running)
		multiObserve(t, c, 0, multiInv(scopes, 0, now, a))
		multiObserve(t, c, 1, multiInv(scopes, 1, now, b, healthy))
		for i := 0; i < 2; i++ {
			s, ack, r := c.Prepare(i, now)
			ack(true)
			if differentOrigin {
				if !hasLogical(s) || r.ConflictingSlots != 0 {
					t.Fatal("independent origin VMID falsely collided")
				}
			} else {
				if s.Slots[0].LogicalClient != nil || !s.Slots[0].Conflict || r.ConflictingSlots != 1 {
					t.Fatal("same-origin duplicate VMID was advertised")
				}
				if i == 1 && s.Slots[1].LogicalClient == nil {
					t.Fatal("healthy sibling client suppressed")
				}
			}
		}
		// Regardless of origin, duplicate configured MAC across nodes is withheld.
		b.NICs[0].MAC = multiMAC
		multiObserve(t, c, 1, multiInv(scopes, 1, now.Add(time.Second), b, healthy))
		for i := 0; i < 2; i++ {
			s, ack, _ := c.Prepare(i, now.Add(time.Second))
			ack(true)
			if s.Slots[0].LogicalClient != nil || !s.Slots[0].Conflict {
				t.Fatal("global MAC conflict not suppressed")
			}
		}
	}
}
func TestMultiPVEOverflowStoppedAndReservedMACConflicts(t *testing.T) {
	c, scopes := newMultiFixture(t, "")
	now := time.Now()
	a := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
	otherIdentity := guest(proxmox.QEMU, 101, 0, scopes[1].KnownMAC, proxmox.Running)
	otherParent := guest(proxmox.QEMU, 102, 0, scopes[1].ParentMAC, proxmox.Running)
	many := []proxmox.Guest{}
	for i := 0; i < 48; i++ {
		many = append(many, guest(proxmox.QEMU, 200+i, 0, fmt.Sprintf("02:00:00:02:00:%02x", i), proxmox.Stopped))
	}
	many[47].NICs[0].MAC = multiMAC // conflicting stopped overflow
	multiObserve(t, c, 0, multiInv(scopes, 0, now, a, otherIdentity, otherParent))
	multiObserve(t, c, 1, multiInv(scopes, 1, now, many...))
	s, ack, r := c.Prepare(0, now)
	ack(true)
	if len(s.Slots) != 3 || hasLogical(s) || r.ConflictingSlots != 3 || !s.UplinkConflict {
		t.Fatal("whole-inventory/identity/parent conflict missed")
	}
}
func TestMultiPVEStaleAndFailedNodeKeepsOtherClientsAndResetsRates(t *testing.T) {
	c, scopes := newMultiFixture(t, "")
	now := time.Now()
	invA := func(at time.Time, sec uint64) proxmox.Inventory {
		x := trafficInv(at, 3000+sec, 100+sec, 42, 10+sec, 20+sec)
		x.SourceID = scopes[0].Binding.SourceID
		x.Node = scopes[0].Binding.Node
		x.Guests[0].NICs[0].Key.SourceID = x.SourceID
		x.Guests[0].NICs[0].MAC = multiMAC
		return x
	}
	multiObserve(t, c, 0, invA(now, 0))
	multiObserve(t, c, 1, multiInv(scopes, 1, now, guest(proxmox.LXC, 200, 0, "02:00:00:00:01:03", proxmox.Running)))
	multiObserve(t, c, 0, invA(now.Add(2*time.Second), 2))
	s, ack, _ := c.Prepare(0, now)
	ack(true) // earlier timestamp should not erase newer data
	if !s.Fresh || s.Slots[0].Traffic == nil || !s.Slots[0].Traffic.HasRates {
		t.Fatal("early multi snapshot erased rate")
	}
	// Ambiguity arises between informs and must clear the baseline as well.
	multiObserve(t, c, 1, multiInv(scopes, 1, now.Add(3*time.Second), guest(proxmox.LXC, 200, 0, multiMAC, proxmox.Running)))
	multiObserve(t, c, 1, multiInv(scopes, 1, now.Add(4*time.Second), guest(proxmox.LXC, 200, 0, "02:00:00:00:01:03", proxmox.Running)))
	multiObserve(t, c, 0, invA(now.Add(4*time.Second), 4))
	s, ack, _ = c.Prepare(0, now.Add(4*time.Second))
	ack(true)
	if s.Slots[0].Traffic == nil || s.Slots[0].Traffic.HasRates {
		t.Fatal("rate bridged global ambiguity")
	}
	c.Withdraw(0)
	s, ack, _ = c.Prepare(0, now.Add(5*time.Second))
	ack(true)
	if s.Fresh || len(s.Slots) != 0 {
		t.Fatal("failed node retained current slots")
	}
	s, ack, _ = c.Prepare(1, now.Add(5*time.Second))
	ack(true)
	if !hasLogical(s) {
		t.Fatal("healthy peer stopped on separate outage")
	}
	// One node expires while a later healthy peer refreshes.
	future := now.Add(16 * time.Second)
	multiObserve(t, c, 0, invA(future, 16))
	s, ack, _ = c.Prepare(1, future)
	ack(true)
	if s.Fresh || len(s.Slots) != 0 {
		t.Fatal("expired node retained observation")
	}
	s, ack, _ = c.Prepare(0, future)
	ack(true)
	if !hasLogical(s) {
		t.Fatal("fresh healthy sibling withheld")
	}
}
func TestMultiPVEPendingLimitFailsClosedWithoutForgetting(t *testing.T) {
	c, scopes := newMultiFixture(t, "")
	now := time.Now()
	multiObserve(t, c, 0, multiInv(scopes, 0, now, guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)))
	multiObserve(t, c, 1, multiInv(scopes, 1, now, guest(proxmox.QEMU, 101, 0, "02:00:00:00:01:02", proxmox.Running)))
	c.nodes[0].claims = map[claimKey]bool{}
	for i := 0; i < maxPendingPVEClaims; i++ {
		c.nodes[0].claims[claimKey{origin: scopes[0].Origin, vmid: 1000 + i}] = true
	}
	s, ack, r := c.Prepare(0, now)
	if hasLogical(s) || !r.PendingLimit {
		t.Fatal("claim cap did not suppress additional frames")
	}
	ack(false)
	if len(c.nodes[0].claims) != maxPendingPVEClaims {
		t.Fatal("lost uncertain ownership")
	}
	s, ack, _ = c.Prepare(1, now)
	ack(true)
	if !hasLogical(s) {
		t.Fatal("unrelated node blocked by claim cap")
	}
	_, ack, _ = c.Prepare(0, now)
	ack(true)
	if len(c.nodes[0].claims) != 0 {
		t.Fatal("accepted empty frame did not clear capped set")
	}
	s, ack, _ = c.Prepare(0, now)
	ack(true)
	if !hasLogical(s) {
		t.Fatal("node failed to recover after empty ACK")
	}
}

func TestMultiPVEDiscoveryPreservesOnlyMeasuredUptime(t *testing.T) {
	c, scopes := newMultiFixture(t, "")
	now := time.Now()
	inv := multiInv(scopes, 0, now, guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running))
	uptime := uint64(42)
	inv.NodeUptimeSeconds = &uptime
	multiObserve(t, c, 0, inv)
	snap := c.Discovery(0, now)
	if !snap.Fresh || snap.NodeUptimeSeconds == nil || *snap.NodeUptimeSeconds != 42 || len(snap.Slots) != 0 || len(c.nodes[0].claims) != 0 || c.nodes[0].inFlight {
		t.Fatal("discovery omitted uptime or reserved/exposed claims")
	}
	if expired := c.Discovery(0, now.Add(time.Hour)); expired.Fresh || expired.NodeUptimeSeconds != nil {
		t.Fatal("discovery emitted expired uptime")
	}
}

func TestCompactRouterPrimaryReservationRequiresNoCurrentOrPendingPVEClient(t *testing.T) {
	c := NewDynamicPVEMulti()
	scopes := multiScopes("")
	index, err := c.AddScope(scopes[0])
	if err != nil {
		t.Fatal(err)
	}
	if err = c.Register(index, identity.Record{Model: profile.Switch48G2, MAC: scopes[0].KnownMAC, Binding: scopes[0].Binding}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	a := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
	multiObserve(t, c, index, multiInv(scopes, 0, now, a))
	if err = c.ReserveDeviceMAC(multiMAC); err == nil {
		t.Fatal("current logical NIC accepted as router primary")
	}
	if err = c.ReserveDeviceMAC(scopes[0].ParentMAC); err == nil {
		t.Fatal("configured parent accepted as router primary")
	}
	if err = c.ReserveDeviceMAC(scopes[0].KnownMAC); err == nil {
		t.Fatal("existing device MAC accepted as router primary")
	}
	snapshot, finish, _ := c.Prepare(index, now)
	if !hasLogical(snapshot) {
		t.Fatal("claim not reserved")
	}
	c.Withdraw(index)
	finish(false)
	if err = c.ReserveDeviceMAC(multiMAC); err == nil {
		t.Fatal("uncertain old client ownership forgotten")
	}
	_, ack, _ := c.Prepare(index, time.Now())
	ack(true)
	if err = c.ReserveDeviceMAC(multiMAC); err != nil {
		t.Fatal(err)
	}
	multiObserve(t, c, index, multiInv(scopes, 0, time.Now(), a))
	snapshot, finish, _ = c.Prepare(index, time.Now())
	finish(true)
	if hasLogical(snapshot) {
		t.Fatal("new guest row conflicts with reserved router identity")
	}
}
