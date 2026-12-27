package routeros

import (
	"net/netip"

	"statferry/internal/telemetry"
)

// readLANAssociation uses an already verified current compact auto mapping.
// A running bridge, exactly one enabled directly assigned host prefix and a
// unique active directly connected main-table route must agree. No DHCP, ARP
// or client inventory is needed, and a rejected read never creates evidence.
func (s session) readLANAssociation(bridge string, interfaces []telemetry.Interface, names map[string]int, routes []activeRoute) telemetry.LANAssociation {
	if !validInterfaceName(bridge) || names[bridge] != 1 {
		return telemetry.LANAssociation{}
	}
	running := false
	for _, iface := range interfaces {
		if iface.Name == bridge {
			running = iface.LinkState == telemetry.LinkUp
		}
	}
	if !running {
		return telemetry.LANAssociation{}
	}
	association := s.readLANHostPrefix(bridge)
	if !association.Valid() {
		return telemetry.LANAssociation{}
	}
	// The active main route for this exact prefix must name the bridge
	// directly (a routed next hop with %bridge is not a connected route).
	matches, connected := 0, false
	for _, route := range routes {
		if route.prefix.Masked() == association.IPv4.Masked() {
			matches++
			connected = route.immediateGateway == bridge
		}
	}
	if matches != 1 || !connected {
		return telemetry.LANAssociation{}
	}
	return association
}

// readLANHostPrefix only establishes a unique directly assigned host prefix;
// callers must independently supply current bridge/routing scope evidence.
func (s session) readLANHostPrefix(bridge string) telemetry.LANAssociation {
	if !validInterfaceName(bridge) {
		return telemetry.LANAssociation{}
	}
	if err := writeSentence(s.conn, "/ip/address/print", "=.proplist=address,interface,actual-interface,disabled,invalid", "?interface="+bridge); err != nil {
		return telemetry.LANAssociation{}
	}
	var association telemetry.LANAssociation
	count, valid := 0, true
	err := s.readTelemetryRows(func(row map[string]string) {
		if row["interface"] != bridge {
			valid = false // Do not trust an ignored filter.
			return
		}
		if flagSet(row["disabled"]) || flagSet(row["invalid"]) {
			return
		}
		count++
		prefix, err := netip.ParsePrefix(row["address"])
		if err != nil || row["actual-interface"] != bridge ||
			!flagUnset(row["disabled"]) || !flagUnset(row["invalid"]) {
			valid = false
			return
		}
		association = telemetry.LANAssociation{Bridge: bridge, IPv4: prefix}
	}, true)
	if err != nil || !valid || count != 1 || !association.Valid() {
		return telemetry.LANAssociation{}
	}
	return association
}
