package unifi

import (
	"encoding/json"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestTemperatureOnlyOnAdoptedMeasuredFlexAndClears(t *testing.T) {
	now := time.Unix(100, 0)
	tracker, err := telemetry.NewTracker(3 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	adopted := identity.Session{Adopted: true}
	record := identity.Record{Model: identity.CompanionModel, Session: adopted}
	temp := 42.5
	tracker.Observe(telemetry.Sample{ObservedAt: now, DeviceTemperatureC: &temp})
	temp = 50 // A later mutation of the caller's value cannot change the snapshot.
	for _, tc := range []struct {
		name      string
		at        time.Time
		record    identity.Record
		snapshot  func(time.Time) telemetry.Snapshot
		wantFlag  any
		wantValue any
	}{
		{"fresh companion", now, record, tracker.Snapshot, true, json.Number("42.5")},
		{"stale companion", now.Add(4 * time.Second), record, tracker.Snapshot, false, nil},
		{"unadopted", now, identity.Record{Model: identity.CompanionModel}, tracker.Snapshot, nil, nil},
		{"synthetic", now, record, nil, nil, nil},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := buildCompanionPayload(tc.record, adoptedKey, nil, false, now, tc.at, tc.snapshot, "")
			if err != nil {
				t.Fatal(err)
			}
			fields := decodePayload(t, payload)
			if fields["has_temperature"] != tc.wantFlag || fields["general_temperature"] != tc.wantValue {
				t.Errorf("unexpected device temperature flags or value")
			}
		})
	}
	gateway := identity.Record{Model: identity.Model, Session: adopted}
	payload, err := buildPayload(gateway, adoptedKey, nil, now, now, tracker.Snapshot, "02:00:00:00:00:22")
	if err != nil {
		t.Fatal(err)
	}
	fields := decodePayload(t, payload)
	if fields["has_temperature"] != nil || fields["general_temperature"] != nil {
		t.Fatal("reported the companion device temperature also on the gateway")
	}
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(time.Second)})
	payload, err = buildCompanionPayload(record, adoptedKey, nil, false, now, now.Add(time.Second), tracker.Snapshot, "")
	if err != nil {
		t.Fatal(err)
	}
	fields = decodePayload(t, payload)
	if fields["has_temperature"] != false || fields["general_temperature"] != nil {
		t.Fatal("fresh poll without health did not clear the previous temperature")
	}
}
