package unifi

import (
	"encoding/json"
	"net/netip"
	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
	"testing"
	"time"
)

func TestGatewayObservedAccountingOnlyExactLogicalBinding(t *testing.T) {
	now := time.Now()
	b := telemetry.ConntrackBinding{MAC: "02:00:00:00:00:24", IP: netip.MustParseAddr("192.0.2.24"), Interface: "ether2", VLAN: 1}
	s := telemetry.Snapshot{Freshness: telemetry.Fresh, ObservedAt: now, CompanionLAN: &[8]string{"ether2"}, LANAssociation: telemetry.LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")}, WiredClients: []telemetry.WiredClient{{MAC: b.MAC, IPv4: b.IP, Interface: b.Interface, VLAN: b.VLAN}}}
	r := identity.Record{MAC: "02:00:00:00:00:01", Session: identity.Session{Adopted: true}}
	peer := "02:00:00:00:00:02"
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}
	render := func(s telemetry.Snapshot, p string, rows []telemetry.ConntrackTotal) map[string]any {
		raw, e := buildGatewayPayloadWithAccounting(r, adoptedKey, ports, now, now, func(time.Time) telemetry.Snapshot { return s }, p, false, false, rows)
		if e != nil {
			t.Fatal(e)
		}
		return decodePayload(t, raw)
	}
	get := func(fields map[string]any) []any {
		var out []any
		for _, v := range fields["port_table"].([]any) {
			row := v.(map[string]any)
			if table, ok := row["mac_table"].([]any); ok {
				if row["ifname"] != "eth5" || row["speed"] != nil || row["rx_bytes"] != nil {
					t.Fatal("invalid physical claim")
				}
				out = append(out, table...)
			}
		}
		return out
	}
	totals := []telemetry.ConntrackTotal{{Binding: b, Upload: 100, Download: 700}}
	rows := get(render(s, peer, totals))
	if len(rows) != 1 {
		t.Fatal("missing exact current accounting")
	}
	row := rows[0].(map[string]any)
	if row["tx_bytes"] != json.Number("100") || row["rx_bytes"] != json.Number("700") || row["ip"] != b.IP.String() {
		t.Fatal("wrong client direction")
	}
	if got := get(render(s, peer, []telemetry.ConntrackTotal{{Binding: b}})); len(got) != 1 || got[0].(map[string]any)["rx_bytes"] != json.Number("0") {
		t.Fatal("measured zero omitted")
	}
	if len(get(render(s, "", totals))) != 0 {
		t.Fatal("unpaired accounting")
	}
	stale := s
	stale.Freshness = telemetry.Stale
	if len(get(render(stale, peer, totals))) != 0 {
		t.Fatal("stale accounting")
	}
	invalid := s
	invalid.WiredClients = nil
	if len(get(render(invalid, peer, totals))) != 0 {
		t.Fatal("unbound accounting")
	}
	if len(get(render(s, peer, append(totals, totals...)))) != 0 {
		t.Fatal("duplicate binding emitted")
	}
}

func TestGatewayExplicitAccountingWithdrawal(t *testing.T) {
	now := time.Now()
	s := telemetry.Snapshot{Freshness: telemetry.Fresh, ObservedAt: now, CompanionLAN: &[8]string{"ether2"}, LANAssociation: telemetry.LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")}}
	r := identity.Record{MAC: "02:00:00:00:00:01", Session: identity.Session{Adopted: true}}
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}
	build := func(rows []telemetry.ConntrackTotal, want bool) {
		t.Helper()
		raw, count, table, e := buildGatewayPayloadWithAccountingCount(r, adoptedKey, ports, now, now, func(time.Time) telemetry.Snapshot { return s }, "02:00:00:00:00:02", false, false, rows)
		if e != nil || count != 0 || table != want {
			t.Fatalf("table=%t count=%d error=%v", table, count, e)
		}
		fields := decodePayload(t, raw)
		found := false
		for _, v := range fields["port_table"].([]any) {
			row := v.(map[string]any)
			if tbl, ok := row["mac_table"].([]any); ok {
				found = true
				if len(tbl) != 0 || row["ifname"] != "eth5" {
					t.Fatal("invalid withdrawal")
				}
			}
		}
		if found != want {
			t.Fatal("wrong wire withdrawal indication")
		}
	}
	build(nil, false)                         // unchanged when optional accounting is disabled
	build([]telemetry.ConntrackTotal{}, true) // explicit withdrawal when enabled
	s.Freshness = telemetry.Stale
	build([]telemetry.ConntrackTotal{}, false)
}
