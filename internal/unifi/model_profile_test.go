package unifi

import (
	"errors"
	"net/http"
	"os"
	"path/filepath"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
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
