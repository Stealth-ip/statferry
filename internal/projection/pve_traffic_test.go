package projection

import (
	"math"
	"os"
	"path/filepath"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/proxmox"
)

func trafficInv(at time.Time, nodeUp, vmUp, pid, rx, tx uint64) proxmox.Inventory {
	g := guest(proxmox.QEMU, 100, 0, "02:00:00:00:00:01", proxmox.Running)
	g.NICs[0].TAP = &proxmox.TAPSample{RXBytes: rx, TXBytes: tx, RequestStartedAt: at.Add(-100 * time.Millisecond), ObservedAt: at, PID: pid, UptimeSeconds: vmUp, HasUptime: true}
	return proxmox.Inventory{SourceID: "lab-source", Node: "node-a", ObservedAt: at, Guests: []proxmox.Guest{g}, NodeUptimeSeconds: &nodeUp, NodeStatusStartedAt: at.Add(-200 * time.Millisecond), NodeStatusObservedAt: at.Add(-110 * time.Millisecond)}
}

func newTrafficLayout(t *testing.T) (*PVE, string, *identity.Store) {
	t.Helper()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0700); err != nil {
		t.Fatal(err)
	}
	s := pveStore(t, dir, "node-a")
	t.Cleanup(func() { s.Close() })
	p, err := NewPVE(s.Current(), 10*time.Second, "")
	if err != nil {
		t.Fatal(err)
	}
	return p, dir, s
}

func observeTraffic(t *testing.T, p *PVE, inv proxmox.Inventory) *PVEPortTraffic {
	t.Helper()
	if _, err := p.Observe(inv, inv.ObservedAt); err != nil {
		t.Fatal(err)
	}
	for _, slot := range p.Snapshot(inv.ObservedAt).Slots {
		if slot.Key.VMID == 100 && slot.Key.Index == 0 {
			return slot.Traffic
		}
	}
	return nil
}

func TestPVETAPRatesDirectionZeroAndEpoch(t *testing.T) {
	p, _, _ := newTrafficLayout(t)
	now := time.Now()
	a := trafficInv(now, 3000, 100, 42, 20, 30)
	first := observeTraffic(t, p, a)
	if first == nil || first.HasRates || first.RXBytes != 20 || first.TXBytes != 30 {
		t.Fatal("initial sample must expose cumulative only")
	}
	b := trafficInv(now.Add(2*time.Second), 3002, 102, 42, 100, 230)
	second := observeTraffic(t, p, b)
	if second == nil || !second.HasRates || second.RXBitsPerSecond != 320 || second.TXBitsPerSecond != 800 {
		t.Fatalf("wrong rates: %+v", second)
	}
	// Both producer and consumer must be unable to change a baseline.
	b.Guests[0].NICs[0].TAP.TXBytes = 999999
	second.TXBytes = 999
	c := trafficInv(now.Add(4*time.Second), 3004, 104, 42, 100, 230)
	zero := observeTraffic(t, p, c)
	if zero == nil || !zero.HasRates || zero.RXBitsPerSecond != 0 || zero.TXBitsPerSecond != 0 {
		t.Fatal("zero measured rate lost")
	}
	if len(p.Snapshot(now.Add(15*time.Second)).Slots) != 0 {
		t.Fatal("stale counters remained")
	}
	d := trafficInv(now.Add(16*time.Second), 3016, 116, 42, 200, 300)
	if n := observeTraffic(t, p, d); n == nil || n.HasRates {
		t.Fatal("rate spans expired evidence")
	}
}

