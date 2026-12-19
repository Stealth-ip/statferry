package unifi

import (
	"encoding/json"
	"reflect"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestLogicalUplinkRequiresConfiguredAdoptedPair(t *testing.T) {
	gateway := identity.Record{MAC: "02:00:00:00:00:01", InformURL: "https://example.test/inform", Session: identity.Session{Adopted: true}}
	companion := gateway
	companion.MAC = "02:00:00:00:00:02"
	for _, tt := range []struct {
		name   string
		update func(*identity.Record, *identity.Record)
		want   string
	}{
		{"configured pair", func(_, _ *identity.Record) {}, companion.MAC},
		{"different companion", func(_, b *identity.Record) { b.MAC = "02:00:00:00:00:03" }, ""},
		{"different gateway", func(a, _ *identity.Record) { a.MAC = "02:00:00:00:00:03" }, ""},
		{"unadopted companion", func(_, b *identity.Record) { b.Session.Adopted = false }, ""},
		{"unadopted gateway", func(a, _ *identity.Record) { a.Session.Adopted = false }, ""},
		{"different controller", func(_, b *identity.Record) { b.InformURL = "https://other.example.test/inform" }, ""},
	} {
		t.Run(tt.name, func(t *testing.T) {
			a, b := gateway, companion
			tt.update(&a, &b)
			if got := logicalPeerMAC(a, b, gateway.MAC, companion.MAC); got != tt.want {
				t.Fatalf("peer MAC = %q, want %q", got, tt.want)
			}
		})
	}
}

func TestLogicalUplinkAddsOnlyVerifiedFields(t *testing.T) {
	now := time.Unix(100, 0)
	gateway := identity.Record{MAC: "02:00:00:00:00:01", Session: identity.Session{Adopted: true}}
	companion := gateway
	companion.MAC = "02:00:00:00:00:02"
	snapshot := func(time.Time) telemetry.Snapshot { return telemetry.Snapshot{} }
	for _, tc := range []struct {
		name                         string
		peerMAC                      string
		localSlot, localIf, remoteIf string
		build                        func(string) ([]byte, error)
	}{
		{"gateway", companion.MAC, "6", "eth5", "eth9", func(peer string) ([]byte, error) {
			return buildPayload(gateway, adoptedKey, []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}, now, now, snapshot, peer)
		}},
		{"companion", gateway.MAC, "10", "eth9", "eth5", func(peer string) ([]byte, error) {
			return buildCompanionPayload(companion, adoptedKey, []config.LANPort{{Slot: 2, CounterSource: "lan"}}, true, now, now, snapshot, peer)
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			baseline, err := tc.build("")
			if err != nil {
				t.Fatal(err)
			}
			linked, err := tc.build(tc.peerMAC)
			if err != nil {
				t.Fatal(err)
			}
			fields := decodePayload(t, linked)
			rows, _ := fields["lldp_table"].([]any)
			if len(rows) != 1 {
				t.Fatalf("expected one logical peer, got %v", rows)
			}
			row := rows[0].(map[string]any)
			if row["chassis_id"] != tc.peerMAC || row["local_port_idx"] != json.Number(tc.localSlot) ||
				row["local_port_name"] != tc.localIf || row["port_id"] != tc.remoteIf || row["is_wired"] != true {
				t.Fatalf("unexpected logical peer: %v", row)
			}
			delete(fields, "lldp_table")
			if tc.name == "companion" {
				want := []any{map[string]any{"name": "eth9", "mac": companion.MAC, "num_port": json.Number("1"), "up": true}}
				if fields["uplink"] != "eth9" || !reflect.DeepEqual(fields["if_table"], want) {
					t.Fatal("companion is missing its local uplink interface")
				}
				delete(fields, "uplink")
				delete(fields, "if_table")
				ports := fields["port_table"].([]any)
				uplink := ports[9].(map[string]any)
				copper := ports[8].(map[string]any)
				if copper["port_idx"] != json.Number("9") || copper["is_uplink"] != false ||
					uplink["port_idx"] != json.Number("10") || uplink["is_uplink"] != true ||
					uplink["up"] != true || uplink["speed"] != nil || copper["up"] != nil {
					t.Fatalf("expected only the logical SFP+ side to be up with no measured speed: %v", ports[8:])
				}
				delete(uplink, "up")
			} else {
				ports := fields["port_table"].([]any)
				want := map[string]any{"port_idx": json.Number("6"), "ifname": "eth5", "media": "SFP+"}
				if len(ports) != 2 || !reflect.DeepEqual(ports[1], want) {
					t.Fatalf("gateway port table = %v", ports)
				}
				fields["port_table"] = ports[:1]
			}
			if !reflect.DeepEqual(fields, decodePayload(t, baseline)) {
				t.Fatal("logical uplink altered baseline fields")
			}
		})
	}
}
