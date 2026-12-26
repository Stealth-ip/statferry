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
		{Slot: 1, Key: identity.PVENICKey{Kind: "qemu", VMID: 100, Index: 0}, Present: true, State: proxmox.Running},
		{Slot: 2, Key: identity.PVENICKey{Kind: "lxc", VMID: 101, Index: 0}, Present: true, State: proxmox.Stopped},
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
			if !tc.fresh && rows[0].(map[string]any)["name"] != "VM 100 net0 (reserved)" {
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