func TestPVETAPDiscontinuitiesWithdrawBaseline(t *testing.T) {
	for _, tc := range []struct {
		name   string
		mutate func(*proxmox.Inventory)
		omit   bool
	}{
		{"counter reset", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.RXBytes = 0 }, false},
		{"pid changed", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.PID = 43 }, false},
		{"pid missing", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.PID = 0 }, false},
		{"process reset", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.UptimeSeconds = 1 }, false},
		{"process uptime missing", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.HasUptime = false }, false},
		{"process uptime inconsistent", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.UptimeSeconds = 190 }, false},
		{"node reset", func(i *proxmox.Inventory) { *i.NodeUptimeSeconds = 1 }, false},
		{"node uptime missing", func(i *proxmox.Inventory) { i.NodeUptimeSeconds = nil }, false},
		{"node status time missing", func(i *proxmox.Inventory) { i.NodeStatusObservedAt = time.Time{} }, false},
		{"node uptime inconsistent", func(i *proxmox.Inventory) { *i.NodeUptimeSeconds = 3200 }, false},
		{"bridge changed", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].Bridge = "other" }, false},
		{"config changed", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].ConfigFingerprint[0] = 1 }, false},
		{"mac changed", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].MAC = "02:00:00:00:00:02" }, false},
		{"missing tap", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP = nil }, true},
		{"administratively down", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].AdministrativelyDown = true }, true},
		{"stopped vm", func(i *proxmox.Inventory) { i.Guests[0].State = proxmox.Stopped }, true},
		{"uncertain vm", func(i *proxmox.Inventory) { i.Guests[0].State = proxmox.Unknown }, true},
		{"migrated away", func(i *proxmox.Inventory) { i.Guests = nil }, true},
		{"duplicate mac", func(i *proxmox.Inventory) {
			i.Guests = append(i.Guests, guest(proxmox.QEMU, 101, 0, "02:00:00:00:00:01", proxmox.Running))
		}, true},
		{"stale tap", func(i *proxmox.Inventory) {
			i.Guests[0].NICs[0].TAP.ObservedAt = i.ObservedAt.Add(-20 * time.Second)
			i.Guests[0].NICs[0].TAP.RequestStartedAt = i.ObservedAt.Add(-21 * time.Second)
		}, true},
		{"future tap", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.ObservedAt = i.ObservedAt.Add(time.Second) }, true},
		{"missing timestamp", func(i *proxmox.Inventory) { i.Guests[0].NICs[0].TAP.RequestStartedAt = time.Time{} }, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			p, _, _ := newTrafficLayout(t)
			now := time.Now()
			observeTraffic(t, p, trafficInv(now, 3000, 100, 42, 20, 30))
			b := trafficInv(now.Add(2*time.Second), 3002, 102, 42, 100, 120)
			tc.mutate(&b)
			got := observeTraffic(t, p, b)
			if tc.omit {
				if got != nil {
					t.Fatal("invalid sample emitted")
				}
			} else if got == nil || got.HasRates {
				t.Fatal("cumulative sample lost or discontinuity emitted rate")
			}
			c := trafficInv(now.Add(4*time.Second), 3004, 104, 42, 200, 240)
			next := observeTraffic(t, p, c)
			if next == nil {
				t.Fatal("subsequent fresh cumulative lost")
			}
			if tc.omit && next.HasRates {
				t.Fatal("bridged missing observation")
			}
		})
	}
}

