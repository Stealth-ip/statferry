package unifi

import (
	"encoding/json"
	"net/netip"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestCompactLogicalLANAssociationNoPhysicalClaims(t *testing.T) {
	now := time.Unix(15000, 0)
	tracker, _ := telemetry.NewTracker(time.Minute)
	assoc := telemetry.LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")}
	tracker.Observe(telemetry.Sample{ObservedAt: now, LANAssociation: assoc, Interfaces: []telemetry.Interface{
		{Name: "wan", LinkState: telemetry.LinkUp, RXBytes: 123, TXBytes: 456, WANLease: netip.MustParsePrefix("198.51.100.2/24"), WANMedia: telemetry.PortMediaEthernet},
		// Bridge counter evidence must not leak into the virtual port.
		{Name: "bridge", LinkState: telemetry.LinkUp, RXBytes: 789, TXBytes: 987, LinkSpeedMbps: 1000, LinkDuplex: telemetry.DuplexFull},
	}})
	gateway := identity.Record{MAC: "02:00:00:00:00:01", Session: identity.Session{Adopted: true}}
	peer := "02:00:00:00:00:02"
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}, {Slot: 1, Role: "lan"}}
	render := func(at time.Time, p []config.Port, peer string, adopted bool) map[string]any {
		t.Helper()
		r := gateway
		r.Session.Adopted = adopted
		body, err := buildGatewayPayload(r, adoptedKey, p, now, at, tracker.Snapshot, peer, true, false)
		if err != nil {
			t.Fatal(err)
		}
		return decodePayload(t, body)
	}
	rowBy := func(payload map[string]any, table, field string, value any) map[string]any {
		t.Helper()
		rows, _ := payload[table].([]any)
		var found map[string]any
		for _, x := range rows {
			r := x.(map[string]any)
			if r[field] == value {
				if found != nil {
					t.Fatalf("duplicate %s row", table)
				}
				found = r
			}
		}
		return found
	}
	check := func(payload map[string]any, want bool) {
		t.Helper()
		if payload["ip"] != syntheticIP {
			t.Fatal("top-level adoption IP changed")
		}
		iface := rowBy(payload, "if_table", "name", "eth5")
		network := rowBy(payload, "network_table", "name", "eth5")
		conf := rowBy(payload, "config_port_table", "ifname", "eth5")
		port := rowBy(payload, "port_table", "port_idx", json.Number("6"))
		if want {
			if iface == nil || network == nil || conf == nil || port == nil {
				t.Fatalf("association incomplete")
			}
			if iface["ip"] != "192.0.2.1" || iface["netmask"] != "255.255.255.0" || network["address"] != "192.0.2.1/24" || conf["networkgroup"] != "LAN" || conf["type"] != "lan" || port["media"] != "SFP+" || port["is_uplink"] != false {
				t.Fatal("wrong logical LAN shape")
			}
			for _, row := range []map[string]any{iface, network, port} {
				if row["up"] != true || row["mac"] != gateway.MAC {
					t.Fatal("missing logical state/identity")
				}
				for _, k := range []string{"speed", "full_duplex", "l1up", "duplex", "autoneg", "mtu", "stats", "rx_bytes", "tx_bytes", "rx_bytes-r", "tx_bytes-r", "mac_table", "host_table"} {
					if _, ok := row[k]; ok {
						t.Fatalf("invented or unscoped field %s", k)
					}
				}
			}
		} else if iface != nil || network != nil || conf != nil {
			t.Fatal("association published without current paired evidence")
		}
	}
	valid := render(now, ports, peer, true)
	check(valid, true)
	wan := rowBy(valid, "if_table", "name", "eth4")
	if wan["rx_bytes"] != json.Number("123") || wan["ip"] != "198.51.100.2" {
		t.Fatal("WAN changed")
	}
	check(render(now, ports, "", true), false)
	check(render(now, ports, peer, false), false)
	check(render(now.Add(2*time.Minute), ports, peer, true), false)
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(time.Second)})
	check(render(now.Add(time.Second), ports, peer, true), false)
}
