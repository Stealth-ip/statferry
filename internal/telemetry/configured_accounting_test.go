package telemetry

import (
	"testing"
	"time"
)

func TestConfiguredFlowOnlyAdvancingAdjacentAndTypeContinuity(t *testing.T) {
	now := time.Unix(100, 0)
	totals := NewConntrackTotals(30 * time.Second)
	a := fixtureConntrack(now)
	a.Bindings[0].Evidence = ConntrackConfigured
	a.Flows[0].Binding = a.Bindings[0]
	if len(totals.Observe(a, 1)) != 0 {
		t.Fatal("first configured sample produced usage")
	}
	step := func(s ConntrackSample, up, down uint64) ConntrackSample {
		n := cloneConntrackSample(s)
		n.At = n.At.Add(time.Second)
		n.Uptime += time.Second
		n.Flows[0].Upload += up
		n.Flows[0].Download += down
		if up > 0 {
			n.Flows[0].UploadPkts++
		}
		if down > 0 {
			n.Flows[0].DownloadPkts++
		}
		return n
	}
	b := step(a, 0, 0)
	if len(totals.Observe(b, 1)) != 0 {
		t.Fatal("unadvancing configured binding appeared as accounting")
	}
	c := step(b, 40, 500)
	rows := totals.Observe(c, 1)
	if len(rows) != 1 || rows[0].Upload != 40 || rows[0].Download != 500 {
		t.Fatal("actual adjacent configured delta incorrect")
	}
	d := step(c, 0, 0)
	if len(totals.Observe(d, 1)) != 0 {
		t.Fatal("configured zero emitted")
	}
	e := step(d, 10, 25)
	rows = totals.Observe(e, 1)
	if len(rows) != 1 || rows[0].Upload != 50 || rows[0].Download != 525 {
		t.Fatal("observed total lost across idle interval")
	}
	f := step(e, 900, 5000)
	f.Bindings[0].Evidence = ConntrackReachable
	f.Flows[0].Binding = f.Bindings[0]
	if len(totals.Observe(f, 1)) != 0 {
		t.Fatal("counted across configured to reachable")
	}
	g := step(f, 5, 0)
	rows = totals.Observe(g, 1)
	if len(rows) != 1 || rows[0].Upload != 5 || rows[0].Download != 0 {
		t.Fatal("old configured totals carried to dynamic")
	}
	h := step(g, 50, 400)
	h.Bindings[0].Evidence = ConntrackConfigured
	h.Flows[0].Binding = h.Bindings[0]
	if len(totals.Observe(h, 1)) != 0 {
		t.Fatal("counted across reachable to configured")
	}
	i := step(h, 3, 7)
	rows = totals.Observe(i, 1)
	if len(rows) != 1 || rows[0].Upload != 3 || rows[0].Download != 7 {
		t.Fatal("old totals reused after binding-type transition")
	}
}
func TestConfiguredProofSnapshotClonedAndCleared(t *testing.T) {
	now := time.Unix(100, 0)
	tracker, _ := NewTracker(time.Second)
	b := fixtureConntrack(now).Bindings[0]
	b.Evidence = ConntrackConfigured
	s := Sample{ObservedAt: now, ConfiguredAccountingBindings: []ConntrackBinding{b}}
	tracker.Observe(s)
	s.ConfiguredAccountingBindings[0] = ConntrackBinding{}
	fresh := tracker.Snapshot(now)
	if len(fresh.ConfiguredAccountingBindings) != 1 || fresh.ConfiguredAccountingBindings[0] != b {
		t.Fatal("source proof not independently copied")
	}
	fresh.ConfiguredAccountingBindings[0] = ConntrackBinding{}
	if tracker.Snapshot(now).ConfiguredAccountingBindings[0] != b {
		t.Fatal("returned proof aliased")
	}
	if len(tracker.Snapshot(now.Add(2*time.Second)).ConfiguredAccountingBindings) != 0 {
		t.Fatal("stale proof retained")
	}
	tracker.Observe(Sample{ObservedAt: now.Add(time.Second)})
	if len(tracker.Snapshot(now.Add(time.Second)).ConfiguredAccountingBindings) != 0 {
		t.Fatal("proof survived next sample with no evidence")
	}
}
