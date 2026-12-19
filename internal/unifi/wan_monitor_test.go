package unifi

import (
	"encoding/json"
	"net/netip"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestMeasuredInformPublishesOnlyScopedWANMonitor(t *testing.T) {
	now := time.Unix(1000, 0)
	record := identity.Record{Session: identity.Session{Adopted: true}}
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}
	monitor := telemetry.WANMonitorObservation{Target: netip.MustParseAddr("192.0.2.1"), ValidUntil: now.Add(time.Second), RTT: 40413 * time.Microsecond, Completed: 4, Failed: 1, Window: 185 * time.Second}
	encode := func(at time.Time) map[string]any {
		t.Helper()
		b, err := buildPayload(record, "fixture-key", ports, now, at, func(time.Time) telemetry.Snapshot {
			return telemetry.Snapshot{Freshness: telemetry.Fresh, WANMonitor: telemetry.WANMonitorMeasurements{Targets: []telemetry.WANMonitorObservation{monitor}, ObservedUptime: time.Minute, RespondingUntil: monitor.ValidUntil}}
		}, "")
		if err != nil {
			t.Fatal(err)
		}
		return decodePayload(t, b)
	}
	data := encode(now)
	wan := data["uptime_stats"].(map[string]any)["WAN"].(map[string]any)
	if wan["time_period"] != nil || wan["uptime"] != json.Number("60") || wan["availability"] != nil {
		t.Fatalf("unexpected WAN aggregate: %v", wan)
	}
	row := wan["alerting_monitors"].([]any)[0].(map[string]any)
	if row["availability"] != json.Number("75") || row["latency_average"] != json.Number("40.413") {
		t.Fatalf("unexpected monitor: %v", row)
	}
	port := data["port_table"].([]any)[0].(map[string]any)
	if port["name"] != "eth4" {
		t.Fatalf("WAN history key changed: %v", port)
	}
	if _, ok := encode(monitor.ValidUntil)["uptime_stats"]; ok {
		t.Fatal("expired monitor was published")
	}
	monitor.Completed = 0
	wan = encode(now)["uptime_stats"].(map[string]any)["WAN"].(map[string]any)
	if wan["time_period"] != nil || len(wan["alerting_monitors"].([]any)) != 0 || wan["monitors"].([]any)[0].(map[string]any)["availability"] != nil {
		t.Fatal("single RTT claimed historical coverage")
	}
}

func TestWANMonitorKeepsMixedFailureOutOfWANAlerting(t *testing.T) {
	now := time.Unix(1000, 0)
	up := telemetry.WANMonitorObservation{
		Target: netip.MustParseAddr("192.0.2.1"), RTT: time.Millisecond, ValidUntil: now.Add(time.Minute),
		Completed: 3, Window: 3 * time.Minute,
	}
	down := up
	down.Target = netip.MustParseAddr("192.0.2.2")
	down.RTT, down.Failed, down.Down = 0, 3, true
	measurements := telemetry.WANMonitorMeasurements{Targets: []telemetry.WANMonitorObservation{up, down}, ObservedUptime: time.Minute, RespondingUntil: up.ValidUntil}
	check := func(monitors, alerting int) map[string]any {
		t.Helper()
		fields := make(map[string]any)
		populateWANMonitor(fields, measurements, now)
		wan := fields["uptime_stats"].(map[string]any)["WAN"].(map[string]any)
		if len(wan["monitors"].([]any)) != monitors || len(wan["alerting_monitors"].([]any)) != alerting {
			t.Fatalf("unexpected WAN monitor data: %v", wan)
		}
		return wan
	}
	wan := check(2, 1)
	failure := wan["monitors"].([]any)[1].(map[string]any)
	if failure["availability"] != float64(0) || failure["latency_average"] != nil {
		t.Fatalf("mixed failure missing measured availability: %v", failure)
	}
	measurements.Targets[0].Completed = 0
	check(2, 0)
	measurements.Targets = []telemetry.WANMonitorObservation{down}
	measurements.AllDown = true
	measurements.ObservedUptime = 0
	if wan := check(1, 1); wan["uptime"] != nil {
		t.Fatalf("all-down window included measured uptime: %v", wan)
	}
	measurements.AllDown = false
	fields := make(map[string]any)
	populateWANMonitor(fields, measurements, now)
	if _, ok := fields["uptime_stats"]; ok {
		t.Fatalf("unknown aggregate emitted a misleading down state: %v", fields)
	}
}
