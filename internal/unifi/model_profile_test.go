package unifi

import (
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func TestUSL48GeometryDoesNotInventMeasurements(t *testing.T) {
	p, _ := profile.Lookup(profile.Switch48G2)
	for slot := 1; slot <= p.PortCount; slot++ {
		port, ok := p.Port(slot)
		if !ok {
			t.Fatal("missing port")
		}
		row := modelPortRow(port, p.LogicalUplink)
		if row["port_idx"] != slot || row["is_uplink"] != (slot == 48) || len(row) != 5 {
			t.Fatalf("unexpected geometry or measurements: %+v", row)
		}
	}
}

func TestKnownProfileWithoutRendererDoesNotSendInform(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := identity.OpenProjection(dir, controller, profile.Switch48G2, "",
		identity.Binding{SourceKind: "proxmox", SourceID: "lab-cluster", ProjectionID: "lab-node"})
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	client := New(state, nil)
	client.http.Transport = fakeTransport(func(*http.Request) (*http.Response, error) {
		t.Fatal("a model without a renderer must not send inform")
		return nil, nil
	})
	if err := client.exchange(t.Context(), time.Now()); !errors.Is(err, errEncode) {
		t.Fatalf("missing renderer = %v", err)
	}
}

func TestPVEInformDoesNotInventAttachmentOrParentLink(t *testing.T) {
	record := identity.Record{Model: profile.Switch48G2, MAC: "02:00:00:00:00:99", Binding: identity.Binding{Node: "lab-node"}, Session: identity.Session{Adopted: true, Mode: identity.CBC}}
	snapshot := projection.PVESnapshot{Fresh: true, Slots: []projection.PVESlot{
		{Slot: 1, Key: projection.PVENICKey{Kind: "qemu", VMID: 100, Index: 0}, Present: true, State: proxmox.Running},
		{Slot: 2, Key: projection.PVENICKey{Kind: "lxc", VMID: 101, Index: 0}, Present: true, State: proxmox.Stopped},
	}}
	hint := &config.PVEUplink{ParentMAC: "02:00:00:00:00:98", ParentPort: 2}
	for _, tc := range []struct {
		name                      string
		fresh, conflict, wantHint bool
	}{
		{"fresh", true, false, true}, {"stale", false, false, false}, {"parent conflict", true, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			snapshot.Fresh = tc.fresh
			snapshot.UplinkConflict = tc.conflict
			body, err := buildPVEPayload(record, adoptedKey, time.Now(), snapshot, hint)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if json.Unmarshal(body, &fields) != nil {
				t.Fatal("bad JSON")
			}
			rows := fields["port_table"].([]any)
			if len(rows) != 52 {
				t.Fatal("wrong geometry")
			}
			for i, item := range rows {
				row := item.(map[string]any)
				if len(row["mac_table"].([]any)) != 0 || row["is_uplink"] != (i == 47) {
					t.Fatal("false client or slot")
				}
				if row["up"] == true {
					t.Fatal("fabricated positive link state")
				}
			}
			stopped := rows[1].(map[string]any)
			if tc.fresh && stopped["up"] != false {
				t.Fatal("stopped process not withdrawn")
			}
			if !tc.fresh && rows[0].(map[string]any)["name"] != "Port 1" {
				t.Fatal("stale label")
			}
			if (len(fields["lldp_table"].([]any)) > 0) != tc.wantHint {
				t.Fatal("configured hint in wrong state")
			}
			if _, ok := fields["uptime"]; ok {
				t.Fatal("invented host uptime")
			}
		})
	}
}

