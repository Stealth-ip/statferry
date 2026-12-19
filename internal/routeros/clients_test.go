package routeros

import (
	"bufio"
	"errors"
	"io"
	"net"
	"net/netip"
	"testing"
	"time"

	"statferry/internal/telemetry"
)

const (
	dhcpClientProjection = "=.proplist=address,mac-address,server,status,last-seen,expires-after,active-address,active-mac-address,active-server,disabled,block-access"
	arpClientProjection  = "=.proplist=address,mac-address,interface,vrf,status,complete,disabled,invalid,published"
)

func TestPollClientsProjectsAndPreservesSourceObservations(t *testing.T) {
	const mac = "02:00:00:00:00:01"
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		lease := []string{"!re", "=status=bound", "=address=pool-fixture", "=mac-address=02:00:00:00:00:02",
			"=active-address=192.0.2.10", "=active-mac-address=" + mac, "=active-server=lab-dhcp",
			"=last-seen=0s", "=expires-after=5m"}
		if !expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") ||
			!replyWith(t, conn, "!done") || !expect(t, reader, "/ip/dhcp-server/lease/print", dhcpClientProjection) ||
			!replyWith(t, conn, lease...) || !replyWith(t, conn, lease...) ||
			!replyWith(t, conn, "!re", "=status=bound", "=address=192.0.2.11", "=mac-address="+mac, "=last-seen=never", "=expires-after=0s") ||
			!replyWith(t, conn, "!re", "=status=waiting", "=address=192.0.2.12", "=mac-address="+mac) ||
			!replyWith(t, conn, "!re", "=status=bound", "=active-address=192.0.2.13", "=address=192.0.2.14", "=mac-address="+mac) ||
			!replyWith(t, conn, "!done") || !expect(t, reader, "/ip/arp/print", arpClientProjection) ||
			!replyWith(t, conn, "!re", "=address=192.0.2.10", "=mac-address="+mac, "=interface=lan-test", "=vrf=main", "=status=stale", "=complete=true") ||
			!replyWith(t, conn, "!re", "=address=192.0.2.10", "=mac-address="+mac, "=interface=lan-test", "=vrf=other", "=status=reachable") ||
			!replyWith(t, conn, "!re", "=address=192.0.2.20", "=mac-address="+mac, "=status=permanent") ||
			!replyWith(t, conn, "!re", "=address=192.0.2.21", "=mac-address="+mac, "=status=reachable", "=published=true") ||
			!replyWith(t, conn, "!re", "=address=192.0.2.22", "=mac-address="+mac, "=status=incomplete") ||
			!replyWith(t, conn, "!re", "=address=192.0.2.23", "=mac-address=ff:ff:ff:ff:ff:ff", "=status=reachable") ||
			!replyWith(t, conn, "!done") {
			return
		}
		if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
			t.Errorf("unexpected traffic after client allowlist: %v", err)
		}
	})

	before := time.Now()
	observations, err := collector.PollClients(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if len(observations.DHCP) != 2 || len(observations.ARP) != 3 {
		t.Fatalf("unexpected DHCP/ARP row counts: %d/%d", len(observations.DHCP), len(observations.ARP))
	}
	first, second := observations.DHCP[0], observations.DHCP[1]
	if first.IP != netip.MustParseAddr("192.0.2.10") || first.MAC != mac || first.Source != telemetry.ClientSourceDHCP ||
		first.State != telemetry.ClientCurrent || first.DHCPServer != "lab-dhcp" || !first.LastSeenKnown || first.LastSeenAge != 0 ||
		first.ObservedAt.Before(before) || first.ObservedAt.After(time.Now()) || first.LeaseExpiresAt.Sub(first.ObservedAt) != 5*time.Minute {
		t.Errorf("unexpected bound lease: %+v", first)
	}
	if second.IP != netip.MustParseAddr("192.0.2.11") || second.MAC != mac || second.State != telemetry.ClientStale ||
		second.LastSeenKnown || !second.LeaseExpiresAt.Equal(second.ObservedAt) {
		t.Errorf("unexpected second lease: %+v", second)
	}
	stale, reachable, permanent := observations.ARP[0], observations.ARP[1], observations.ARP[2]
	if stale.Source != telemetry.ClientSourceARP || stale.IP != first.IP || stale.MAC != mac || stale.Interface != "lan-test" || stale.VRF != "main" ||
		stale.ObservedAt.Before(first.ObservedAt) || stale.State != telemetry.ClientStale || stale.LastSeenKnown || !stale.LeaseExpiresAt.IsZero() {
		t.Errorf("unexpected stale ARP row: %+v", stale)
	}
	if reachable.IP != stale.IP || reachable.VRF != "other" || reachable.State != telemetry.ClientCurrent || permanent.State != telemetry.ClientUnconfirmed {
		t.Errorf("ARP scope or reachability conflated: %+v, %+v", reachable, permanent)
	}
}

func TestPollClientsWithoutDHCP(t *testing.T) {
	for _, rejectDHCP := range []bool{false, true} {
		name := "empty"
		if rejectDHCP {
			name = "rejected"
		}
		t.Run(name, func(t *testing.T) {
			collector := fixtureCollector(t, true, func(conn net.Conn) {
				reader := bufio.NewReader(conn)
				if !expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") ||
					!replyWith(t, conn, "!done") || !expect(t, reader, "/ip/dhcp-server/lease/print", dhcpClientProjection) {
					return
				}
				if rejectDHCP {
					if !replyWith(t, conn, "!trap", "=message=fixture-private-detail") {
						return
					}
				} else if !replyWith(t, conn, "!empty") {
					return
				}
				if replyWith(t, conn, "!done") && expect(t, reader, "/ip/arp/print", arpClientProjection) &&
					replyWith(t, conn, "!re", "=address=192.0.2.30", "=mac-address=02:00:00:00:00:03", "=status=reachable") {
					replyWith(t, conn, "!done")
				}
			})
			got, err := collector.PollClients(t.Context())
			if len(got.DHCP) != 0 || len(got.ARP) != 1 || (got.DHCP == nil) != rejectDHCP {
				t.Errorf("did not preserve ARP with empty or unavailable DHCP: %+v", got)
			}
			if rejectDHCP {
				if !errors.Is(err, errReject) {
					t.Errorf("want redacted query rejection, got %v", err)
				}
			} else if err != nil {
				t.Errorf("unexpected empty DHCP error: %v", err)
			}
		})
	}
}

func TestPollClientsPreservesDHCPAfterARPRejection(t *testing.T) {
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") &&
			replyWith(t, conn, "!done") && expect(t, reader, "/ip/dhcp-server/lease/print", dhcpClientProjection) &&
			replyWith(t, conn, "!re", "=status=bound", "=address=192.0.2.30", "=mac-address=02:00:00:00:00:03", "=last-seen=2m3s") &&
			replyWith(t, conn, "!done") && expect(t, reader, "/ip/arp/print", arpClientProjection) &&
			replyWith(t, conn, "!trap", "=message=fixture-private-detail") {
			replyWith(t, conn, "!done")
		}
	})
	got, err := collector.PollClients(t.Context())
	if !errors.Is(err, errReject) || len(got.DHCP) != 1 || got.ARP != nil {
		t.Fatalf("want successful DHCP with redacted ARP rejection, got %+v, %v", got, err)
	}
	lease := got.DHCP[0]
	if !lease.LastSeenKnown || lease.LastSeenAge != 2*time.Minute+3*time.Second || !lease.LeaseExpiresAt.IsZero() {
		t.Errorf("unexpected source time: %+v", lease)
	}
}
