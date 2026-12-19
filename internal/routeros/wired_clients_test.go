package routeros

import (
	"bufio"
	"net"
	"net/netip"
	"slices"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

const bridgeHostProjection = "=.proplist=bridge,on-interface,mac-address,vid,dynamic,local,disabled,invalid"

func TestWiredClientsRejectUnprovenObservations(t *testing.T) {
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		if !serveWiredClientRead(t, conn, "10") {
			return
		}
		for _, row := range []struct {
			port, suffix string
			extra        []string
		}{
			{"lan-a", "01", []string{"=vid=2"}},
			{"lan-a", "01", []string{"=vid=2"}},
			{"lan-a", "02", nil},
			{"lan-a", "03", []string{"=local=true"}},
			{"lan-a", "04", []string{"=invalid=true"}},
			{"lan-a", "05", []string{"=disabled=yes"}},
			{"lan-a", "06", []string{"=vid=4095"}},
			{"lan-b", "07", nil}, // Down.
			{"lan-a", "08", nil}, {"virtual", "08", nil},
			{"lan-a", "09", []string{"=vid=2"}}, {"lan-a", "09", []string{"=vid=3"}},
			{"lan-a", "0a", nil}, {"lan-b", "0a", nil},
			{"virtual", "0b", nil},
		} {
			if !replyWith(t, conn, append([]string{"!re", "=bridge=bridge-test", "=on-interface=" + row.port,
				"=mac-address=02:00:00:00:00:" + row.suffix, "=dynamic=true"}, row.extra...)...) {
				return
			}
		}
		if replyWith(t, conn, "!re", "=bridge=another-bridge", "=on-interface=lan-a", "=mac-address=02:00:00:00:00:0c", "=dynamic=true") &&
			replyWith(t, conn, "!re", "=bridge=bridge-test", "=on-interface=lan-a", "=mac-address=02:00:00:00:00:0d", "=dynamic=false") &&
			replyWith(t, conn, "!re", "=bridge=bridge-test", "=on-interface=lan-a", "=mac-address=01:00:00:00:00:0e", "=dynamic=true") {
			replyWith(t, conn, "!done")
		}
	})
	collector.wiredClients = config.WiredClients{Bridge: "bridge-test", UntaggedVLAN: 3}
	sample, err := collector.Poll(t.Context())
	want := []telemetry.WiredClient{{MAC: "02:00:00:00:00:01", Interface: "lan-a", VLAN: 2}, {MAC: "02:00:00:00:00:02", Interface: "lan-a", VLAN: 3}}
	if err != nil || !slices.Equal(sample.WiredClients, want) {
		t.Fatalf("learned observations = %+v, error %v", sample.WiredClients, err)
	}
}

func TestWiredClientReadErrorsPreserveRateBaseline(t *testing.T) {
	for _, failure := range []string{"rejection", "timeout"} {
		t.Run(failure, func(t *testing.T) {
			collector := fixtureCollector(t, true, func(conn net.Conn) {
				if !serveWiredClientRead(t, conn, "20") ||
					!replyWith(t, conn, "!re", "=bridge=bridge-test", "=on-interface=lan-a", "=mac-address=02:00:00:00:00:01", "=dynamic=true", "=vid=1") {
					return
				}
				if failure == "rejection" {
					replyWith(t, conn, "!trap")
					replyWith(t, conn, "!done")
					return
				}
				_, _ = conn.Read(make([]byte, 1))
			})
			collector.wiredClients = config.WiredClients{Bridge: "bridge-test"}
			collector.polling.Timeout = 300 * time.Millisecond
			sample, err := collector.Poll(t.Context())
			if err != nil || sample.ObservedAt.IsZero() || sample.Resources == nil || len(sample.WiredClients) != 0 {
				t.Fatalf("optional failure discarded normal telemetry or kept partial clients: %+v, error %v", sample, err)
			}
			tracker, err := telemetry.NewTracker(2 * time.Second)
			if err != nil {
				t.Fatal(err)
			}
			tracker.Observe(telemetry.Sample{ObservedAt: sample.ObservedAt.Add(-time.Second), Interfaces: []telemetry.Interface{{Name: "lan-a", RXBytes: 10, TXBytes: 10}}})
			tracker.Observe(sample)
			stats, ok := tracker.Snapshot(sample.ObservedAt).Interface("lan-a")
			if !ok || !stats.HasRates || stats.RXBytesPerSecond != 10 || stats.TXBytesPerSecond != 10 {
				t.Fatalf("client read failure interrupted counter rates: %+v", stats)
			}
		})
	}
}

func serveWiredClientRead(t *testing.T, conn net.Conn, counter string) bool {
	t.Helper()
	reader := bufio.NewReader(conn)
	return expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") && replyWith(t, conn, "!done") &&
		expect(t, reader, "/system/resource/print", resourceProjection) &&
		replyWith(t, conn, "!re", "=cpu-load=1", "=total-memory=4", "=free-memory=2", "=uptime=5m") && replyWith(t, conn, "!done") &&
		expect(t, reader, "/interface/print", "=stats=", interfaceProjection) &&
		replyWith(t, conn, "!re", "=name=lan-a", "=running=true", "=rx-byte="+counter, "=tx-byte="+counter) && replyWith(t, conn, "!done") &&
		expect(t, reader, "/interface/ethernet/print", ethernetProjection) &&
		replyWith(t, conn, "!re", "=name=lan-a", "=default-name=ether2", "=running=true") &&
		replyWith(t, conn, "!re", "=name=lan-b", "=default-name=ether3", "=running=false") && replyWith(t, conn, "!done") &&
		expect(t, reader, "/interface/bridge/host/print", bridgeHostProjection)
}

func TestBridgeHostUntaggedVLAN(t *testing.T) {
	for _, vid := range []string{"", "0"} {
		for _, fallback := range []int{0, 20} {
			if got := bridgeHostVLAN(vid, fallback); got != fallback {
				t.Errorf("vid %q with untagged VLAN %d: got %d", vid, fallback, got)
			}
		}
	}
	for _, vid := range []string{"invalid", "4095"} {
		if got := bridgeHostVLAN(vid, 20); got != 0 {
			t.Errorf("invalid vid %q used VLAN %d", vid, got)
		}
	}
}

func TestEnrichWiredIPv4RequiresMatchingScope(t *testing.T) {
	settings := config.WiredClients{Bridge: "bridge-test", UntaggedVLAN: 10}
	for _, tc := range []struct {
		name, bridge, vrf string
		vlan              int
	}{
		{"other bridge", "bridge-other", "main", 10},
		{"other VRF", "bridge-test", "other", 10},
		{"unknown VRF", "bridge-test", "", 10},
		{"other VLAN", "bridge-test", "main", 20},
	} {
		t.Run(tc.name, func(t *testing.T) {
			original := telemetry.WiredClient{MAC: "02:00:00:00:00:24", Interface: "lan-test", VLAN: tc.vlan}
			clients := []telemetry.WiredClient{original}
			arp := []telemetry.ClientObservation{{
				MAC: original.MAC, IP: netip.MustParseAddr("192.0.2.8"),
				Source: telemetry.ClientSourceARP, State: telemetry.ClientCurrent, Interface: tc.bridge, VRF: tc.vrf,
			}}
			enrichWiredIPv4(clients, arp, nil, settings)
			if clients[0] != original {
				t.Fatalf("unrelated ARP changed the wired row: %+v", clients[0])
			}
		})
	}
}
