package unifi

import (
	"bytes"
	"encoding/json"
	"log/slog"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestCompanionPortSpeedTraceIsRedactedAndBounded(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := identity.OpenCompanion(dir, controller)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	if err := state.SaveSession(identity.Session{Adopted: true, Mode: identity.GCM, Key: adoptedKey}); err != nil {
		t.Fatal(err)
	}
	tracker, err := telemetry.NewTracker(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	const source = "private-interface"
	const clientMAC = "02:00:00:00:00:27"
	client := NewCompanion(state, config.Companion{
		Ports: []config.LANPort{
			{Slot: 2, CounterSource: source},
			{Slot: 3, CounterSource: "absent-interface"},
		},
		WiredClients: &config.WiredClients{},
	}, tracker.Snapshot)
	client.http.Transport = fakeTransport(func(*http.Request) (*http.Response, error) {
		return response(http.StatusNoContent, nil), nil
	})
	now := time.Now()
	tracker.Observe(telemetry.Sample{
		ObservedAt:   now,
		Interfaces:   []telemetry.Interface{{Name: source, LinkState: telemetry.LinkUp, LinkSpeedMbps: 1000}},
		WiredClients: []telemetry.WiredClient{{MAC: clientMAC, Interface: source, VLAN: 1}},
	})
	exchange := func(at time.Time) {
		t.Helper()
		if err := client.exchange(t.Context(), at); err != nil {
			t.Fatal(err)
		}
	}
	exchange(now)
	if client.portSpeedTrace != nil {
		t.Fatal("port speed trace enabled by default")
	}
	var log bytes.Buffer
	logger := slog.New(slog.NewJSONHandler(&log, nil))
	client.EnablePortSpeedTrace(logger)
	if client.portSpeedTrace.remaining != 24 {
		t.Fatal("unexpected trace volume limit")
	}
	exchange(now)
	exchange(now.Add(2 * time.Second))
	for range 25 {
		exchange(now)
	}
	lines := strings.Split(strings.TrimSpace(log.String()), "\n")
	if len(lines) != 24 {
		t.Fatalf("got %d records, want 24", len(lines))
	}
	for _, private := range []string{source, clientMAC, state.Current().MAC, adoptedKey, controller, "mac_table", "x_authkey"} {
		if strings.Contains(log.String(), private) {
			t.Fatal("trace exposed private inform metadata")
		}
	}
	for index, want := range []struct {
		freshness string
		age       int
		speed     bool
	}{{"fresh", 0, true}, {"stale", 2000, false}} {
		var entry struct {
			Freshness string            `json:"source_freshness"`
			Age       int               `json:"source_age_ms"`
			Ports     []tracedPortSpeed `json:"ports"`
		}
		if err := json.Unmarshal([]byte(lines[index]), &entry); err != nil {
			t.Fatal(err)
		}
		if entry.Freshness != want.freshness || entry.Age != want.age || len(entry.Ports) != 2 {
			t.Fatalf("unexpected trace metadata: %+v", entry)
		}
		known, missing := entry.Ports[0], entry.Ports[1]
		if known.Slot != 2 || known.Channel != "companion" || known.SpeedPresent != want.speed ||
			(want.speed && (known.SpeedMbps == nil || *known.SpeedMbps != 1000)) ||
			(!want.speed && known.SpeedMbps != nil) ||
			missing.Slot != 3 || missing.Channel != "companion" || missing.SpeedPresent || missing.SpeedMbps != nil {
			t.Fatalf("unexpected trace fields: %+v", entry.Ports)
		}
	}

	log.Reset()
	client.EnablePortSpeedTrace(logger)
	exchange(client.portSpeedTrace.until)
	if log.Len() != 0 {
		t.Fatal("trace emitted a record at its deadline")
	}
}
