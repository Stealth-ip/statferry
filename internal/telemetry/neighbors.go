package telemetry

import "time"

// LLDPNeighbor is current, physically scoped detailed LLDP evidence.
// ValidUntil limits local retention; it is not the neighbor's remaining TTL.
type LLDPNeighbor struct {
	Interface, Chassis, PortID, PortDescription, ChassisDescription string
	ValidUntil                                                      time.Time
}

// NeighborObservation records LLDP participation in an existing RouterOS
// discovery row. DiscoveryAge covers the last packet from any protocol in
// the row. It is specific to LLDP only when LLDPOnly is true.
type NeighborObservation struct {
	ObservedAt        time.Time
	Interface         string
	MAC               string
	DiscoveryAge      time.Duration
	DiscoveryAgeKnown bool
	LLDPOnly          bool
}

// TopologyObservations preserves each source independently. A nil LLDP slice
// means the source was unavailable. An empty, non-nil slice means its read
// succeeded without any usable LLDP observations.
type TopologyObservations struct {
	ClientObservations
	LLDP []NeighborObservation
}
