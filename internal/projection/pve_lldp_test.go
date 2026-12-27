package projection

import (
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/proxmox"
)

func TestCoordinatedLLDPWithdrawalReplayAndIndependentExpiry(t *testing.T) {
	s := multiScopes("")[0]
	s.ObserveLLDP = true
	s.MaxAge = time.Minute
	s.Binding.Bridge = "vmbr0"
	s.Binding.BridgeMAC = s.KnownMAC
	c, err := NewPVEMulti([]PVEMultiScope{s})
	if err != nil {
		t.Fatal(err)
	}
	if err := c.Register(0, identity.Record{Model: profile.Switch48G2, MAC: s.KnownMAC, Binding: s.Binding}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1_797_000_000, 0)
	multiObserve(t, c, 0, multiInv([]PVEMultiScope{s}, 0, now))
	sample := proxmox.LLDPObservation{SnapshotAt: now, ChassisMAC: "00:00:5e:00:53:22", PortID: "opaque", PortDescription: "Port 3"}
	observe := func(at time.Time, o proxmox.LLDPObservation, present bool) {
		t.Helper()
		c.UpdateLLDP(0, o, at)
		got, finish, _ := c.Prepare(0, at)
		defer finish(true)
		if !got.Fresh || !got.LLDPObservedOnly || (got.LLDP != nil) != present {
			t.Fatalf("incorrect observation at %v: %+v", at, got)
		}
	}
	observe(now, sample, true)
	observe(now.Add(18*time.Second), sample, true)
	observe(now.Add(20*time.Second), sample, false)
	current := sample
	current.SnapshotAt = now.Add(20 * time.Second)
	observe(current.SnapshotAt, current, true)
	observe(current.SnapshotAt, proxmox.LLDPObservation{}, false)
	observe(current.SnapshotAt, current, false)
	observe(current.SnapshotAt.Add(time.Second), sample, false)
	current.SnapshotAt = current.SnapshotAt.Add(time.Second)
	observe(current.SnapshotAt, current, true)
	changed := current
	changed.PortDescription = "Port 4"
	observe(current.SnapshotAt, changed, false)
	current.SnapshotAt = current.SnapshotAt.Add(time.Second)
	observe(current.SnapshotAt, current, true)
	c.Withdraw(0)
	got, finish, _ := c.Prepare(0, current.SnapshotAt)
	defer finish(true)
	if got.LLDP != nil {
		t.Fatal("withdrawn PVE observation remained present")
	}
}
