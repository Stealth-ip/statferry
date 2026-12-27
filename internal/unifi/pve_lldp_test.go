package unifi

import (
	"encoding/json"
	"net/netip"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func TestPVEObservedLLDPUsesOpaqueIDAndDoesNotInventRemoteLink(t *testing.T) {
	record := identity.Record{Model: profile.Switch48G2, MAC: "00:00:5e:00:53:11",
		Binding: identity.Binding{Node: "test-pve", Bridge: "vmbr0", BridgeMAC: "00:00:5e:00:53:11"},
		Session: identity.Session{Adopted: true}}
	now := time.Unix(1_797_000_000, 0)
	const chassis = "00:00:5e:00:53:22"
	const wirePort = "00:00:5E:00:53:22"
	for _, tc := range []struct {
		name             string
		hint             *config.PVEUplink
		snap             projection.PVESnapshot
		wantID, wantDesc string
	}{
		{"none", nil, projection.PVESnapshot{Fresh: true}, "", ""},
		{"legacy", &config.PVEUplink{ParentMAC: chassis, ParentPort: 3}, projection.PVESnapshot{Fresh: true}, "eth2", "Logical port 3"},
		{"agree", &config.PVEUplink{ParentMAC: chassis, ParentPort: 3}, projection.PVESnapshot{Fresh: true, LLDPObservedOnly: true, LLDP: &proxmox.LLDPObservation{SnapshotAt: now, ChassisMAC: chassis, PortID: wirePort, PortDescription: "Port 3"}}, wirePort, "Port 3"},
		{"observed native port outside Flex", nil, projection.PVESnapshot{Fresh: true, LLDPObservedOnly: true, LLDP: &proxmox.LLDPObservation{SnapshotAt: now, ChassisMAC: chassis, PortID: wirePort, PortDescription: "Port 28"}}, wirePort, "Port 28"},
		{"configured observer no fallback", &config.PVEUplink{ParentMAC: chassis, ParentPort: 3}, projection.PVESnapshot{Fresh: true, LLDPObservedOnly: true}, "", ""},
		{"conflict", &config.PVEUplink{ParentMAC: chassis, ParentPort: 2}, projection.PVESnapshot{Fresh: true, LLDPObservedOnly: true, LLDP: &proxmox.LLDPObservation{SnapshotAt: now, ChassisMAC: chassis, PortID: wirePort, PortDescription: "Port 3"}}, "", ""},
		{"stale", nil, projection.PVESnapshot{Fresh: true, LLDPObservedOnly: true, LLDP: &proxmox.LLDPObservation{SnapshotAt: now.Add(-21 * time.Second), ChassisMAC: chassis, PortID: wirePort, PortDescription: "Port 2"}}, "", ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			payload, err := buildPVEPayload(record, "", now, tc.snap, tc.hint)
			if err != nil {
				t.Fatal(err)
			}
			var parsed struct {
				Uplink string           `json:"uplink"`
				LLDP   []map[string]any `json:"lldp_table"`
			}
			if err := json.Unmarshal(payload, &parsed); err != nil {
				t.Fatal(err)
			}
			if parsed.Uplink != "eth47" {
				t.Fatalf("unexpected local uplink: %s", parsed.Uplink)
			}
			if tc.wantID == "" {
				if len(parsed.LLDP) != 0 {
					t.Fatalf("unexpected evidence: %+v", parsed.LLDP)
				}
				return
			}
			if len(parsed.LLDP) != 1 {
				t.Fatalf("missing LLDP evidence: %+v", parsed.LLDP)
			}
			row := parsed.LLDP[0]
			if row["chassis_id"] != chassis || row["port_id"] != tc.wantID || row["port_descr"] != tc.wantDesc ||
				row["local_port_idx"] != float64(48) || row["local_port_name"] != "eth47" || row["is_wired"] != true ||
				row["speed"] != nil || row["full_duplex"] != nil || row["uplink_remote_port"] != nil {
				t.Fatalf("unsafe or wrong observed LLDP: %+v", row)
			}
		})
	}
}

// Optional observed LLDP must not couple or overwrite independent logical
// guest speed and address metadata. The physical uplink remains unmeasured.
func TestPVECombinedLLDPIPv4NominalGuestSpeed(t *testing.T) {
	const own = "00:00:5e:00:53:11"
	const parent = "00:00:5e:00:53:22"
	record := identity.Record{Model: profile.Switch48G2, MAC: own,
		Binding: identity.Binding{Node: "test-pve", Bridge: "vmbr0", BridgeMAC: own},
		Session: identity.Session{Adopted: true}}
	now := time.Now()
	snap := projection.PVESnapshot{
		Fresh: true, LLDPObservedOnly: true,
		ManagementIPv4: netip.MustParseAddr("192.0.2.11"),
		Slots: []projection.PVESlot{{Slot: 1, Present: true, Key: projection.PVENICKey{Kind: "lxc", VMID: 100}, State: proxmox.Running,
			LogicalClient: &projection.PVELogicalClient{MAC: "00:00:5e:00:53:33", VLAN: 20, IPv4: netip.MustParseAddr("192.0.2.33")}}},
		LLDP: &proxmox.LLDPObservation{SnapshotAt: now, ChassisMAC: parent, PortID: "opaque", PortDescription: "Port 3"},
	}
	for _, observed := range []bool{true, false} {
		if !observed {
			snap.LLDP.SnapshotAt = now.Add(-21 * time.Second)
		}
		payload, err := buildPVEPayload(record, "", now, snap, nil)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if err := json.Unmarshal(payload, &fields); err != nil {
			t.Fatal(err)
		}
		rows := fields["port_table"].([]any)
		guest := rows[0].(map[string]any)
		client := guest["mac_table"].([]any)[0].(map[string]any)
		uplink := rows[47].(map[string]any)
		if fields["ip"] != "192.0.2.11" || guest["up"] != true || guest["speed"] != float64(1000) ||
			client["ip"] != "192.0.2.33" || client["vlan"] != float64(20) || uplink["speed"] != nil ||
			(len(fields["lldp_table"].([]any)) == 1) != observed {
			t.Fatal("independent LLDP, address and nominal speed fields did not compose")
		}
	}
}
