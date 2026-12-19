package topology

import (
	"net/netip"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

const (
	fixtureMAC  = "02:00:00:00:00:01"
	fixtureMAC2 = "02:00:00:00:00:02"
)

func TestMapCorroboratesExactBindingsAndKeepsMultipleIPv4Addresses(t *testing.T) {
	now := time.Unix(1000, 0)
	arp := arpRow(now, "192.0.2.10", fixtureMAC, "lan-test", "main")
	otherIP := arpRow(now, "192.0.2.11", fixtureMAC, "lan-test", "main")
	unmapped := arpRow(now, "192.0.2.12", fixtureMAC2, "vlan-test", "main")
	lease := leaseRow(now, "192.0.2.10", fixtureMAC)
	leaseOnly := leaseRow(now, "192.0.2.13", fixtureMAC)
	result := Map(telemetry.TopologyObservations{ClientObservations: telemetry.ClientObservations{
		DHCP: []telemetry.ClientObservation{lease, lease, leaseOnly},
		ARP:  []telemetry.ClientObservation{arp, arp, otherIP, unmapped},
	}}, []config.Port{{Slot: 4, CounterSource: "lan-test"}}, now, time.Minute)
	if !result.DHCPAvailable || !result.ARPAvailable || result.LLDPAvailable || len(result.Bindings) != 2 || len(result.Unscoped) != 2 {
		t.Fatalf("unexpected source availability or binding counts: %+v", result)
	}
	first, second := result.Bindings[0], result.Bindings[1]
	if first.IP != arp.IP || first.Slot != 4 || first.VRF != "main" || !first.Reachable || first.Ambiguous ||
		len(first.ARP) != 1 || len(first.DHCP) != 1 || first.DHCP[0].ClientObservation != lease {
		t.Errorf("exact lease correlation or duplicate collapse failed: %+v", first)
	}
	if second.IP != otherIP.IP || second.MAC != first.MAC || len(second.DHCP) != 0 || !second.Reachable {
		t.Errorf("separate IP collapsed or inherited the other IP's lease: %+v", second)
	}
	if result.Unscoped[0].ClientObservation != unmapped || result.Unscoped[1].ClientObservation != leaseOnly {
		t.Errorf("unmapped or lease-only evidence was unexpectedly assigned: %+v", result.Unscoped)
	}
}

func TestMapKeepsAmbiguousVRFsAndConflictingARPIndependent(t *testing.T) {
	now := time.Unix(1000, 0)
	first := arpRow(now, "192.0.2.10", fixtureMAC, "lan-test", "main")
	otherVRF := first
	otherVRF.VRF = "lab-vrf"
	conflictingOwner := arpRow(now, "192.0.2.11", fixtureMAC2, "lan-test", "main")
	alsoClaimsIP := arpRow(now, "192.0.2.11", fixtureMAC, "lan-test", "main")
	conflictingState := otherVRF
	conflictingState.State = telemetry.ClientUnconfirmed
	unknownVRF := arpRow(now, "192.0.2.12", fixtureMAC, "lan-test", "")
	knownVRF := unknownVRF
	knownVRF.VRF = "main"
	result := Map(telemetry.TopologyObservations{ClientObservations: telemetry.ClientObservations{
		DHCP: []telemetry.ClientObservation{
			leaseRow(now, "192.0.2.10", fixtureMAC), leaseRow(now, "192.0.2.11", fixtureMAC), leaseRow(now, "192.0.2.12", fixtureMAC),
		},
		ARP: []telemetry.ClientObservation{first, otherVRF, conflictingOwner, alsoClaimsIP, conflictingState, unknownVRF, knownVRF},
	}}, []config.Port{{Slot: 4, CounterSource: "lan-test"}}, now, time.Minute)
	if len(result.Bindings) != 5 || len(result.Unscoped) != 4 {
		t.Fatalf("ambiguous evidence was combined or lost: %+v", result)
	}
	for _, got := range result.Bindings {
		if len(got.DHCP) != 0 {
			t.Errorf("lease was given an unproven scope: %+v", got)
		}
	}
	if !result.Bindings[0].Reachable || result.Bindings[0].Ambiguous || !result.Bindings[4].Reachable {
		t.Errorf("independent ARP scopes were incorrectly invalidated: %+v", result.Bindings)
	}
	for _, got := range result.Bindings[1:4] {
		if !got.Ambiguous || got.Reachable {
			t.Errorf("conflicting evidence was treated as definitive: %+v", got)
		}
	}
}

func TestMapHandlesAgeAndAbsentDHCPWithoutReplacingEvidence(t *testing.T) {
	now := time.Unix(1000, 0)
	old := arpRow(now.Add(-time.Minute-time.Second), "192.0.2.10", fixtureMAC, "lan-test", "main")
	stale := arpRow(now, "192.0.2.11", fixtureMAC, "lan-test", "main")
	stale.State = telemetry.ClientStale
	future := arpRow(now.Add(time.Second), "192.0.2.12", fixtureMAC, "lan-test", "main")
	current := arpRow(now, "192.0.2.13", fixtureMAC, "lan-test", "main")
	ports := []config.Port{{Slot: 4, CounterSource: "lan-test"}}
	observations := telemetry.TopologyObservations{ClientObservations: telemetry.ClientObservations{
		ARP: []telemetry.ClientObservation{old, stale, future, current},
	}, LLDP: []telemetry.NeighborObservation{}}
	result := Map(observations, ports, now, time.Minute)
	if result.DHCPAvailable || !result.ARPAvailable || !result.LLDPAvailable || len(result.Bindings) != 4 {
		t.Fatalf("missing leases or empty LLDP obscured ARP: %+v", result)
	}
	for i, want := range []telemetry.Freshness{telemetry.Stale, telemetry.Stale, telemetry.Missing, telemetry.Fresh} {
		got := result.Bindings[i]
		if got.Reachable != (want == telemetry.Fresh) || got.ARP[0].Freshness != want {
			t.Errorf("want freshness %v, got %+v", want, got)
		}
	}
	lease := leaseRow(now, "192.0.2.13", fixtureMAC)
	lease.LeaseExpiresAt = now
	aged := leaseRow(now, "192.0.2.14", fixtureMAC)
	aged.LastSeenAge, aged.LastSeenKnown = 5*time.Minute, true
	observations.DHCP = []telemetry.ClientObservation{lease, aged}
	result = Map(observations, ports, now, time.Minute)
	if !result.DHCPAvailable || len(result.Unscoped) != 2 || len(result.Bindings[3].DHCP) != 0 || !result.Bindings[3].Reachable ||
		result.Unscoped[0].Freshness != telemetry.Stale || result.Unscoped[1].Freshness != telemetry.Stale {
		t.Errorf("expired or old leases displaced ARP or appeared current: %+v", result)
	}
}

func TestMapDoesNotTurnNeighborsIntoPhysicalLinksOrClients(t *testing.T) {
	now := time.Unix(1000, 0)
	newer := telemetry.NeighborObservation{MAC: fixtureMAC, ObservedAt: now.Add(-5 * time.Second), Interface: "lan-test", DiscoveryAge: 10 * time.Second, DiscoveryAgeKnown: true, LLDPOnly: true}
	otherPort := newer
	otherPort.Interface = "wan-test"
	mixed := newer
	mixed.MAC, mixed.LLDPOnly = fixtureMAC2, false
	oldMixed := mixed
	oldMixed.MAC, oldMixed.DiscoveryAge = "02:00:00:00:00:03", 57*time.Second
	unknownAge := newer
	unknownAge.MAC, unknownAge.DiscoveryAgeKnown = "02:00:00:00:00:04", false
	unmapped := newer
	unmapped.MAC, unmapped.Interface = "02:00:00:00:00:05", "lab-bridge,lan-test"
	result := Map(telemetry.TopologyObservations{
		ClientObservations: telemetry.ClientObservations{DHCP: []telemetry.ClientObservation{leaseRow(now, "192.0.2.10", fixtureMAC)}},
		LLDP:               []telemetry.NeighborObservation{newer, newer, otherPort, mixed, oldMixed, unknownAge, unmapped},
	}, []config.Port{{Slot: 4, CounterSource: "lan-test"}, {Slot: 5, CounterSource: "wan-test"}, {Slot: 1, CounterSource: "lab-bridge"}}, now, time.Minute)
	if !result.LLDPAvailable || result.ARPAvailable || len(result.Bindings) != 0 || len(result.Neighbors) != 6 || len(result.Unscoped) != 1 {
		t.Fatalf("neighbor evidence was lost or inferred into a client binding: %+v", result)
	}
	for i, want := range []struct {
		slot      int
		freshness telemetry.Freshness
		ambiguous bool
	}{
		{4, telemetry.Fresh, true}, {5, telemetry.Fresh, true}, {4, telemetry.Missing, false},
		{4, telemetry.Stale, false}, {4, telemetry.Missing, false}, {0, telemetry.Fresh, true},
	} {
		got := result.Neighbors[i]
		if got.Slot != want.slot || got.Freshness != want.freshness || got.Ambiguous != want.ambiguous {
			t.Errorf("neighbor %d mapped with unjustified scope or age: %+v", i, got)
		}
	}
}

func arpRow(observedAt time.Time, ip, mac, iface, vrf string) telemetry.ClientObservation {
	return telemetry.ClientObservation{Source: telemetry.ClientSourceARP, State: telemetry.ClientCurrent, ObservedAt: observedAt,
		IP: netip.MustParseAddr(ip), MAC: mac, Interface: iface, VRF: vrf}
}

func leaseRow(observedAt time.Time, ip, mac string) telemetry.ClientObservation {
	return telemetry.ClientObservation{Source: telemetry.ClientSourceDHCP, State: telemetry.ClientCurrent, ObservedAt: observedAt,
		IP: netip.MustParseAddr(ip), MAC: mac, DHCPServer: "lab-dhcp", LeaseExpiresAt: observedAt.Add(time.Minute)}
}
