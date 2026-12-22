package unifi

import (
	"encoding/json"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestOptionalPortCountersMeasuredOnly(t *testing.T) {
	now := time.Unix(1000, 0)
	tracker, err := telemetry.NewTracker(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	zero, maxCount := uint64(0), ^uint64(0)
	rxErrors, txErrors, rxDropped, txDropped := uint64(701), uint64(702), uint64(703), uint64(704)
	in := telemetry.Interface{
		Name: "mapped", RXBytes: 123, TXBytes: 456,
		RXPackets: &zero, TXPackets: &maxCount, RXErrors: &rxErrors, TXErrors: &txErrors,
		RXDropped: &rxDropped, TXDropped: &txDropped,
	}
	observe := func(at time.Time) {
		tracker.Observe(telemetry.Sample{ObservedAt: at, Interfaces: []telemetry.Interface{in}})
	}
	observe(now)
	record := identity.Record{Session: identity.Session{Adopted: true}}
	builders := map[string]func(time.Time) ([]byte, error){
		"gateway": func(at time.Time) ([]byte, error) {
			return buildPayload(record, adoptedKey,
				[]config.Port{{Slot: 1, Role: "lan", CounterSource: "mapped"}, {Slot: 5, Role: "wan", CounterSource: "missing"}},
				now, at, tracker.Snapshot, "02:00:00:00:00:02")
		},
		"companion": func(at time.Time) ([]byte, error) {
			return buildCompanionPayload(record, adoptedKey,
				[]config.LANPort{{Slot: 1, CounterSource: "mapped"}},
				false, now, at, tracker.Snapshot, "02:00:00:00:00:02")
		},
	}
	keys := map[string]string{
		"rx_packets": "0", "tx_packets": "18446744073709551615",
		"rx_errors": "701", "tx_errors": "702", "rx_dropped": "703", "tx_dropped": "704",
	}
	check := func(at time.Time, expect func(string) bool) {
		t.Helper()
		for name, build := range builders {
			data, err := build(at)
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			found := false
			for _, raw := range decodePayload(t, data)["port_table"].([]any) {
				row := raw.(map[string]any)
				mapped := row["port_idx"] == json.Number("1")
				found = found || mapped
				for key, value := range keys {
					got, present := row[key]
					want := mapped && expect(key)
					if present != want || (want && got != json.Number(value)) {
						t.Errorf("%s slot %v: %s = %v (present %v), want %s (present %v)", name, row["port_idx"], key, got, present, value, want)
					}
				}
			}
			if !found {
				t.Errorf("%s mapped port missing", name)
			}
		}
	}
	check(now, func(string) bool { return true })
	in.RXErrors = nil
	observe(now.Add(time.Second))
	check(now.Add(time.Second), func(key string) bool { return key != "rx_errors" })
	check(now.Add(7*time.Second), func(string) bool { return false })
}
