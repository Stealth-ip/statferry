package telemetry

import "net/netip"

// LANAssociation is current source evidence for one running routed bridge.
// It identifies a directly assigned IPv4 host prefix, not an observed physical
// link, a controller-configured network, or authorization to attribute traffic.
type LANAssociation struct {
	Bridge string
	IPv4   netip.Prefix
}

func (a LANAssociation) Valid() bool {
	p := a.IPv4
	if a.Bridge == "" || !p.IsValid() || !p.Addr().Is4() ||
		!p.Addr().IsGlobalUnicast() || p.Bits() < 1 || p.Bits() > 30 {
		return false
	}
	// The assigned address must be a host rather than a subnet or broadcast.
	network := p.Masked().Addr().As4()
	host := p.Addr().As4()
	if network == host {
		return false
	}
	remaining := 32 - p.Bits()
	for i := 3; i >= 0 && remaining > 0; i-- {
		bits := min(remaining, 8)
		mask := byte((1 << bits) - 1)
		network[i] |= mask
		remaining -= bits
	}
	return network != host
}
