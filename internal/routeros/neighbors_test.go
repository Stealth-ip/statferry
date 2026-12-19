package routeros

import (
	"bufio"
	"errors"
	"io"
	"net"
	"testing"
	"time"
)

const neighborProjection = "=.proplist=interface,mac-address,age,discovered-by"

func TestPollTopologyReadsOnlyProjectedDiscoverySummary(t *testing.T) {
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if !expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") ||
			!replyWith(t, conn, "!done") || !expect(t, reader, "/ip/dhcp-server/lease/print", dhcpClientProjection) ||
			!replyWith(t, conn, "!trap", "=message=fixture-private-detail") || !replyWith(t, conn, "!done") ||
			!expect(t, reader, "/ip/arp/print", arpClientProjection) || !replyWith(t, conn, "!done") ||
			!expect(t, reader, "/ip/neighbor/print", neighborProjection) {
			return
		}
		lldp := []string{"!re", "=interface=lab-lan", "=mac-address=02:00:00:00:00:AA", "=age=3s", "=discovered-by=lldp"}
		if !replyWith(t, conn, lldp...) || !replyWith(t, conn, lldp...) ||
			!replyWith(t, conn, "!re", "=interface=lab-bridge,lab-member", "=mac-address=02:00:00:00:00:0b", "=age=5s", "=discovered-by=cdp,lldp,mndp") ||
			!replyWith(t, conn, "!re", "=interface=lab-lan", "=mac-address=02:00:00:00:00:0c", "=age=never", "=discovered-by=lldp") ||
			!replyWith(t, conn, "!re", "=interface=lab-lan", "=mac-address=02:00:00:00:00:0d", "=age=2s", "=discovered-by=cdp,mndp") ||
			!replyWith(t, conn, "!re", "=interface=lab-lan", "=mac-address=ff:ff:ff:ff:ff:ff", "=discovered-by=lldp") ||
			!replyWith(t, conn, "!done") {
			return
		}
		if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
			t.Error("unexpected traffic after topology allowlist")
		}
	})
	before := time.Now()
	got, err := collector.PollTopology(t.Context())
	if !errors.Is(err, errReject) || got.DHCP != nil || got.ARP == nil || len(got.ARP) != 0 || len(got.LLDP) != 3 {
		t.Fatalf("unexpected result after partial source rejection: %+v, %v", got, err)
	}
	first, mixed, unknown := got.LLDP[0], got.LLDP[1], got.LLDP[2]
	if first.Interface != "lab-lan" || first.MAC != "02:00:00:00:00:aa" || !first.LLDPOnly ||
		!first.DiscoveryAgeKnown || first.DiscoveryAge != 3*time.Second || first.ObservedAt.Before(before) || first.ObservedAt.After(time.Now()) {
		t.Errorf("unexpected LLDP evidence: %+v", first)
	}
	if mixed.Interface != "lab-bridge,lab-member" || mixed.LLDPOnly || !mixed.DiscoveryAgeKnown || mixed.DiscoveryAge != 5*time.Second {
		t.Errorf("mixed observation lost age provenance or interfaces: %+v", mixed)
	}
	if !unknown.LLDPOnly || unknown.DiscoveryAgeKnown {
		t.Errorf("unknown age changed into a measurement: %+v", unknown)
	}
}

func TestPollTopologyDistinguishesEmptyAndUnavailableLLDP(t *testing.T) {
	cases := []struct {
		name string
		row  []string
		err  error
	}{
		{name: "empty", row: []string{"!empty"}},
		{name: "other protocol", row: []string{"!re", "=mac-address=02:00:00:00:00:01", "=discovered-by=mndp"}},
		{name: "unsupported protocol field", row: []string{"!re", "=mac-address=02:00:00:00:00:01"}, err: errReply},
		{name: "query rejected", row: []string{"!trap", "=message=fixture-private-detail"}, err: errReject},
		{name: "connection closed", err: errReply},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			collector := fixtureCollector(t, true, func(conn net.Conn) {
				reader := bufio.NewReader(conn)
				if expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") &&
					replyWith(t, conn, "!done") && expect(t, reader, "/ip/dhcp-server/lease/print", dhcpClientProjection) &&
					replyWith(t, conn, "!done") && expect(t, reader, "/ip/arp/print", arpClientProjection) &&
					replyWith(t, conn, "!re", "=address=192.0.2.10", "=mac-address=02:00:00:00:00:01", "=status=reachable") &&
					replyWith(t, conn, "!done") && expect(t, reader, "/ip/neighbor/print", neighborProjection) &&
					tc.row != nil && replyWith(t, conn, tc.row...) {
					replyWith(t, conn, "!done")
				}
			})
			got, err := collector.PollTopology(t.Context())
			if !errors.Is(err, tc.err) || (got.LLDP == nil) != (tc.err != nil) || len(got.LLDP) != 0 || got.DHCP == nil || len(got.ARP) != 1 {
				t.Fatalf("did not preserve successful sources and LLDP availability: %+v, %v", got, err)
			}
		})
	}
}
