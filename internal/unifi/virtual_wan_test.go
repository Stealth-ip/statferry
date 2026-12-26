package unifi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"reflect"
	"strings"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

const virtualAssignment = `{"udapi":{"interfaces":[
 {"identification":{"id":"eth0","type":"ethernet"},"status":{"enabled":true}},
 {"identification":{"id":"eth6","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"},"addresses":[{"origin":"dhcp"}]}
 ],"firewall":{"unused":"ignored"}}}`

func TestVirtualWANReassignmentPersistsBeforeInform(t *testing.T) {
	dir, store := openTestState(t)
	if err := store.SaveSession(identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "old", VirtualWANSlot: 5}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(6000, 0)
	tracker, err := telemetry.NewTracker(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tracker.Observe(telemetry.Sample{ObservedAt: now, Interfaces: []telemetry.Interface{
		{Name: "renamed-uplink", WANMedia: telemetry.PortMediaSFPPlus, LinkState: telemetry.LinkUp, RXBytes: 120, TXBytes: 85},
	}})
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: "renamed-uplink"}}
	client := NewWithTelemetry(store, ports, tracker.Snapshot)
	client.ConfigureVirtualWAN(true)
	client.logicalPeer = func(identity.Record) string { return "02:00:00:00:00:02" }
	for _, step := range []struct {
		name, version, wan, assignment, replyVersion string
		slot                                         int
		at                                           time.Time
		capable, reject                              bool
	}{
		{name: "discovery preserves WAN1", version: "old", wan: "eth4", slot: 5, at: now, capable: true},
		{name: "same version cannot move WAN1", version: "old", wan: "eth4", assignment: virtualAssignment, replyVersion: "old", slot: 5, at: now, capable: true, reject: true},
		{name: "Network accepts WAN1 on SFP7", version: "old", wan: "eth4", assignment: virtualAssignment, replyVersion: "new", slot: 7, at: now, capable: true},
		{name: "next inform acknowledges persisted change", version: "new", wan: "eth6", slot: 7, at: now, capable: true},
		{name: "stale poll cannot move WAN1", version: "new", wan: "eth6", assignment: strings.ReplaceAll(virtualAssignment, "eth6", "eth4"), replyVersion: "later", slot: 7, at: now.Add(2 * time.Second), reject: true},
	} {
		t.Run(step.name, func(t *testing.T) {
			client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
				defer req.Body.Close()
				frame, e := io.ReadAll(req.Body)
				if e != nil {
					t.Fatal(e)
				}
				pkt, e := wire.Decode(frame, adoptedKey)
				if e != nil {
					t.Fatal(e)
				}
				fields := decodePayload(t, pkt.Payload)
				if (fields["usg_caps"] == json.Number("2097152")) != step.capable {
					t.Fatal("WAN reassignment capability disagreed with the physical observation")
				}
				if fields["port_table"].([]any)[1].(map[string]any)["ifname"] != "eth0" {
					t.Fatal("gateway with a companion needs an explicit virtual LAN interface")
				}
				if fields["uplink"] != step.wan || len(fields["if_table"].([]any)) != 1 {
					t.Fatal("only the selected WAN should have an accounting interface")
				}
				rows := fields["port_table"].([]any)
				flex := fields["lldp_table"].([]any)[0].(map[string]any)
				if flex["local_port_idx"] != json.Number("6") || flex["port_id"] != "eth9" {
					t.Fatal("expected the logical Flex link on gateway port 6")
				}
				configRows := fields["config_port_table"].([]any)
				if step.wan == "eth4" && step.capable {
					want := map[string]any{"port_idx": json.Number("7"), "ifname": "eth6", "name": "eth6", "media": "SFP+"}
					if len(rows) != 4 || !reflect.DeepEqual(rows[2], want) {
						t.Fatalf("expected an unassigned SFP7 row without link or counters: %v", rows)
					}
					if len(configRows) != 3 || !reflect.DeepEqual(configRows[2], map[string]any{"ifname": "eth6", "name": "eth6"}) {
						t.Fatalf("expected only SFP7 as an unassigned config entry: %v", configRows)
					}
				} else {
					assertVacatedCopperPort(t, rows)
					if len(rows) != 4 || len(configRows) != 2 {
						t.Fatal("SFP7 must have only its active row after reassignment")
					}
				}
				wan := fields["if_table"].([]any)[0].(map[string]any)
				if fields["cfgversion"] != step.version || wan["name"] != step.wan {
					t.Fatalf("unexpected inform version or interface: %v, %v", fields["cfgversion"], wan)
				}
				if step.capable && (wan["rx_bytes"] != json.Number("120") || wan["tx_bytes"] != json.Number("85")) {
					t.Fatalf("inform lost its accounting source: %v", wan)
				}
				if step.assignment == "" {
					return response(http.StatusNoContent, nil), nil
				}
				reply, e := json.Marshal(map[string]any{"_type": "setparam", "cfgversion": step.replyVersion, "system_cfg": step.assignment})
				if e != nil {
					t.Fatal(e)
				}
				return response(http.StatusOK, makeReply(t, pkt.MAC, adoptedKey, true, string(reply))), nil
			})
			err := client.exchange(t.Context(), step.at)
			if step.reject && !errors.Is(err, errReply) || !step.reject && err != nil {
				t.Fatalf("exchange = %v, want rejection = %t", err, step.reject)
			}
			wantVersion := step.version
			if step.assignment != "" && !step.reject {
				wantVersion = step.replyVersion
			}
			if got := store.Current().Session; got.VirtualWANSlot != step.slot || got.ConfigVersion != wantVersion || got.Key != adoptedKey {
				t.Fatal("slot or version was not persisted correctly")
			}
		})
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := identity.Open(dir, controller)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	if got := reopened.Current().Session; got.ConfigVersion != "new" || got.VirtualWANSlot != 7 {
		t.Fatal("reopening lost the applied version or virtual slot")
	}
	cold := NewWithTelemetry(reopened, ports, func(time.Time) telemetry.Snapshot { return telemetry.Snapshot{} })
	cold.ConfigureVirtualWAN(true)
	cold.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		frame, err := io.ReadAll(req.Body)
		if err != nil {
			t.Fatal(err)
		}
		pkt, err := wire.Decode(frame, adoptedKey)
		if err != nil {
			t.Fatal(err)
		}
		fields := decodePayload(t, pkt.Payload)
		if fields["uplink"] != "eth6" || fields["cfgversion"] != "new" || fields["usg_caps"] != nil {
			t.Fatal("cold inform did not retain WAN7 and suspend reassignment")
		}
		assertVacatedCopperPort(t, fields["port_table"].([]any))
		return response(http.StatusNoContent, nil), nil
	})
	if err := cold.exchange(t.Context(), now); err != nil {
		t.Fatal(err)
	}
}

