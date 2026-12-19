package routeros

import (
	"bufio"
	"net"
	"slices"
	"testing"

	"statferry/internal/telemetry"
)

func TestWANMediaUsesActiveRouteAndPhysicalInventory(t *testing.T) {
	for _, tc := range []struct {
		name     string
		nextHops []string
		want     telemetry.PortMedia
	}{
		{"renamed SFP+", []string{"192.0.2.1%uplink-a"}, telemetry.PortMediaSFPPlus},
		{"copper route selected", []string{"192.0.2.1%uplink-b"}, telemetry.PortMediaEthernet},
		{"VLAN unresolved", []string{"192.0.2.1%vlan-wan"}, telemetry.PortMediaUnknown},
		{"PPPoE unresolved", []string{"pppoe-out"}, telemetry.PortMediaUnknown},
		{"ambiguous defaults", []string{"192.0.2.1%uplink-a", "192.0.2.1%uplink-b"}, telemetry.PortMediaUnknown},
		{"missing default", nil, telemetry.PortMediaUnknown},
		{"active port is not the mapped source", []string{"192.0.2.1%other"}, telemetry.PortMediaUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			c := fixtureCollector(t, true, func(conn net.Conn) {
				r := bufio.NewReader(conn)
				if !expect(t, r, "/login", "=name=monitor", "=password=fixture value  ") ||
					!replyWith(t, conn, "!done") ||
					!expect(t, r, "/ip/route/print", "?active=true", "?routing-table=main", "=.proplist=dst-address,active,routing-table,immediate-gw") {
					return
				}
				for _, hop := range tc.nextHops {
					if !replyWith(t, conn, "!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw="+hop) {
						return
					}
				}
				if !replyWith(t, conn, "!done") || tc.want == telemetry.PortMediaUnknown {
					return
				}
				name, id := "uplink-a", "*1"
				projection := "=.proplist=name,status,rate,full-duplex"
				if tc.want == telemetry.PortMediaEthernet {
					name, id = "uplink-b", "*2"
				} else {
					projection += ",sfp-module-present,sfp-rx-power,sfp-tx-power,sfp-temperature,sfp-vendor-name"
				}
				if expect(t, r, "/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled") &&
					replyWith(t, conn, "!re", "=.id=*1", "=name=uplink-a", "=default-name=sfp-sfpplus1", "=running=true") &&
					replyWith(t, conn, "!re", "=.id=*2", "=name=uplink-b", "=default-name=ether2", "=running=true") &&
					replyWith(t, conn, "!done") &&
					expect(t, r, "/interface/ethernet/monitor", "=numbers="+id, "=once=", projection) &&
					replyWith(t, conn, "!re", "=name="+name, "=status=link-ok", "=rate=1Gbps", "=full-duplex=true") {
					replyWith(t, conn, "!done")
				}
			})
			s, closeSession, err := c.openSession(t.Context())
			if err != nil {
				t.Fatal(err)
			}
			defer closeSession()
			interfaces := []telemetry.Interface{
				{Name: "uplink-a", LinkState: telemetry.LinkUp, RXBytes: 42, TXBytes: 23},
				{Name: "uplink-b", LinkState: telemetry.LinkUp, RXBytes: 42, TXBytes: 23},
			}
			source := directWANSource(s.activeRoutes())
			if !slices.Contains([]string{"uplink-a", "uplink-b"}, source) {
				source = ""
			}
			s.observePhysicalLinks(interfaces, nil, source, true, nil)
			want := [2]telemetry.PortMedia{}
			if tc.want == telemetry.PortMediaSFPPlus {
				want[0] = tc.want
			} else if tc.want == telemetry.PortMediaEthernet {
				want[1] = tc.want
			}
			for i, iface := range interfaces {
				var speed uint32
				var duplex telemetry.LinkDuplex
				if want[i] != telemetry.PortMediaUnknown {
					speed, duplex = 1000, telemetry.DuplexFull
				}
				if iface.WANMedia != want[i] || iface.LinkSpeedMbps != speed || iface.LinkDuplex != duplex ||
					iface.RXBytes != 42 || iface.TXBytes != 23 {
					t.Fatalf("unexpected interface observation: %+v", iface)
				}
			}
		})
	}
}
