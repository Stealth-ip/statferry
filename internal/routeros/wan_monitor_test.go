package routeros

import (
	"net/netip"
	"testing"
	"time"

	"statferry/internal/telemetry"
)

func TestWANMonitorBoundsObservedWindow(t *testing.T) {
	origin := time.Unix(1000, 0)
	m := probeHistory{target: netip.MustParseAddr("192.0.2.1"), interval: time.Minute}
	const gap = 15 * time.Second
	var done uint64 = 81
	var failed uint64 = 8
	result := m.observe(probeRead{at: origin, completed: done, failed: failed, rtt: 90 * time.Millisecond}, gap)
	if result.RTT != 0 {
		t.Fatal("initial cumulative probe leaked")
	}
	for seconds := 10; seconds <= 240; seconds += 10 {
		if seconds%60 == 0 {
			done++
		}
		if seconds == 180 {
			failed++
		}
		var rtt time.Duration
		if seconds != 180 {
			rtt = 40 * time.Millisecond
		}
		result = m.observe(probeRead{at: origin.Add(time.Duration(seconds) * time.Second), completed: done, failed: failed, rtt: rtt}, gap)
		if seconds == 60 && result.RTT != 40*time.Millisecond {
			t.Fatalf("new probe: %+v", result)
		}
		if seconds < 240 && result.Completed != 0 {
			t.Fatalf("unobserved ratio at %d: %+v", seconds, result)
		}
		if seconds == 180 && result.RTT != 0 {
			t.Fatalf("failed probe reused an RTT: %+v", result)
		}
	}
	if result.Completed != 3 || result.Failed != 1 || result.Window != 3*time.Minute || result.ValidUntil != origin.Add(315*time.Second) {
		t.Fatalf("invalid observed result: %+v", result)
	}
	result = m.observe(probeRead{at: origin.Add(250 * time.Second), completed: done + 2, failed: failed, rtt: 40 * time.Millisecond}, gap)
	if result.Completed != 5 || result.Failed != 1 || result.RTT == 0 {
		t.Fatalf("batched counter delta was lost: %+v", result)
	}
	result = m.observe(probeRead{at: origin.Add(260 * time.Second), completed: 1, failed: 0, rtt: 40 * time.Millisecond}, gap)
	if result.Completed != 0 || result.RTT != 0 {
		t.Fatalf("counter reset kept observations: %+v", result)
	}
	result = m.observe(probeRead{at: origin.Add(330 * time.Second), completed: 2, failed: 0, rtt: 40 * time.Millisecond}, gap)
	if result.RTT != 0 {
		t.Fatalf("polling gap kept observations: %+v", result)
	}
}

func TestWANMonitorStaysFreshWhileWaitingForNextPoll(t *testing.T) {
	start := time.Unix(1000, 0)
	const gap = 15 * time.Second
	m := probeHistory{interval: time.Minute}
	m.observe(probeRead{at: start, completed: 10}, gap)
	for seconds := 10; seconds <= 140; seconds += 10 {
		done := uint64(11)
		if seconds >= 80 {
			done++
		}
		at := start.Add(time.Duration(seconds) * time.Second)
		observation := m.observe(probeRead{at: at, completed: done, rtt: 40 * time.Millisecond}, gap)
		if observation.RTT != 40*time.Millisecond || !at.Add(9*time.Second).Before(observation.ValidUntil) {
			t.Fatalf("monitor expired before the next poll at %ds: %+v", seconds, observation)
		}
	}
	observation := m.observe(probeRead{at: start.Add(150 * time.Second), completed: 12, rtt: 40 * time.Millisecond}, gap)
	if observation.RTT == 0 {
		t.Fatal("monitor expired within the detection window")
	}
	observation = m.observe(probeRead{at: start.Add(160 * time.Second), completed: 12}, gap)
	if observation.RTT != 0 {
		t.Fatal("monitor retained an expired measurement")
	}
}

func TestWANMonitorWindowRestartsAfterProbesStop(t *testing.T) {
	start := time.Unix(1000, 0)
	m := probeHistory{interval: time.Minute}
	var done uint64
	for seconds := 0; seconds <= 300; seconds += 10 {
		if seconds == 60 || seconds == 120 || seconds == 180 || seconds == 300 {
			done++
		}
		observation := m.observe(probeRead{
			at: start.Add(time.Duration(seconds) * time.Second), completed: done,
		}, 15*time.Second)
		if observation.Completed != 0 {
			t.Fatalf("reported availability across a stopped probe at %ds: %+v", seconds, observation)
		}
	}
}

