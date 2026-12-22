package unifi

import (
	"encoding/json"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestLoopProtectionInformIsScopedAndFresh(t *testing.T) {
	now := time.Unix(15000, 0)
	tracker, err := telemetry.NewTracker(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	rows := []telemetry.Interface{
		{Name: "protected", LinkState: telemetry.LinkDown, LoopProtected: true},
		{Name: "plain", LinkState: telemetry.LinkDown},
		{Name: "admin", LinkState: telemetry.LinkDisabled, LoopProtected: true},
		{Name: "up", LinkState: telemetry.LinkUp, LoopProtected: true},
		{Name: "wan", LinkState: telemetry.LinkDown, LoopProtected: true},
	}
	lan := []config.LANPort{{Slot: 1, CounterSource: "protected"}, {Slot: 2, CounterSource: "plain"}, {Slot: 3, CounterSource: "admin"}, {Slot: 4, CounterSource: "up"}}
	gateway := []config.Port{{Slot: 1, Role: "lan", CounterSource: "protected"}, {Slot: 5, Role: "wan", CounterSource: "wan"}}
	record := identity.Record{MAC: "02:00:00:00:00:01", Session: identity.Session{Adopted: true}}
	const peer = "02:00:00:00:00:02"

	assert := func(payload []byte, err error, fault bool) {
		t.Helper()
		if err != nil {
			t.Fatal(err)
		}
		fields := decodePayload(t, payload)
		if fields["switch_caps"] != nil || fields["fw_caps"] != json.Number("0") {
			t.Fatal("an observation advertised an extra control")
		}
		ports, _ := fields["port_table"].([]any)
		var count int
		for _, raw := range ports {
			port := raw.(map[string]any)
			if port["error_disabled"] != nil || port["error_disabled_reason"] != nil {
				count++
				if !fault || port["port_idx"] != json.Number("1") || port["up"] != false ||
					port["error_disabled"] != true || port["error_disabled_reason"] != json.Number("1") {
					t.Fatalf("unexpected Loop Protect inform on slot %v: %+v", port["port_idx"], port)
				}
			}
			if port["satisfaction"] != nil || port["satisfaction_reason"] != nil || port["anomalies"] != nil {
				t.Fatal("invented health score or anomaly")
			}
		}
		if (count == 1) != fault {
			t.Fatalf("fault present = %t, want %t", count > 0, fault)
		}
	}

	tracker.Observe(telemetry.Sample{ObservedAt: now, Interfaces: rows})
	payload, err := buildCompanionPayload(record, adoptedKey, lan, false, now, now, tracker.Snapshot, peer)
	assert(payload, err, true)
	payload, err = buildGatewayPayload(record, adoptedKey, gateway, now, now, tracker.Snapshot, peer, false, false)
	assert(payload, err, false)
	payload, err = buildCompanionPayload(record, adoptedKey, lan, false, now, now.Add(6*time.Second), tracker.Snapshot, peer)
	assert(payload, err, false)
	payload, err = buildCompanionPayload(record, adoptedKey, lan, false, now, now, nil, peer)
	assert(payload, err, false)
	rows[0].LoopProtected = false
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(time.Second), Interfaces: rows})
	payload, err = buildCompanionPayload(record, adoptedKey, lan, false, now, now.Add(time.Second), tracker.Snapshot, peer)
	assert(payload, err, false)
}