func assertVacatedCopperPort(t *testing.T, rows []any) {
	t.Helper()
	seen := make(map[any]bool, len(rows))
	for _, entry := range rows {
		row := entry.(map[string]any)
		slot := row["port_idx"]
		if seen[slot] {
			t.Fatalf("duplicate port slot %v in %v", slot, rows)
		}
		seen[slot] = true
		if slot == json.Number("5") {
			want := map[string]any{"port_idx": slot, "ifname": "eth4", "name": "eth4", "media": "GE"}
			if !reflect.DeepEqual(row, want) {
				t.Fatalf("vacated copper port should report only its identity and media: %v", row)
			}
		}
	}
	if !seen[json.Number("5")] {
		t.Fatal("vacated copper port missing from inform")
	}
}

func TestVirtualWANReassignmentRejectsInvalidProvisioning(t *testing.T) {
	_, store := openTestState(t)
	record := store.Current()
	record.Session = identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "old", VirtualWANSlot: 7}
	client := NewWithTelemetry(store, []config.Port{{Slot: 1, Role: "lan"}, {Slot: 7, Role: "wan"}}, func(time.Time) telemetry.Snapshot { return telemetry.Snapshot{} })
	client.ConfigureVirtualWAN(true)
	if got, err := nextSessionWithWAN(record, []byte(`{"_type":"setparam","cfgversion":"new"}`), 7, client.validVirtualWANSlot); err != nil || got != record.Session {
		t.Fatal("configuration version advanced without an assignment")
	}

	for _, cfg := range []string{
		"{",
		`{"udapi":{"interfaces":[{"identification":{"id":"eth0","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}}]}}`,
		`{"udapi":{"interfaces":[{"identification":{"id":"eth5","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}}]}}`,
		`{"udapi":{"interfaces":[{"identification":{"id":"eth6","type":"vlan"},"status":{"enabled":true,"comment":"WAN"}}]}}`,
		`{"udapi":{"interfaces":[{"identification":{"id":"eth6","type":"ethernet"},"status":{"enabled":false,"comment":"WAN"}}]}}`,
		`{"udapi":{"interfaces":[{"identification":{"id":"eth6","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}},{"identification":{"id":"eth4","type":"ethernet"},"status":{"enabled":true,"comment":"WAN2"}}]}}`,
	} {
		body, err := json.Marshal(map[string]any{"_type": "setparam", "cfgversion": "new", "system_cfg": cfg})
		if err != nil {
			t.Fatal(err)
		}
		got, err := nextSessionWithWAN(record, body, 7, client.validVirtualWANSlot)
		if !errors.Is(err, errReply) || got != record.Session {
			t.Fatal("invalid configuration was acknowledged")
		}
	}
}

