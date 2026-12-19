package routeros

import (
	"bufio"
	"errors"
	"io"
	"math"
	"net"
	"strconv"
	"testing"
)

const ethernetProjection = "=.proplist=name,default-name,running,disabled"

func TestInspectPortsReadsEightSeparatePhysicalInterfaces(t *testing.T) {
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		r := bufio.NewReader(conn)
		if !expect(t, r, "/login", "=name=monitor", "=password=fixture value  ") ||
			!replyWith(t, conn, "!done") || !expect(t, r, "/interface/ethernet/print", ethernetProjection) ||
			!replyWith(t, conn, "!re", "=name=uplink-test", "=default-name=sfp-sfpplus1", "=running=true") {
			return
		}
		for n := 1; n <= 7; n++ {
			suffix := strconv.Itoa(n)
			row := []string{"!re", "=name=lan-test" + suffix, "=default-name=ether" + suffix, "=running=true"}
			if n == 2 {
				row = append(row, "=disabled=true")
			}
			if n == 3 {
				row[3] = "=running=false"
			}
			if !replyWith(t, conn, row...) {
				return
			}
		}
		if !replyWith(t, conn, "!done") || !expect(t, r, "/interface/print", "=stats=", interfaceProjection) ||
			!replyWith(t, conn, "!re", "=name=bridge-test", "=rx-byte=999", "=tx-byte=999") ||
			!replyWith(t, conn, "!re", "=name=vlan-test", "=rx-byte=999", "=tx-byte=999") ||
			!replyWith(t, conn, "!re", "=name=uplink-test", "=rx-byte=18446744073709551615", "=tx-byte=18446744073709551614") {
			return
		}
		for n := 1; n <= 7; n++ {
			if n == 3 {
				continue // Link state remains available without a counter row.
			}
			suffix := strconv.Itoa(n)
			if !replyWith(t, conn, "!re", "=name=lan-test"+suffix, "=rx-byte="+suffix, "=tx-byte=0") {
				return
			}
		}
		if replyWith(t, conn, "!done") {
			if _, err := r.ReadByte(); !errors.Is(err, io.EOF) {
				t.Error("unexpected command after the two port projections")
			}
		}
	})
	got, err := collector.InspectPorts(t.Context())
	if err != nil || got.ObservedAt.IsZero() || len(got.Ports) != 8 {
		t.Fatalf("inventory size %d, timestamp %v, error %v", len(got.Ports), got.ObservedAt, err)
	}
	for i, row := range got.Ports[:7] {
		n := i + 1
		suffix := strconv.Itoa(n)
		if row.Name != "lan-test"+suffix || row.DefaultName != "ether"+suffix || row.IdentityAmbiguous {
			t.Errorf("invalid physical port identity at index %d: %+v", i, row)
		}
		if n == 3 {
			if row.LinkState != "down" || row.CounterStatus != "missing" || row.RXBytes != nil || row.TXBytes != nil {
				t.Errorf("missing counters lost link state: %+v", row)
			}
			continue
		}
		link := "up"
		if n == 2 {
			link = "disabled"
		}
		if row.LinkState != link || row.CounterStatus != "available" || row.RXBytes == nil || *row.RXBytes != uint64(n) || row.TXBytes == nil || *row.TXBytes != 0 {
			t.Errorf("invalid link or counters at index %d: %+v", i, row)
		}
	}
	last := got.Ports[7]
	if last.Name != "uplink-test" || last.DefaultName != "sfp-sfpplus1" || last.LinkState != "up" || last.CounterStatus != "available" ||
		last.RXBytes == nil || *last.RXBytes != math.MaxUint64 || last.TXBytes == nil || *last.TXBytes != math.MaxUint64-1 {
		t.Errorf("invalid SFP port or large counters: %+v", last)
	}
}

func TestInspectPortsPreservesIdentityAndCounterAmbiguity(t *testing.T) {
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		r := bufio.NewReader(conn)
		if !expect(t, r, "/login", "=name=monitor", "=password=fixture value  ") ||
			!replyWith(t, conn, "!done") || !expect(t, r, "/interface/ethernet/print", ethernetProjection) ||
			!replyWith(t, conn, "!re", "=name=a", "=default-name=ether1", "=running=true") ||
			!replyWith(t, conn, "!re", "=name=a", "=default-name=ether2", "=running=true") ||
			!replyWith(t, conn, "!re", "=name=b", "=default-name=ether2", "=running=true") ||
			!replyWith(t, conn, "!re", "=name=c", "=running=true") ||
			!replyWith(t, conn, "!done") || !expect(t, r, "/interface/print", "=stats=", interfaceProjection) ||
			!replyWith(t, conn, "!re", "=name=a", "=rx-byte=10", "=tx-byte=20") ||
			!replyWith(t, conn, "!re", "=name=b", "=rx-byte=30", "=tx-byte=40") ||
			!replyWith(t, conn, "!re", "=name=c", "=rx-byte=50", "=tx-byte=60") ||
			!replyWith(t, conn, "!re", "=name=c", "=rx-byte=malformed") {
			return
		}
		replyWith(t, conn, "!done")
	})
	got, err := collector.InspectPorts(t.Context())
	if err != nil || len(got.Ports) != 4 {
		t.Fatalf("unexpected inventory: %+v, %v", got, err)
	}
	for i, row := range got.Ports {
		if row.IdentityAmbiguous != (i < 3) || row.CounterStatus != "ambiguous" || row.RXBytes != nil || row.TXBytes != nil {
			t.Errorf("ambiguous values leaked at index %d: %+v", i, row)
		}
	}
	if port := got.Ports[3]; port.DefaultName != "" || port.LinkState != "up" {
		t.Errorf("missing factory name or duplicate counters altered independent link state: %+v", port)
	}
}

func TestInspectPortsPreservesInventoryWhenStatisticsAreUnavailable(t *testing.T) {
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		r := bufio.NewReader(conn)
		if !expect(t, r, "/login", "=name=monitor", "=password=fixture value  ") ||
			!replyWith(t, conn, "!done") || !expect(t, r, "/interface/ethernet/print", ethernetProjection) ||
			!replyWith(t, conn, "!re", "=name=a", "=default-name=ether1", "=running=true") ||
			!replyWith(t, conn, "!done") || !expect(t, r, "/interface/print", "=stats=", interfaceProjection) ||
			!replyWith(t, conn, "!re", "=name=a", "=rx-byte=10", "=tx-byte=20") ||
			!replyWith(t, conn, "!trap", "=message=fixture-private-reply") {
			return
		}
		replyWith(t, conn, "!done")
	})
	got, err := collector.InspectPorts(t.Context())
	if !errors.Is(err, errReject) || len(got.Ports) != 1 {
		t.Fatalf("expected available port identity and unavailable statistics, got %+v, %v", got, err)
	}
	if port := got.Ports[0]; port.LinkState != "up" || port.CounterStatus != "unavailable" || port.RXBytes != nil || port.TXBytes != nil {
		t.Errorf("unavailable counters presented as measurements: %+v", port)
	}
}