func TestPVEStaticLogicalMACRowsAndGreenLogicalLinkDefensiveConflicts(t *testing.T) {
	record := identity.Record{Model: profile.Switch48G2, MAC: "02:00:00:00:00:99", Binding: identity.Binding{Node: "lab-node"}, Session: identity.Session{Adopted: true, Mode: identity.CBC}}
	hint := &config.PVEUplink{ParentMAC: "02:00:00:00:00:98", ParentPort: 2}
	makeSlot := func(i int, mac string, state proxmox.RunState) projection.PVESlot {
		return projection.PVESlot{Slot: i, Key: projection.PVENICKey{Kind: "lxc", VMID: 99 + i, Index: 0}, Present: true, State: state, LogicalClient: &projection.PVELogicalClient{MAC: mac, VLAN: 20}}
	}
	slots := []projection.PVESlot{
		makeSlot(1, "02:00:00:00:00:01", proxmox.Running),
		makeSlot(2, "02:00:00:00:00:02", proxmox.Stopped),
		makeSlot(3, "02:00:00:00:00:03", proxmox.Unknown),
		makeSlot(4, "02:00:00:00:00:04", proxmox.Running),
		makeSlot(5, "02:00:00:00:00:99", proxmox.Running),
		makeSlot(6, "02:00:00:00:00:98", proxmox.Running),
		makeSlot(7, "02:00:00:00:00:55", proxmox.Running),
		makeSlot(8, "02:00:00:00:00:55", proxmox.Running),
		makeSlot(9, "02:00:00:00:00:09", proxmox.Running),
		makeSlot(10, "ff:ff:ff:ff:ff:ff", proxmox.Running),
		makeSlot(11, "02:00:00:00:00:11", proxmox.Running),
		makeSlot(12, "02:00:00:00:00:12", proxmox.Running),
		makeSlot(13, "02:00:00:00:00:13", proxmox.Running),
		makeSlot(14, "02:00:00:00:00:14", proxmox.Running),
		makeSlot(15, "02:00:00:00:00:15", proxmox.Running),
	}
	slots[3].AdministrativelyDown = true
	slots[8].Conflict = true
	slots[10].LogicalClient.VLAN = 4095
	slots[11].LogicalClient = nil // ownership withheld/missing MAC
	slots[12].Present = false
	slots[13].Key.Kind = "qemu"
	slots[14].Key.Kind = "unknown"
	for _, fresh := range []bool{true, false} {
		payload, err := buildPVEPayload(record, adoptedKey, time.Now(), projection.PVESnapshot{Fresh: fresh, Slots: slots}, hint)
		if err != nil {
			t.Fatal(err)
		}
		var fields map[string]any
		if json.Unmarshal(payload, &fields) != nil {
			t.Fatal("bad payload")
		}
		rows := fields["port_table"].([]any)
		if len(rows) != 52 {
			t.Fatal("wrong geometry")
		}
		for i, raw := range rows {
			row := raw.(map[string]any)
			macs := row["mac_table"].([]any)
			if (i == 0 || i == 13) && fresh {
				if len(macs) != 1 {
					t.Fatal("valid static logical row absent")
				}
				m := macs[0].(map[string]any)
				if m["mac"] != slots[i].LogicalClient.MAC || m["static"] != true || m["vlan"] != float64(20) || m["age"] != float64(0) {
					t.Fatal("incorrect logical row")
				}
				if _, ok := m["ip"]; ok {
					t.Fatal("invented IP")
				}
			} else if len(macs) != 0 {
				t.Fatal("invalid/stale/duplicate logical row")
			}
			eligible := fresh && (i == 0 || i == 13)
			if (row["up"] == true) != eligible {
				t.Fatal("logical link must match eligible static logical client")
			}
			if speed := row["speed"]; eligible && speed != float64(1000) || !eligible && speed != nil {
				t.Fatal("nominal GbE must appear only on eligible logical guest links")
			}
			if fresh && i == 1 && row["up"] != false {
				t.Fatal("stopped guest must stay down")
			}
			for _, key := range []string{"duplex", "full_duplex", "ip", "rx_bytes", "tx_bytes", "rx_rate", "tx_rate", "rx_packets", "tx_packets"} {
				if _, ok := row[key]; ok {
					t.Fatal("fabricated traffic/link fields")
				}
			}
		}
	}
}

