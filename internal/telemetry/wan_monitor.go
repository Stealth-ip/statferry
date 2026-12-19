package telemetry

import (
	"net/netip"
	"time"
)

// WANMonitorObservation describes a single ICMP target over a bounded
// observed window. Completed and Failed are probe counts, not packet counts.
type WANMonitorObservation struct {
	Target            netip.Addr
	ValidUntil        time.Time
	RTT               time.Duration
	Window            time.Duration
	Down              bool
	Completed, Failed uint64
}

// WANMonitorMeasurements contains fresh observations from the mapped WAN.
type WANMonitorMeasurements struct {
	Targets         []WANMonitorObservation
	ObservedUptime  time.Duration
	RespondingUntil time.Time
	AllDown         bool // Every eligible target has a fresh, measured failure.
}
