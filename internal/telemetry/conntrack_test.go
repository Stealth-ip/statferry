package telemetry

import (
	"net/netip"
	"testing"
	"time"
)

func fixtureConntrack(at time.Time) ConntrackSample {
	scope := ConntrackScope{LAN: LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")}, WANInterface: "wan", WANPrefix: netip.MustParsePrefix("198.51.100.2/24"), NativeVLAN: 1}
	b := ConntrackBinding{MAC: "02:00:00:00:00:01", IP: netip.MustParseAddr("192.0.2.10"), Interface: "ether2", VLAN: 1}
	return ConntrackSample{At: at, Uptime: time.Hour, Scope: scope, Available: true, Bindings: []ConntrackBinding{b}, Flows: []ConntrackFlow{{Key: ConntrackFlowKey{1}, Binding: b, Upload: 100, Download: 200, UploadPkts: 1, DownloadPkts: 2}}}
}

func TestConntrackTrackerOnlyAdjacentObservedDelta(t *testing.T) {
	now := time.Unix(100, 0)
	tkr := NewConntrackTracker(10 * time.Second)
	a := fixtureConntrack(now)
	if got := tkr.Observe(a); len(got) != 0 {
		t.Fatal("first observation counted")
	}
	b := cloneConntrackSample(a)
	b.At = now.Add(time.Second)
	b.Uptime += time.Second
	b.Flows[0].Upload += 50
	b.Flows[0].Download += 100
	b.Flows[0].UploadPkts++
	b.Flows[0].DownloadPkts++
	b.Flows = append(b.Flows, ConntrackFlow{Key: ConntrackFlowKey{2}, Binding: b.Bindings[0], Upload: 1000000, Download: 2000000})
	got := tkr.Observe(b)
	if len(got) != 1 || got[0].Upload != 50 || got[0].Download != 100 || got[0].ComparableFlows != 1 || got[0].Elapsed != time.Second {
		t.Fatalf("wrong delta: %+v", got)
	}
	c := cloneConntrackSample(b)
	c.At = b.At.Add(time.Second)
	c.Uptime += time.Second
	c.Flows = c.Flows[1:]
	c.Flows[0].Upload += 20
	c.Flows[0].UploadPkts++
	got = tkr.Observe(c)
	if len(got) != 1 || got[0].Upload != 20 || got[0].Download != 0 || got[0].ComparableFlows != 1 {
		t.Fatalf("disappearing flow counted: %+v", got)
	}
	d := cloneConntrackSample(c)
	d.At = c.At.Add(time.Second)
	d.Uptime += time.Second
	d.Flows = nil
	if got = tkr.Observe(d); len(got) != 0 {
		t.Fatal("unknown represented as zero")
	}
	// A former flow after an observed absent sample may only establish a new baseline.
	e := cloneConntrackSample(c)
	e.At = d.At.Add(time.Second)
	e.Uptime = d.Uptime + time.Second
	if got = tkr.Observe(e); len(got) != 0 {
		t.Fatal("resurrected flow charged prior bytes")
	}
}

func TestConntrackTrackerFailsClosed(t *testing.T) {
	now := time.Unix(100, 0)
	for _, tc := range []struct {
		name   string
		mutate func(*ConntrackSample)
	}{
		{"missing", func(s *ConntrackSample) { s.Available = false }},
		{"duplicate flow", func(s *ConntrackSample) { s.Flows = append(s.Flows, s.Flows[0]) }},
		{"duplicate binding", func(s *ConntrackSample) { s.Bindings = append(s.Bindings, s.Bindings[0]) }},
		{"unbound flow", func(s *ConntrackSample) { s.Flows[0].Binding = ConntrackBinding{} }},
		{"binding change", func(s *ConntrackSample) { s.Bindings[0].Interface = "ether3"; s.Flows[0].Binding = s.Bindings[0] }},
		{"WAN change", func(s *ConntrackSample) { s.Scope.WANPrefix = netip.MustParsePrefix("198.51.100.3/24") }},
		{"reboot", func(s *ConntrackSample) { s.Uptime = time.Second }},
		{"impossible uptime jump", func(s *ConntrackSample) { s.Uptime += time.Hour }},
		{"stagnant uptime", func(s *ConntrackSample) { s.At = now.Add(5 * time.Second); s.Uptime = time.Hour }},
		{"counter reset", func(s *ConntrackSample) { s.Flows[0].Upload = 1 }},
		{"packet reset", func(s *ConntrackSample) { s.Flows[0].UploadPkts = 0 }},
		{"counter without packets", func(s *ConntrackSample) { s.Flows[0].UploadPkts = 1 }},
		{"stale gap", func(s *ConntrackSample) { s.At = now.Add(time.Minute) }},
		{"nonmonotonic", func(s *ConntrackSample) { s.At = now }},
	} {
		t.Run(tc.name, func(t *testing.T) {
			tracker := NewConntrackTracker(10 * time.Second)
			a := fixtureConntrack(now)
			tracker.Observe(a)
			b := cloneConntrackSample(a)
			b.At = now.Add(time.Second)
			b.Uptime += time.Second
			b.Flows[0].Upload += 100
			b.Flows[0].UploadPkts++
			tc.mutate(&b)
			if got := tracker.Observe(b); len(got) != 0 {
				t.Fatalf("invalid delta: %+v", got)
			}
		})
	}
}

func TestConntrackTrackerMeasuredZeroAndNoAliasing(t *testing.T) {
	now := time.Unix(100, 0)
	tkr := NewConntrackTracker(10 * time.Second)
	a := fixtureConntrack(now)
	tkr.Observe(a)
	a.Flows[0].Upload = 99999
	b := fixtureConntrack(now.Add(time.Second))
	got := tkr.Observe(b)
	if len(got) != 1 || got[0].Upload != 0 || got[0].Download != 0 || got[0].ComparableFlows != 1 {
		t.Fatalf("zero or aliasing incorrect: %+v", got)
	}
}
