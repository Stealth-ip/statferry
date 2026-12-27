package projection

import (
	"statferry/internal/identity"
	"statferry/internal/proxmox"
	"testing"
	"time"
)

func TestNodeAggregateContinuity(t *testing.T) {
	p := &PVE{binding: identity.Binding{Bridge: "vmbr0"}}
	at := time.Unix(1700000000, 0)
	s := proxmox.NodeAggregate{At: at, RXBytes: 100, TXBytes: 200, UptimeSeconds: 1000}
	check := func(x *proxmox.NodeAggregate, now time.Time, expect bool) {
		t.Helper()
		p.nodeAggregate = nil
		p.observeAggregate(x, now)
		if (p.nodeAggregate != nil) != expect {
			t.Fatalf("publish=%t want %t", p.nodeAggregate != nil, expect)
		}
	}
	check(&s, at, true)
	check(&s, at.Add(time.Second), true)
	changed := s
	changed.TXBytes++
	check(&changed, at.Add(time.Second), false)
	check(&s, at.Add(time.Second), false)
	next := s
	next.At = at.Add(10 * time.Second)
	next.UptimeSeconds += 10
	next.RXBytes += 100
	next.TXBytes += 100
	check(&next, next.At, true)
	check(&s, next.At, false)
	reset := next
	reset.At = next.At.Add(10 * time.Second)
	reset.UptimeSeconds += 10
	reset.RXBytes = 1
	check(&reset, reset.At, false)
	check(&reset, reset.At, false)
	reset.At = reset.At.Add(10 * time.Second)
	reset.UptimeSeconds += 10
	reset.RXBytes++
	check(&reset, reset.At, true)
	check(nil, reset.At, false)
	check(&reset, reset.At, false)
	p.uplinkConflict = true
	reset.At = reset.At.Add(10 * time.Second)
	reset.UptimeSeconds += 10
	check(&reset, reset.At, false)
}

func TestInvalidInventoryCannotRepublishAggregateTimestamp(t *testing.T) {
	at := time.Unix(1700000000, 0)
	p := &PVE{binding: identity.Binding{SourceID: "source", Node: "node", Bridge: "vmbr0"}, maxAge: time.Minute}
	s := &proxmox.NodeAggregate{At: at, RXBytes: 100, TXBytes: 200, UptimeSeconds: 1000}
	inv := proxmox.Inventory{SourceID: "source", Node: "node", ObservedAt: at, NodeAggregate: s}
	if _, err := p.Observe(inv, at); err != nil || p.Snapshot(at).NodeAggregate == nil {
		t.Fatal("initial sample missing")
	}
	bad := inv
	bad.SourceID = "wrong"
	bad.ObservedAt = at.Add(time.Second)
	if _, err := p.Observe(bad, bad.ObservedAt); err == nil {
		t.Fatal("invalid inventory accepted")
	}
	inv.ObservedAt = at.Add(2 * time.Second)
	if _, err := p.Observe(inv, inv.ObservedAt); err != nil || p.Snapshot(inv.ObservedAt).NodeAggregate != nil {
		t.Fatal("same-timestamp aggregate revived after invalid inventory")
	}
}