func TestWANMonitorDiscoversScopedTargetsAndRebaselinesHostChanges(t *testing.T) {
	var m wanMonitor
	first := probeKey{"*1", netip.MustParseAddr("192.0.2.1")}
	second := probeKey{"*2", netip.MustParseAddr("192.0.2.2")}
	lan := probeKey{"*3", netip.MustParseAddr("192.0.2.3")}
	for _, tc := range []struct {
		comment, disabled string
		valid             bool
	}{
		{"", "false", true}, {"office", "false", true}, {"office", "true", false},
	} {
		row := map[string]string{".id": first.id, "comment": tc.comment, "host": first.host.String(), "type": "icmp", "disabled": tc.disabled}
		if key, valid := probeIdentity(row); key != first || valid != tc.valid {
			t.Fatalf("incorrect selection for %v: %v, %v", row, key, valid)
		}
	}
	routes := []wanRoute{
		{netip.MustParsePrefix("0.0.0.0/0"), true},
		{netip.PrefixFrom(lan.host, 32), false},
	}
	probes := map[probeKey]time.Duration{first: time.Minute, second: 30 * time.Second, lan: time.Minute}
	now := time.Unix(1000, 0)
	observe := func(firstDone, secondDone uint64) telemetry.WANMonitorMeasurements {
		up := func(done uint64) probeRead {
			return probeRead{at: now, completed: done, rtt: time.Millisecond, up: true}
		}
		defer func() { now = now.Add(10 * time.Second) }()
		return m.observeRows(probes, map[probeKey]probeRead{first: up(firstDone), second: up(secondDone), lan: up(firstDone)}, routes, true, 20*time.Second)
	}
	if initial := observe(7, 9); len(initial.Targets) != 0 {
		t.Fatalf("startup published historical measurements: %+v", initial)
	}
	ready := observe(8, 10)
	if len(ready.Targets) != 2 || ready.Targets[0].Target != first.host || ready.Targets[1].Target != second.host ||
		ready.Targets[0].ValidUntil.Sub(ready.Targets[1].ValidUntil) != 30*time.Second {
		t.Fatalf("missing independent live measurements: %+v", ready)
	}
	delete(probes, first)
	first.host = netip.MustParseAddr("192.0.2.4")
	probes[first] = time.Minute
	replaced := observe(9, 10)
	if len(replaced.Targets) != 1 || replaced.Targets[0] != ready.Targets[1] {
		t.Fatalf("target change affected unrelated history: %+v", replaced)
	}
	if replaced = observe(10, 10); len(replaced.Targets) != 2 || replaced.Targets[1].Target != first.host || replaced.Targets[1].Completed != 0 {
		t.Fatalf("replacement did not publish its own measurement: %+v", replaced)
	}
	delete(probes, first)
	if disabled := observe(10, 11); len(disabled.Targets) != 1 || disabled.Targets[0].Target != second.host {
		t.Fatalf("disabling one probe affected the surviving probe: %+v", disabled)
	}
}

func TestWANMonitorRequiresMeasuredFailuresForEveryEligibleTarget(t *testing.T) {
	var m wanMonitor
	first := probeKey{"*1", netip.MustParseAddr("192.0.2.1")}
	second := probeKey{"*2", netip.MustParseAddr("192.0.2.2")}
	probes := map[probeKey]time.Duration{first: 10 * time.Second, second: 10 * time.Second}
	routes := []wanRoute{{netip.MustParsePrefix("0.0.0.0/0"), true}}
	for i := uint64(1); i <= 6; i++ {
		at := time.Unix(1000+int64(10*i), 0)
		rows := map[probeKey]probeRead{first: {at: at, completed: i, failed: i}}
		if i != 6 {
			rows[second] = probeRead{at: at, completed: i, failed: i}
		}
		got := m.observeRows(probes, rows, routes, true, 20*time.Second)
		want := i == 5
		if got.AllDown != want {
			t.Fatalf("poll %d all-down = %v, want %v: %+v", i, got.AllDown, want, got)
		}
	}
}
