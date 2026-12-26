package routeros

import (
	"cmp"
	"encoding/binary"
	"net/netip"
	"slices"

	"statferry/internal/telemetry"
)

func (c *Collector) routedLAN(resolved *[8]string, physical map[string]bool, names map[string]int, routes []activeRoute) map[string]bool {
	if c.bridgeClientEvidenceOnly || (c.companion == nil && !c.switchOnly) || len(physical) == 0 ||
		(c.switchOnly && c.autoMapping.switchUplink != "") {
		return nil
	}
	var slots [10]string
	if c.switchOnly {
		slots = c.autoMapping.switchSlots
	} else if resolved != nil {
		copy(slots[:8], resolved[:])
	} else {
		for _, port := range c.companion.ports {
			slots[port.Slot-1] = port.CounterSource
		}
	}
	slotCount := make(map[string]int)
	for _, port := range slots {
		slotCount[port]++
	}
	lan := make(map[string]bool)
	for port, count := range slotCount {
		if count == 1 && physical[port] && names[port] == 1 {
			lan[port] = true
		}
	}
	if c.switchOnly {
		for name := range c.autoMapping.wanPath {
			delete(lan, name)
		}
	} else {
		for _, port := range c.companion.gateway {
			delete(lan, port.CounterSource)
		}
	}
	for _, route := range routes {
		if route.prefix.Bits() == 0 {
			delete(lan, routeInterface(route.immediateGateway))
		}
	}
	return lan
}

func (s session) activeRoutedClients(arp []telemetry.ClientObservation, lan, bridgeMAC map[string]bool) []telemetry.WiredClient {
	bindings := make(map[string]telemetry.ClientObservation)
	owners := make(map[netip.Addr]string)
	conflictingMAC := make(map[string]bool)
	conflictingIP := make(map[netip.Addr]bool)
	for _, row := range arp {
		if row.VRF != "main" {
			continue
		}
		if prior, ok := bindings[row.MAC]; ok {
			if prior.IP != row.IP || prior.Interface != row.Interface || prior.State != row.State {
				conflictingMAC[row.MAC] = true
			}
		}
		if mac, ok := owners[row.IP]; ok && mac != row.MAC {
			conflictingIP[row.IP] = true
		}
		bindings[row.MAC], owners[row.IP] = row, row.MAC
	}

	var candidates []telemetry.ClientObservation
	for mac, row := range bindings {
		if row.State == telemetry.ClientCurrent && lan[row.Interface] &&
			!bridgeMAC[mac] && !conflictingMAC[mac] && !conflictingIP[row.IP] {
			candidates = append(candidates, row)
		}
	}
	if len(candidates) == 0 {
		return nil
	}
	if writeSentence(s.conn, "/ip/address/print", "=.proplist=address,interface,actual-interface,disabled,invalid") != nil {
		return nil
	}
	subnets := make(map[string][]netip.Prefix)
	if err := s.readRows(func(fields map[string]string) {
		port := fields["actual-interface"]
		if !lan[port] || port != fields["interface"] ||
			!flagUnset(fields["disabled"]) || !flagUnset(fields["invalid"]) {
			return
		}
		prefix, err := netip.ParsePrefix(fields["address"])
		if err == nil && prefix.Addr().Is4() {
			subnets[port] = append(subnets[port], prefix)
		}
	}); err != nil {
		return nil
	}
	var clients []telemetry.WiredClient
	for _, row := range candidates {
		if routedHost(subnets[row.Interface], row.IP) {
			clients = append(clients, telemetry.WiredClient{MAC: row.MAC, Interface: row.Interface, IPv4: row.IP})
		}
	}
	slices.SortFunc(clients, func(a, b telemetry.WiredClient) int { return cmp.Compare(a.MAC, b.MAC) })
	return clients
}
func routedHost(subnets []netip.Prefix, ip netip.Addr) bool {
	match := false
	for _, prefix := range subnets {
		if ip == prefix.Addr() {
			return false
		}
		if !prefix.Contains(ip) {
			continue
		}
		mask := uint32(0xffffffff) >> prefix.Bits()
		addr := ip.As4()
		host := binary.BigEndian.Uint32(addr[:]) & mask
		if prefix.Bits() < 31 && (host == 0 || host == mask) {
			return false
		}
		match = true
	}
	return match
}
