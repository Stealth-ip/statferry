// Package topology maps local evidence to explicitly configured interface slots.
package topology

import (
	"net/netip"
	"strings"
	"time"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

type View struct {
	DHCPAvailable bool
	ARPAvailable  bool
	LLDPAvailable bool
	Bindings      []Binding
	Unscoped      []ClientEvidence
	Neighbors     []Neighbor
}

// Binding is an IPv4 address observation scoped to an explicit interface and
// VRF. The same MAC can occur at multiple IPs and in separate scopes.
type Binding struct {
	MAC       string
	IP        netip.Addr
	Interface string
	VRF       string
	Slot      int
	ARP       []ClientEvidence
	DHCP      []ClientEvidence
	Ambiguous bool
	Reachable bool
}

type ClientEvidence struct {
	telemetry.ClientObservation
	Freshness telemetry.Freshness
}

// Neighbor records a discovery observation. Slot zero signifies unresolved
// scope. The slot is an accounting mapping and does not assert a physical link.
type Neighbor struct {
	telemetry.NeighborObservation
	Slot      int
	Freshness telemetry.Freshness
	Ambiguous bool
}

type address struct {
	mac string
	ip  netip.Addr
}

type scopedIP struct {
	iface string
	vrf   string
	ip    netip.Addr
}

type bindingKey struct {
	scopedIP
	mac string
}

// Map uses the startup-validated port mappings and a caller-selected age
// budget. A lease can corroborate one unambiguous, current ARP binding for
// the exact MAC and IP. LLDP has no VRF in this source, so it is independent
// of the scoped bindings. The view retains evidence that lacks scope.
func Map(observations telemetry.TopologyObservations, ports []config.Port, now time.Time, maxAge time.Duration) View {
	slots := make(map[string]int, len(ports))
	for _, port := range ports {
		slots[port.CounterSource] = port.Slot
	}
	result := View{
		DHCPAvailable: observations.DHCP != nil,
		ARPAvailable:  observations.ARP != nil,
		LLDPAvailable: observations.LLDP != nil,
	}
	mapBindings(&result, observations.ClientObservations, slots, now, maxAge)
	result.Neighbors = mapNeighbors(observations.LLDP, slots, now, maxAge)
	return result
}

func mapBindings(result *View, observations telemetry.ClientObservations, slots map[string]int, now time.Time, maxAge time.Duration) {
	indices := make(map[bindingKey]int)
	owners := make(map[scopedIP]int)
	candidates := make(map[address]int)
	seen := make(map[telemetry.ClientObservation]struct{})
	for _, row := range observations.ARP {
		if !acceptClient(row, telemetry.ClientSourceARP, seen) {
			continue
		}
		evidence := clientEvidence(row, now, maxAge)
		pair := address{mac: row.MAC, ip: row.IP}
		slot := slots[row.Interface]
		if slot == 0 || row.VRF == "" {
			result.Unscoped = append(result.Unscoped, evidence)
			candidates[pair] = -1
			continue
		}
		key := bindingKey{scopedIP: scopedIP{iface: row.Interface, vrf: row.VRF, ip: row.IP}, mac: row.MAC}
		index, exists := indices[key]
		if !exists {
			index = len(result.Bindings)
			indices[key] = index
			if _, exists := candidates[pair]; exists {
				candidates[pair] = -1
			} else {
				candidates[pair] = index
			}
			binding := Binding{MAC: row.MAC, IP: row.IP, Interface: row.Interface, VRF: row.VRF, Slot: slot}
			if owner, exists := owners[key.scopedIP]; exists {
				result.Bindings[owner].Ambiguous = true
				binding.Ambiguous = true
			} else {
				owners[key.scopedIP] = index
			}
			result.Bindings = append(result.Bindings, binding)
		}
		binding := &result.Bindings[index]
		if len(binding.ARP) > 0 && (binding.ARP[0].State != row.State || binding.ARP[0].Freshness != evidence.Freshness) {
			binding.Ambiguous = true
		}
		binding.ARP = append(binding.ARP, evidence)
	}
	for i := range result.Bindings {
		binding := &result.Bindings[i]
		arp := binding.ARP[0]
		binding.Reachable = !binding.Ambiguous && arp.State == telemetry.ClientCurrent && arp.Freshness == telemetry.Fresh
	}
	mapLeases(result, observations.DHCP, candidates, seen, now, maxAge)
}

func mapLeases(result *View, observations []telemetry.ClientObservation, candidates map[address]int, seen map[telemetry.ClientObservation]struct{}, now time.Time, maxAge time.Duration) {
	counts := make(map[address]int)
	leases := make([]ClientEvidence, 0, len(observations))
	for _, row := range observations {
		if !acceptClient(row, telemetry.ClientSourceDHCP, seen) {
			continue
		}
		counts[address{mac: row.MAC, ip: row.IP}]++
		leases = append(leases, clientEvidence(row, now, maxAge))
	}
	for _, lease := range leases {
		pair := address{mac: lease.MAC, ip: lease.IP}
		index, found := candidates[pair]
		if found && index >= 0 && counts[pair] == 1 && lease.State == telemetry.ClientCurrent && lease.Freshness == telemetry.Fresh && result.Bindings[index].Reachable {
			result.Bindings[index].DHCP = append(result.Bindings[index].DHCP, lease)
			continue
		}
		result.Unscoped = append(result.Unscoped, lease)
	}
}

func acceptClient(row telemetry.ClientObservation, source telemetry.ClientSource, seen map[telemetry.ClientObservation]struct{}) bool {
	if row.Source != source || row.MAC == "" || !row.IP.Is4() {
		return false
	}
	if _, duplicate := seen[row]; duplicate {
		return false
	}
	seen[row] = struct{}{}
	return true
}

func clientEvidence(row telemetry.ClientObservation, now time.Time, maxAge time.Duration) ClientEvidence {
	freshness := observationFreshness(row.ObservedAt, row.LastSeenAge, row.LastSeenKnown, now, maxAge)
	if freshness != telemetry.Missing && (row.State == telemetry.ClientStale ||
		!row.LeaseExpiresAt.IsZero() && !now.Before(row.LeaseExpiresAt)) {
		freshness = telemetry.Stale
	}
	return ClientEvidence{ClientObservation: row, Freshness: freshness}
}

func mapNeighbors(observations []telemetry.NeighborObservation, slots map[string]int, now time.Time, maxAge time.Duration) []Neighbor {
	var neighbors []Neighbor
	seen := make(map[telemetry.NeighborObservation]struct{})
	counts := make(map[string]int)
	for _, row := range observations {
		if _, duplicate := seen[row]; duplicate || row.MAC == "" {
			continue
		}
		seen[row] = struct{}{}
		counts[row.MAC]++
		neighbor := Neighbor{NeighborObservation: row}
		if !strings.Contains(row.Interface, ",") {
			neighbor.Slot = slots[row.Interface]
		}
		neighbor.Freshness = observationFreshness(row.ObservedAt, row.DiscoveryAge, row.DiscoveryAgeKnown, now, maxAge)
		if neighbor.Freshness == telemetry.Fresh && (!row.LLDPOnly || !row.DiscoveryAgeKnown) {
			neighbor.Freshness = telemetry.Missing
		}
		neighbors = append(neighbors, neighbor)
	}
	for i := range neighbors {
		neighbor := &neighbors[i]
		neighbor.Ambiguous = counts[neighbor.MAC] > 1 || strings.Contains(neighbor.Interface, ",")
	}
	return neighbors
}

func observationFreshness(observedAt time.Time, sourceAge time.Duration, ageKnown bool, now time.Time, maxAge time.Duration) telemetry.Freshness {
	if observedAt.IsZero() || now.Before(observedAt) || maxAge <= 0 || ageKnown && sourceAge < 0 {
		return telemetry.Missing
	}
	elapsed := now.Sub(observedAt)
	if elapsed > maxAge || ageKnown && sourceAge > maxAge-elapsed {
		return telemetry.Stale
	}
	return telemetry.Fresh
}