func TestStandaloneVirtualWANFreshSameSlotAndStaleMove(t *testing.T) {
	_, store := openTestState(t)
	before := identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "known"}
	if e := store.SaveSession(before); e != nil {
		t.Fatal(e)
	}
	now := time.Unix(6000, 0)
	tracker, e := telemetry.NewTracker(time.Second)
	if e != nil {
		t.Fatal(e)
	}
	tracker.Observe(telemetry.Sample{ObservedAt: now, Interfaces: []telemetry.Interface{{Name: "wan", WANMedia: telemetry.PortMediaSFPPlus, LinkState: telemetry.LinkUp, RXBytes: 120, TXBytes: 85}, {Name: "lan", LinkState: telemetry.LinkUp, RXBytes: 60, TXBytes: 50}}})
	client := NewWithTelemetry(store, []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}, {Slot: 1, Role: "lan", CounterSource: "lan"}}, tracker.Snapshot)
	client.ConfigureVirtualWAN(false)
	for _, step := range []struct {
		at                  time.Time
		assignment, version string
		wantSlot            int
		wantVersion         string
		wantClass           replyFailureClass
	}{
		{now, strings.ReplaceAll(virtualAssignment, "eth6", "eth4"), "same-slot", 0, "same-slot", ""},
		{now.Add(2 * time.Second), virtualAssignment, "move-stale", 0, "same-slot", replyWANSlot},
		{now, "{", "bad-shape", 0, "same-slot", replyWANJSON},
		{now, virtualAssignment, "moved", 7, "moved", ""},
	} {
		client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			raw, e := io.ReadAll(req.Body)
			if e != nil {
				t.Fatal(e)
			}
			pkt, e := wire.Decode(raw, adoptedKey)
			if e != nil {
				t.Fatal(e)
			}
			b, e := json.Marshal(map[string]any{"_type": "setparam", "cfgversion": step.version, "system_cfg": step.assignment})
			if e != nil {
				t.Fatal(e)
			}
			return response(http.StatusOK, makeReply(t, pkt.MAC, adoptedKey, true, string(b))), nil
		})
		err := client.exchange(t.Context(), step.at)
		if step.wantClass != "" {
			var rejected replyRejection
			if !errors.As(err, &rejected) || rejected.class != step.wantClass {
				t.Fatalf("wrong rejection: %v", err)
			}
		} else if err != nil {
			t.Fatal(err)
		}
		got := store.Current().Session
		if got.VirtualWANSlot != step.wantSlot || got.ConfigVersion != step.wantVersion || got.Key != adoptedKey {
			t.Fatal("standalone WAN slot/cfgversion atomicity failed")
		}
	}
}
