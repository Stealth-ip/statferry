package unifi

import (
	"encoding/json"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func TestPVEAggregateOnlyDeviceInterface(t *testing.T) {
	const mac = "00:00:5e:00:53:11"
	record := identity.Record{Model: profile.Switch48G2, MAC: mac, Binding: identity.Binding{Node: "test-pve", Bridge: "vmbr0", BridgeMAC: mac}, Session: identity.Session{Adopted: true}}
	now := time.Now()
	sample := proxmox.NodeAggregate{At: now, RXBytes: 0, TXBytes: 12345}
	for _, tc := range []struct {
		name            string
		fresh, conflict bool
		at              time.Time
		expect          bool
	}{
		{"valid", true, false, now, true}, {"withdrawn", false, false, now, false}, {"conflict", true, true, now, false}, {"stale", true, false, now.Add(time.Minute), false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := buildPVEPayload(record, "", tc.at, projection.PVESnapshot{Fresh: tc.fresh, UplinkConflict: tc.conflict, NodeAggregate: &sample}, nil)
			if err != nil {
				t.Fatal(err)
			}
			var fields struct {
				Interfaces []map[string]any `json:"if_table"`
				Ports      []map[string]any `json:"port_table"`
			}
			if err := json.Unmarshal(payload, &fields); err != nil {
				t.Fatal(err)
			}
			for _, p := range fields.Ports {
				if p["rx_bytes"] != nil || p["tx_bytes"] != nil || p["speed"] != nil || p["up"] != nil {
					t.Fatalf("unsupported port telemetry: %+v", p)
				}
			}
			has := len(fields.Interfaces) == 1 && fields.Interfaces[0]["rx_bytes"] != nil
			if has != tc.expect {
				t.Fatalf("aggregate present=%v want %v", has, tc.expect)
			}
			if has && (fields.Interfaces[0]["rx_bytes"] != float64(0) || fields.Interfaces[0]["tx_bytes"] != float64(12345) || fields.Interfaces[0]["speed"] != nil) {
				t.Fatal(fields.Interfaces)
			}
		})
	}
}