func TestPVETAPOutageScopeMismatchAndRestart(t *testing.T) {
	p, dir, store := newTrafficLayout(t)
	now := time.Now()
	observeTraffic(t, p, trafficInv(now, 3000, 100, 42, 1, 1))
	p.Withdraw()
	if x := p.Snapshot(now); len(x.Slots) != 0 || x.Fresh {
		t.Fatal("outage not withdrawn")
	}
	b := trafficInv(now.Add(2*time.Second), 3002, 102, 42, 2, 2)
	if x := observeTraffic(t, p, b); x == nil || x.HasRates {
		t.Fatal("outage bridged")
	}
	b.Node = "other"
	if _, err := p.Observe(b, b.ObservedAt); err == nil {
		t.Fatal("out-of-scope node accepted")
	}
	if x := p.Snapshot(b.ObservedAt); len(x.Slots) != 0 {
		t.Fatal("invalid inventory retained counters")
	}
	c := trafficInv(now.Add(4*time.Second), 3004, 104, 42, 4, 4)
	if x := observeTraffic(t, p, c); x == nil || x.HasRates {
		t.Fatal("scope mismatch bridged")
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	s := pveStore(t, dir, "node-a")
	defer s.Close()
	p, err := NewPVE(s.Current(), time.Minute, "")
	if err != nil {
		t.Fatal(err)
	}
	if x := p.Snapshot(c.ObservedAt); len(x.Slots) != 0 {
		t.Fatal("traffic persisted")
	}
	d := trafficInv(now.Add(6*time.Second), 3006, 106, 42, math.MaxUint64, 1)
	if x := observeTraffic(t, p, d); x == nil || x.HasRates || x.RXBytes != math.MaxUint64 {
		t.Fatal("restart invented rates or truncated bytes")
	}
}

func TestPVETAPRatesDoNotMixNICs(t *testing.T) {
	p, _, _ := newTrafficLayout(t)
	now := time.Now()
	a := trafficInv(now, 3000, 100, 42, 10, 20)
	b := trafficInv(now.Add(2*time.Second), 3002, 102, 42, 50, 100)
	c := trafficInv(now.Add(4*time.Second), 3004, 104, 42, 60, 110)
	for i, inv := range []*proxmox.Inventory{&a, &b, &c} {
		g := &inv.Guests[0]
		nic := guest(proxmox.QEMU, 100, 2, "02:00:00:00:00:03", proxmox.Running).NICs[0]
		if i != 1 {
			tap := *g.NICs[0].TAP
			tap.RXBytes = uint64(i+1) * 100
			tap.TXBytes = uint64(i+1) * 200
			nic.TAP = &tap
		}
		g.NICs = append(g.NICs, nic)
		observeTraffic(t, p, *inv)
	}
	snap := p.Snapshot(c.ObservedAt)
	if len(snap.Slots) != 2 || snap.Slots[0].Traffic == nil || snap.Slots[1].Traffic == nil {
		t.Fatal("missing per-NIC rows")
	}
	if x := snap.Slots[0].Traffic; !x.HasRates || x.RXBitsPerSecond != 40 || x.TXBitsPerSecond != 40 {
		t.Fatal("wrong continuously observed NIC rates")
	}
	if x := snap.Slots[1].Traffic; x.HasRates || x.RXBytes != 300 || x.TXBytes != 600 {
		t.Fatal("mixed NIC baseline or bridged gap")
	}
}

func TestPVETAPResetOnLogicalSlotRemap(t *testing.T) {
	p, _, _ := newTrafficLayout(t)
	now := time.Now()
	inv := func(seconds int, rx, tx uint64, insert bool) proxmox.Inventory {
		x := trafficInv(now.Add(time.Duration(seconds)*time.Second), 3000+uint64(seconds), 100+uint64(seconds), 42, rx, tx)
		x.Guests[0].VMID = 200
		x.Guests[0].NICs[0].Key.VMID = 200
		if insert {
			x.Guests = append(x.Guests, guest(proxmox.LXC, 100, 0, "02:00:00:00:00:99", proxmox.Running))
		}
		return x
	}
	get := func(x proxmox.Inventory, slot int) *PVEPortTraffic {
		if _, err := p.Observe(x, x.ObservedAt); err != nil {
			t.Fatal(err)
		}
		s := p.Snapshot(x.ObservedAt).Slots[slot-1]
		if s.Key.VMID != 200 || s.Slot != slot || s.Traffic == nil {
			t.Fatal("wrong current slot/cumulative")
		}
		return s.Traffic
	}
	if v := get(inv(0, 10, 20, false), 1); v.HasRates {
		t.Fatal("startup rate")
	}
	if v := get(inv(2, 20, 30, false), 1); !v.HasRates || v.RXBitsPerSecond != 40 {
		t.Fatal("continuous rate lost")
	}
	if v := get(inv(4, 30, 40, true), 2); v.HasRates || v.RXBytes != 30 || v.TXBytes != 40 {
		t.Fatal("rate crossed new slot")
	}
	if v := get(inv(6, 40, 50, true), 2); !v.HasRates || v.RXBitsPerSecond != 40 {
		t.Fatal("fresh remapped baseline lost")
	}
	if v := get(inv(8, 50, 60, false), 1); v.HasRates || v.RXBytes != 50 {
		t.Fatal("compaction reused previous slot baseline")
	}
}
