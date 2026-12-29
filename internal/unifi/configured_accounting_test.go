package unifi

import (
	"encoding/json"
	"net/netip"
	"slices"
	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
	"testing"
	"time"
)

func TestConfiguredAccountingPrivateProofDoesNotCreateOrdinaryClientIP(t *testing.T) {
	now := time.Now()
	b := telemetry.ConntrackBinding{MAC: "02:00:00:00:00:24", IP: netip.MustParseAddr("192.0.2.24"), Interface: "ether2", VLAN: 1, Evidence: telemetry.ConntrackConfigured}
	snap := telemetry.Snapshot{Freshness: telemetry.Fresh, ObservedAt: now, CompanionLAN: &[8]string{"ether2"}, LANAssociation: telemetry.LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")}, WiredClients: []telemetry.WiredClient{{MAC: b.MAC, Interface: b.Interface, VLAN: b.VLAN}}, ConfiguredAccountingBindings: []telemetry.ConntrackBinding{b}}
	rec := identity.Record{MAC: "02:00:00:00:00:01", Session: identity.Session{Adopted: true}}
	target := []telemetry.ConntrackTotal{{Binding: b, Upload: 10, Download: 40}}
	render := func(s telemetry.Snapshot, tots []telemetry.ConntrackTotal, want bool) {
		t.Helper()
		raw, count, ok, e := buildGatewayPayloadWithAccountingCount(rec, adoptedKey, []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}, now, now, func(time.Time) telemetry.Snapshot { return s }, "02:00:00:00:00:02", false, false, tots)
		if e != nil || ok != want || want && count != 1 || !want && count != 0 {
			t.Fatal("unexpected configured accounting result")
		}
		seen := 0
		for _, v := range decodePayload(t, raw)["port_table"].([]any) {
			row := v.(map[string]any)
			if a, ok := row["mac_table"].([]any); ok {
				if row["ifname"] != "eth5" || len(a) != 1 {
					t.Fatal("unexpected topology claim")
				}
				h := a[0].(map[string]any)
				if h["mac"] != b.MAC || h["ip"] != b.IP.String() || h["rx_bytes"] != json.Number("40") || h["tx_bytes"] != json.Number("10") {
					t.Fatal("wrong measured configured claim")
				}
				seen++
			}
		}
		if (seen == 1) != want {
			t.Fatal("unexpected emitted accounting table")
		}
	}
	render(snap, target, true)
	if snap.WiredClients[0].IPv4.IsValid() {
		t.Fatal("display IP changed")
	}
	for _, mutate := range []func(*telemetry.Snapshot){
		func(s *telemetry.Snapshot) { s.ConfiguredAccountingBindings = nil },
		func(s *telemetry.Snapshot) {
			s.ConfiguredAccountingBindings = append(s.ConfiguredAccountingBindings, b)
		},
		func(s *telemetry.Snapshot) {
			p := b
			p.MAC = "02:00:00:00:00:25"
			s.ConfiguredAccountingBindings = append(s.ConfiguredAccountingBindings, p)
		},
		func(s *telemetry.Snapshot) { s.WiredClients[0].IPv4 = netip.MustParseAddr("192.0.2.25") },
		func(s *telemetry.Snapshot) {
			s.WiredClients = append(s.WiredClients, telemetry.WiredClient{MAC: "02:00:00:00:00:25", IPv4: b.IP})
		},
		func(s *telemetry.Snapshot) { s.WiredClients = nil },
		func(s *telemetry.Snapshot) { s.Freshness = telemetry.Stale },
	} {
		copy := snap
		copy.WiredClients = slices.Clone(snap.WiredClients)
		copy.ConfiguredAccountingBindings = slices.Clone(snap.ConfiguredAccountingBindings)
		mutate(&copy)
		render(copy, target, false)
	}
	render(snap, []telemetry.ConntrackTotal{{Binding: b}}, false)
}
