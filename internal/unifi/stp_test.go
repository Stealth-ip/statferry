package unifi

import (
	"encoding/json"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestReadOnlySTPInformAndWithdrawal(t *testing.T) {
	now := time.Unix(14000, 0)
	tracker, err := telemetry.NewTracker(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	matrix := []telemetry.Interface{
		{Name: "blocked", LinkState: telemetry.LinkUp, STP: telemetry.STPDiscarding},
		{Name: "active", LinkState: telemetry.LinkUp, STP: telemetry.STPForwarding},
		{Name: "learning", LinkState: telemetry.LinkUp, STP: telemetry.STPLearning},
		{Name: "down", LinkState: telemetry.LinkDown, STP: telemetry.STPDiscarding},
		{Name: "disabled", LinkState: telemetry.LinkDisabled, STP: telemetry.STPDiscarding},
		{Name: "logical", LinkState: telemetry.LinkUp, STP: telemetry.STPDiscarding},
		{Name: "wan", LinkState: telemetry.LinkUp, STP: telemetry.STPDiscarding},
	}
	ports := make([]config.Port, 0, len(matrix))
	lan := make([]config.LANPort, 0, len(matrix)-2)
	for i, row := range matrix {
		role := "lan"
		if row.Name == "wan" {
			role = "wan"
		}
		ports = append(ports, config.Port{Slot: i + 1, Role: role, CounterSource: row.Name})
		if i < 5 {
			lan = append(lan, config.LANPort{Slot: i + 1, CounterSource: row.Name})
		}
	}
	record := identity.Record{MAC: "02:00:00:00:00:01", Session: identity.Session{Adopted: true}}
	const peer = "02:00:00:00:00:02"
	tracker.Observe(telemetry.Sample{ObservedAt: now, Interfaces: matrix})
	assert := func(at time.Time, expected map[json.Number]string) {
		t.Helper()
		gateway, err := buildGatewayPayload(record, adoptedKey, ports, now, at, tracker.Snapshot, peer, true, false)
		if err != nil {
			t.Fatal(err)
		}
		flex, err := buildCompanionPayload(record, adoptedKey, lan, false, now, at, tracker.Snapshot, peer)
		if err != nil {
			t.Fatal(err)
		}
		for i, payload := range [][]byte{gateway, flex} {
			p := decodePayload(t, payload)
			if _, ok := p["switch_caps"]; ok {
				t.Fatal("read-only STP enabled switch capabilities")
			}
			for _, raw := range p["port_table"].([]any) {
				port := raw.(map[string]any)
				slot := port["port_idx"].(json.Number)
				want := expected[slot]
				got, present := port["stp_state"]
				if (want == "" && present) || (want != "" && got != want) {
					t.Fatalf("payload %d: port %v STP state %v, want %q", i, slot, got, want)
				}
				for _, field := range []string{"stp_supported", "stp_role", "stp_pathcost", "stp_edge_port"} {
					if _, ok := port[field]; ok {
						t.Fatalf("port %v declares %s", slot, field)
					}
				}
			}
		}
	}
	assert(now, map[json.Number]string{"1": "discarding", "2": "forwarding", "3": "learning"})
	assert(now.Add(6*time.Second), nil) // A stale snapshot omits previously asserted data.
	matrix[0].STP, matrix[1].STP, matrix[2].STP = telemetry.STPUnknown, telemetry.STPUnknown, telemetry.STPUnknown
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(2 * time.Second), Interfaces: matrix})
	assert(now.Add(2*time.Second), nil) // A successful poll without evidence withdraws it.
}