func TestCompactPVEIndependentTrafficWithoutLogicalClientDoesNotInventGreen(t *testing.T) {
	record := identity.Record{MAC: "02:00:00:00:00:aa", Serial: "0200000000aa", Model: profile.Switch48G2, Binding: identity.Binding{SourceKind: "proxmox", SourceID: "pve", ProjectionID: "switch", Node: "a", SourceEndpoint: "https://pve.example.invalid/api2/json"}, Session: identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.CBC}}
	slot := projection.PVESlot{Slot: 1, Key: projection.PVENICKey{Kind: "qemu", VMID: 100}, Present: true, State: proxmox.Running, Traffic: &projection.PVEPortTraffic{RXBytes: 100, TXBytes: 230, HasRates: true, RXBitsPerSecond: 320, TXBitsPerSecond: 800}}
	payload, err := buildPVEPayload(record, adoptedKey, time.Now(), projection.PVESnapshot{Fresh: true, Slots: []projection.PVESlot{slot}}, nil)
	if err != nil {
		t.Fatal(err)
	}
	var fields map[string]any
	if json.Unmarshal(payload, &fields) != nil {
		t.Fatal("bad payload")
	}
	row := fields["port_table"].([]any)[0].(map[string]any)
	if len(row["mac_table"].([]any)) != 0 || row["up"] != nil || row["speed"] != nil {
		t.Fatal("ownership-withheld row fabricated client/green")
	}
	if row["rx_bytes"] != float64(100) || row["tx_bytes"] != float64(230) || row["rx_rate"] != float64(320) || row["tx_rate"] != float64(800) {
		t.Fatal("independent measured port stats omitted")
	}
}

func TestExplicitPVEBridgeDeclaresLocalLogicalUplinkOnly(t *testing.T) {
	const mac = "00:00:5e:00:53:77"
	for _, tc := range []struct {
		name                                  string
		fresh, conflict, adopted, bound, want bool
	}{
		{"verified bridge", true, false, true, true, true},
		{"stale", false, false, true, true, false},
		{"conflict", true, true, true, true, false},
		{"unadopted", true, false, false, true, false},
		{"generated identity", true, false, true, false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			record := identity.Record{Model: profile.Switch48G2, MAC: mac, Binding: identity.Binding{Node: "lab-node"}, Session: identity.Session{Adopted: tc.adopted, Mode: identity.CBC}}
			if tc.bound {
				record.Binding.Bridge, record.Binding.BridgeMAC = "vmbr0", mac
			}
			payload, err := buildPVEPayload(record, adoptedKey, time.Now(), projection.PVESnapshot{Fresh: tc.fresh, UplinkConflict: tc.conflict}, nil)
			if err != nil {
				t.Fatal(err)
			}
			var fields map[string]any
			if err = json.Unmarshal(payload, &fields); err != nil {
				t.Fatal(err)
			}
			if !tc.want {
				if fields["uplink"] != nil {
					t.Fatal("invalid or unobserved bridge announced local uplink")
				}
				return
			}
			if fields["uplink"] != "eth47" {
				t.Fatal("missing local logical uplink")
			}
			table := fields["if_table"].([]any)
			if len(table) != 1 {
				t.Fatal("wrong interface table")
			}
			row := table[0].(map[string]any)
			if len(row) != 3 || row["name"] != "eth47" || row["mac"] != mac || row["num_port"] != float64(1) {
				t.Fatalf("unexpected interface metadata: %v", row)
			}
			if len(fields["lldp_table"].([]any)) != 0 {
				t.Fatal("invented LLDP parent")
			}
			port := fields["port_table"].([]any)[47].(map[string]any)
			if port["is_uplink"] != true || port["up"] != nil || port["speed"] != nil || port["full_duplex"] != nil {
				t.Fatal("invented carrier or speed")
			}
		})
	}
}
