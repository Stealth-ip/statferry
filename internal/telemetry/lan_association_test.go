package telemetry

import (
	"net/netip"
	"testing"
	"time"
)

func TestLANAssociationValidHostAndFreshness(t *testing.T) {
	for _, text := range []string{"192.0.2.0/24", "192.0.2.255/24", "192.0.2.1/32", "192.0.2.1/31", "0.0.0.0/24", "127.0.0.1/24", "224.0.0.1/24", "2001:db8::1/64"} {
		if (LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix(text)}).Valid() {
			t.Fatalf("accepted invalid LAN host %s", text)
		}
	}
	for _, text := range []string{"192.0.2.1/24", "10.20.0.1/16", "198.51.100.14/30"} {
		if !(LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix(text)}).Valid() {
			t.Fatalf("rejected LAN host %s", text)
		}
	}
	now := time.Unix(100, 0)
	tracker, _ := NewTracker(time.Minute)
	assoc := LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")}
	tracker.Observe(Sample{ObservedAt: now, LANAssociation: assoc})
	if tracker.Snapshot(now).LANAssociation != assoc {
		t.Fatal("missing current evidence")
	}
	if tracker.Snapshot(now.Add(time.Minute + time.Second)).LANAssociation.Valid() {
		t.Fatal("stale association")
	}
	tracker.Observe(Sample{ObservedAt: now.Add(time.Second)})
	if tracker.Snapshot(now.Add(time.Second)).LANAssociation.Valid() {
		t.Fatal("missing poll carried old association")
	}
	tracker.Observe(Sample{ObservedAt: now.Add(2 * time.Second), LANAssociation: assoc})
	tracker.Observe(Sample{ObservedAt: now.Add(time.Second), LANAssociation: assoc})
	if tracker.Snapshot(now.Add(2 * time.Second)).LANAssociation.Valid() {
		t.Fatal("nonmonotonic association accepted")
	}
}
