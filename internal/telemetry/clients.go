package telemetry

import (
	"net/netip"
	"time"
)

type ClientSource uint8

const (
	ClientSourceDHCP ClientSource = iota + 1
	ClientSourceARP
)

// ClientState describes the source binding at observation time. A current
// DHCP binding is evidence of an assignment, not evidence of reachability.
type ClientState uint8

const (
	ClientCurrent ClientState = iota + 1
	ClientStale
	ClientUnconfirmed
	// ClientConfiguredBinding identifies an explicitly configured address/
	// hardware binding, not an assertion that the neighbor is reachable.
	ClientConfiguredBinding
)

type ClientObservation struct {
	Source         ClientSource
	ObservedAt     time.Time
	IP             netip.Addr
	MAC            string
	State          ClientState
	LastSeenAge    time.Duration
	LastSeenKnown  bool
	LeaseExpiresAt time.Time
	Interface      string
	VRF            string
	DHCPServer     string
}

// ClientObservations holds separate source results. A nil slice means the
// source was unavailable. An empty, non-nil slice means its read succeeded.
type ClientObservations struct {
	DHCP []ClientObservation
	ARP  []ClientObservation
}
