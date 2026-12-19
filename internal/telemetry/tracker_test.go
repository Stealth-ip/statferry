package telemetry

import (
	"math"
	"testing"
	"time"
)

var testStart = time.Unix(1_700_000_000, 0)

func newTestTracker(t *testing.T) *Tracker {
	t.Helper()
	tracker, err := NewTracker(10 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return tracker
}

func counter(name string, rx, tx uint64) Interface {
	return Interface{Name: name, RXBytes: rx, TXBytes: tx}
}

func TestTrackerFreshnessAndZero(t *testing.T) {
	tracker := newTestTracker(t)
	if got := tracker.Snapshot(testStart); got.Freshness != Missing {
		t.Fatalf("initial freshness = %v, want Missing", got.Freshness)
	}
	resources := Resources{MemoryTotalBytes: 1024}
	tracker.Observe(Sample{ObservedAt: testStart, Resources: &resources, Interfaces: []Interface{counter("wan", 0, 0)}})
	resources.CPUPercent = 50
	if got := tracker.Snapshot(testStart.Add(-time.Second)); got.Freshness != Missing {
		t.Fatalf("future observation freshness = %v, want Missing", got.Freshness)
	}
	fresh := tracker.Snapshot(testStart.Add(10 * time.Second))
	if fresh.Freshness != Fresh || fresh.Resources == nil || fresh.Resources.CPUPercent != 0 || fresh.Resources.MemoryTotalBytes != 1024 {
		t.Fatalf("invalid fresh snapshot: %+v", fresh)
	}
	fresh.Resources.CPUPercent = 75
	if got := tracker.Snapshot(testStart).Resources.CPUPercent; got != 0 {
		t.Fatalf("snapshot mutation changed tracked resources: %v", got)
	}
	if wan, ok := fresh.Interface("wan"); !ok || wan.RXBytes != 0 || wan.TXBytes != 0 || wan.HasRates {
		t.Fatalf("zero counters lost or first sample yielded rates: %+v, present = %v", wan, ok)
	}
	if _, ok := fresh.Interface("lan"); ok {
		t.Fatal("missing interface appeared in snapshot")
	}
	stale := tracker.Snapshot(testStart.Add(10*time.Second + time.Nanosecond))
	if stale.Freshness != Stale || !stale.ObservedAt.Equal(testStart) || stale.Resources != nil {
		t.Fatalf("stale snapshot exposes measurements or lacks origin: %+v", stale)
	}
	if _, ok := stale.Interface("wan"); ok {
		t.Fatal("stale snapshot exposes interface counters")
	}
}

func TestTrackerRatesUseUnsignedDeltasPerSource(t *testing.T) {
	tracker := newTestTracker(t)
	tracker.Observe(Sample{ObservedAt: testStart, Interfaces: []Interface{
		counter("wan", math.MaxUint64-6, math.MaxUint64-8), counter("lan", 4, 8),
	}})
	end := testStart.Add(2 * time.Second)
	tracker.Observe(Sample{ObservedAt: end, Interfaces: []Interface{
		counter("sfp", 12, 2), counter("lan", 4, 8), counter("wan", math.MaxUint64, math.MaxUint64-4),
	}})
	snapshot := tracker.Snapshot(end)
	for _, want := range []struct {
		name     string
		rx, tx   float64
		hasRates bool
	}{
		{"wan", 3, 2, true}, {"lan", 0, 0, true}, {"sfp", 0, 0, false},
	} {
		got, ok := snapshot.Interface(want.name)
		if !ok || got.RXBytesPerSecond != want.rx || got.TXBytesPerSecond != want.tx || got.HasRates != want.hasRates {
			t.Errorf("%s stats = %+v, present = %v, want %+v", want.name, got, ok, want)
		}
	}
}

func TestTrackerTreatsInvalidResourcesAsMissing(t *testing.T) {
	for _, test := range []struct {
		name      string
		resources Resources
	}{
		{"negative cpu", Resources{CPUPercent: -1}},
		{"cpu over 100", Resources{CPUPercent: 101}},
		{"cpu infinity", Resources{CPUPercent: math.Inf(1)}},
		{"cpu NaN", Resources{CPUPercent: math.NaN()}},
		{"invalid memory", Resources{MemoryTotalBytes: 2000, MemoryFreeBytes: 3000}},
		{"negative uptime", Resources{Uptime: -time.Second}},
	} {
		t.Run(test.name, func(t *testing.T) {
			tracker := newTestTracker(t)
			tracker.Observe(Sample{
				ObservedAt: testStart, Resources: &test.resources, Interfaces: []Interface{counter("wan", 0, 0)},
			})
			snapshot := tracker.Snapshot(testStart)
			if snapshot.Freshness != Fresh || snapshot.Resources != nil {
				t.Fatalf("invalid resources were accepted: %+v", snapshot)
			}
			if _, ok := snapshot.Interface("wan"); !ok {
				t.Fatal("invalid resources suppressed valid counters")
			}
		})
	}
}

func TestTrackerRebaselinesOnCounterDecreaseAndRouterReboot(t *testing.T) {
	tracker := newTestTracker(t)
	observe := func(step int, uptime time.Duration, wan, lan Interface) Snapshot {
		at := testStart.Add(time.Duration(step) * time.Second)
		tracker.Observe(Sample{ObservedAt: at, Resources: &Resources{Uptime: uptime}, Interfaces: []Interface{wan, lan}})
		return tracker.Snapshot(at)
	}
	observe(0, time.Hour, counter("wan", 100, 100), counter("lan", 200, 200))
	decrease := observe(1, time.Hour+time.Second, counter("wan", 5, 110), counter("lan", 210, 220))
	wan, _ := decrease.Interface("wan")
	lan, _ := decrease.Interface("lan")
	if wan.HasRates || !lan.HasRates || lan.RXBytesPerSecond != 10 || lan.TXBytesPerSecond != 20 {
		t.Fatalf("decrease affected the wrong source: WAN %+v, LAN %+v", wan, lan)
	}
	reboot := observe(2, time.Second, counter("wan", 50, 150), counter("lan", 300, 300))
	for _, name := range []string{"wan", "lan"} {
		if got, _ := reboot.Interface(name); got.HasRates {
			t.Errorf("%s has rates across the router reboot: %+v", name, got)
		}
	}
	recovered := observe(3, 2*time.Second, counter("wan", 60, 155), counter("lan", 308, 304))
	if got, _ := recovered.Interface("wan"); !got.HasRates || got.RXBytesPerSecond != 10 || got.TXBytesPerSecond != 5 {
		t.Fatalf("rates did not resume from the new baseline: %+v", got)
	}
}

func TestTrackerSkipsMissingDuplicateAndNonIncreasingSamples(t *testing.T) {
	tracker := newTestTracker(t)
	observe := func(step int, interfaces ...Interface) Snapshot {
		at := testStart.Add(time.Duration(step) * time.Second)
		tracker.Observe(Sample{ObservedAt: at, Interfaces: interfaces})
		return tracker.Snapshot(at)
	}
	observe(0, counter("wan", 1, 2), counter("lan", 2, 4))
	ambiguous := observe(1, counter("wan", 2, 3), counter("lan", 3, 6), counter("wan", 3, 4), counter("wan", 4, 5))
	if _, ok := ambiguous.Interface("wan"); ok {
		t.Fatal("duplicate counters were accepted")
	}
	if got, _ := ambiguous.Interface("lan"); !got.HasRates {
		t.Fatal("duplicate counters affected another interface")
	}
	for _, pair := range []struct {
		step int
		want Freshness
	}{
		{2, Fresh}, {2, Missing}, {1, Missing}, {3, Fresh}, {2, Missing}, {4, Fresh}, {16, Fresh},
	} {
		got := observe(pair.step, counter("wan", 20, 30))
		if stat, _ := got.Interface("wan"); got.Freshness != pair.want || stat.HasRates {
			t.Errorf("step %d freshness = %v, stats = %+v", pair.step, got.Freshness, stat)
		}
	}
	tracker.Observe(Sample{})
	if got := tracker.Snapshot(testStart.Add(17 * time.Second)); got.Freshness != Missing {
		t.Fatalf("failed poll retained measurements: %+v", got)
	}
	if got, _ := observe(17, counter("wan", 25, 50)).Interface("wan"); got.HasRates {
		t.Fatalf("failed poll retained baseline: %+v", got)
	}
	tracker.Reset()
	if got, _ := observe(18, counter("wan", 40, 60)).Interface("wan"); got.HasRates {
		t.Fatalf("reset retained baseline: %+v", got)
	}
}

func TestTrackerDetectsUptimeRollbackAfterMissingResources(t *testing.T) {
	tracker := newTestTracker(t)
	tracker.Observe(Sample{
		ObservedAt: testStart, Resources: &Resources{Uptime: time.Hour}, Interfaces: []Interface{counter("wan", 10, 20)},
	})
	tracker.Observe(Sample{ObservedAt: testStart.Add(time.Second), Interfaces: []Interface{counter("wan", 20, 40)}})
	at := testStart.Add(2 * time.Second)
	tracker.Observe(Sample{
		ObservedAt: at, Resources: &Resources{Uptime: time.Second}, Interfaces: []Interface{counter("wan", 25, 50)},
	})
	if got, ok := tracker.Snapshot(at).Interface("wan"); !ok || got.HasRates {
		t.Fatalf("uptime rollback after a missing health poll yielded unexpected stats: %+v, present = %v", got, ok)
	}
}

func TestNewTrackerRequiresPositiveMaximumAge(t *testing.T) {
	if _, err := NewTracker(0); err == nil {
		t.Fatal("accepted a zero maximum age")
	}
}
