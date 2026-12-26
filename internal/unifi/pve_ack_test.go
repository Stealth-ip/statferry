package unifi

import (
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"os"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func TestPVECoordinatedAckExactAdoptedFrame(t *testing.T) {
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	state, err := identity.OpenProjection(dir, controller, profile.Switch48G2, "", identity.Binding{SourceKind: "proxmox", SourceID: "source", ProjectionID: "node", Node: "node", SourceEndpoint: "https://pve.invalid/api2/json"})
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	prepared, finished := 0, 0
	accepted := false
	const logical = "02:00:00:00:00:33"
	client, err := NewCoordinatedPVE(state, nil, func(time.Time) projection.PVESnapshot {
		uptime := uint64(42)
		return projection.PVESnapshot{Fresh: true, NodeUptimeSeconds: &uptime}
	}, func(time.Time) (projection.PVESnapshot, func(bool)) {
		prepared++
		return projection.PVESnapshot{Fresh: true, Slots: []projection.PVESlot{{Slot: 1, Key: projection.PVENICKey{Kind: "lxc", VMID: 100, Index: 0}, Present: true, State: proxmox.Running, LogicalClient: &projection.PVELogicalClient{MAC: logical, VLAN: 1}}}}, func(ok bool) { finished++; accepted = ok }
	})
	if err != nil {
		t.Fatal(err)
	}
	// An unadopted frame must not reserve or acknowledge logical claims.
	client.http.Transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
		data, err := io.ReadAll(r.Body)
		if err != nil {
			t.Fatal(err)
		}
		frame, err := wire.Decode(data, wire.DefaultKey)
		if err != nil {
			t.Fatal(err)
		}
		var payload map[string]any
		if json.Unmarshal(frame.Payload, &payload) != nil || payload["uptime"] != float64(42) || payload["port_table"] != nil {
			t.Fatal("first discovery frame must preserve fresh measured uptime without inventory")
		}
		return response(http.StatusNoContent, nil), nil
	})
	if err := client.exchange(t.Context(), time.Now()); err != nil || prepared != 0 || finished != 0 {
		t.Fatal("unadopted ACK/prepare")
	}
	if err := state.SaveSession(identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM}); err != nil {
		t.Fatal(err)
	}
	for i, tc := range []struct {
		name      string
		status    int
		body      string
		transport bool
		ack       bool
	}{
		{"204 no content unverified", 204, "", false, false},
		{"404 not an ack", 404, "", false, false},
		{"200 empty unverified", 200, "", false, false},
		{"200 valid frame", 200, `{"_type":"setstate","cfgversion":"one"}`, false, true},
		{"200 invalid frame", 200, "invalid", false, false},
		{"transport uncertain", 0, "", true, false},
		{"500 not accepted", 500, "", false, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			client.http.Transport = fakeTransport(func(r *http.Request) (*http.Response, error) {
				data, err := io.ReadAll(r.Body)
				if err != nil {
					t.Fatal(err)
				}
				frame, err := wire.Decode(data, adoptedKey)
				if err != nil {
					t.Fatal(err)
				}
				var payload struct {
					Ports []struct {
						MACs []struct {
							MAC string `json:"mac"`
						} `json:"mac_table"`
					} `json:"port_table"`
				}
				if json.Unmarshal(frame.Payload, &payload) != nil || len(payload.Ports) != 52 || len(payload.Ports[0].MACs) != 1 || payload.Ports[0].MACs[0].MAC != logical {
					t.Fatal("ACK not associated with exact transmitted logical snapshot")
				}
				if tc.transport {
					return nil, errors.New("fixture transport failure")
				}
				if tc.status == 200 && tc.ack {
					return response(200, makeReply(t, [6]byte(data[8:14]), adoptedKey, true, tc.body)), nil
				}
				return response(tc.status, []byte(tc.body)), nil
			})
			_ = client.exchange(t.Context(), time.Now())
			if prepared != i+1 || finished != i+1 || accepted != tc.ack {
				t.Fatal("incorrect adopted acceptance and exact finish callback")
			}
		})
	}
}
