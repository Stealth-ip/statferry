package telemetry

import (
	"testing"
	"time"
)

func TestConntrackTotalsCumulativeObservedOnly(t *testing.T) {
	now := time.Unix(100, 0)
	totals := NewConntrackTotals(30 * time.Second)
	a := fixtureConntrack(now)
	if rows := totals.Observe(a, 1); len(rows) != 0 {
		t.Fatal("initial bytes counted")
	}
	next := func(s ConntrackSample, up, down uint64) ConntrackSample {
		n := cloneConntrackSample(s)
		n.At = n.At.Add(10 * time.Second)
		n.Uptime += 10 * time.Second
		n.Flows[0].Upload += up
		n.Flows[0].Download += down
		if up != 0 {
			n.Flows[0].UploadPkts++
		}
		if down != 0 {
			n.Flows[0].DownloadPkts++
		}
		return n
	}
	b := next(a, 100, 700)
	rows := totals.Observe(b, 1)
	if len(rows) != 1 || rows[0].Upload != 100 || rows[0].Download != 700 {
		t.Fatal("wrong cumulative bytes")
	}
	c := next(b, 0, 0)
	rows = totals.Observe(c, 1)
	if len(rows) != 1 || rows[0].Upload != 100 || rows[0].Download != 700 {
		t.Fatal("measured zero lost")
	}
	totals.Gap()
	d := next(c, 1000, 7000)
	if rows = totals.Observe(d, 1); len(rows) != 0 {
		t.Fatal("charged gap")
	}
	e := next(d, 50, 350)
	rows = totals.Observe(e, 1)
	if len(rows) != 1 || rows[0].Upload != 150 || rows[0].Download != 1050 {
		t.Fatal("lost observed totals across gap or charged missing bytes")
	}
	f := next(e, 100, 700)
	if rows = totals.Observe(f, 2); len(rows) != 0 {
		t.Fatal("epoch change charged previous data")
	}
	g := next(f, 25, 175)
	rows = totals.Observe(g, 2)
	if len(rows) != 1 || rows[0].Upload != 25 || rows[0].Download != 175 {
		t.Fatal("epoch did not reset")
	}
	g.Flows = nil
	g.At = g.At.Add(10 * time.Second)
	g.Uptime += 10 * time.Second
	if rows = totals.Observe(g, 2); len(rows) != 0 {
		t.Fatal("unknown activity emitted")
	}
}

func TestConntrackTotalsBindingScopeAndUptimeReset(t *testing.T) {
	now := time.Unix(100, 0)
	for _, mutate := range []func(*ConntrackSample){
		func(s *ConntrackSample) { s.Scope.LAN.Bridge = "other-bridge" },
		func(s *ConntrackSample) { s.Bindings[0].Interface = "ether3"; s.Flows[0].Binding = s.Bindings[0] },
		func(s *ConntrackSample) { s.Uptime = time.Second },
	} {
		tkr := NewConntrackTotals(time.Minute)
		a := fixtureConntrack(now)
		tkr.Observe(a, 1)
		b := cloneConntrackSample(a)
		b.At = b.At.Add(time.Second)
		b.Uptime += time.Second
		b.Flows[0].Upload += 100
		b.Flows[0].UploadPkts++
		if len(tkr.Observe(b, 1)) != 1 {
			t.Fatal("baseline missing")
		}
		c := cloneConntrackSample(b)
		c.At = c.At.Add(time.Second)
		c.Uptime += time.Second
		mutate(&c)
		if len(tkr.Observe(c, 1)) != 0 {
			t.Fatal("changed evidence produced bytes")
		}
		d := cloneConntrackSample(c)
		d.At = d.At.Add(time.Second)
		d.Uptime += time.Second
		d.Flows[0].Upload += 50
		d.Flows[0].UploadPkts++
		rows := tkr.Observe(d, 1)
		if len(rows) != 1 || rows[0].Upload != 50 {
			t.Fatal("old binding carried totals")
		}
	}
}
