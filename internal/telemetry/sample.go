// Package telemetry defines the observation shape shared by the bridge and
// synthetic fixtures.
package telemetry

import (
	"net/netip"
	"time"
)

// Sample is one poll of a router. A nil Resources or an omitted interface
// indicates missing data. A zero observation time marks a missed poll.
type Sample struct {
	ObservedAt                   time.Time
	Resources                    *Resources
	DeviceTemperatureC           *float64 `json:"-"` // Board or CPU sensor, not an SFP module.
	PoEBudgetWatts               *uint32  `json:"-"`
	Interfaces                   []Interface
	WiredClients                 []WiredClient
	ConfiguredAccountingBindings []ConntrackBinding `json:"-"` // optional current configured binding proof; never a topology row
	LLDPNeighbors                []LLDPNeighbor
	WANMonitor                   WANMonitorMeasurements
	LANAssociation               LANAssociation
	CompanionLAN                 *[8]string // Resolved sources in Flex slot order, when available.
}

// WiredClient is one dynamic bridge forwarding observation, scoped to a
// physical interface and VLAN. It supplies no IP address or remote topology.
type WiredClient struct {
	MAC       string
	Interface string
	VLAN      int
	IPv4      netip.Addr
}

// Resources holds CPU load as a percentage, memory in bytes, and uptime as
// a duration. The collector supplies this group when all values are known.
type Resources struct {
	CPUPercent       float64
	MemoryTotalBytes uint64
	MemoryFreeBytes  uint64
	Uptime           time.Duration
}

func (r Resources) valid() bool {
	return r.CPUPercent >= 0 && r.CPUPercent <= 100 &&
		r.MemoryFreeBytes <= r.MemoryTotalBytes && r.Uptime >= 0
}

// PoEObservation preserves unknown delivery state and unknown wattage independently.
type PoEObservation struct {
	ConfiguredMode string   `json:"configured_mode,omitempty"`
	StandardPoE    bool     `json:"-"`
	Delivering     *bool    `json:"delivering,omitempty"`
	Watts          *float64 `json:"watts,omitempty"`
}

// SFPObservation carries module measurements independently of traffic counters.
type SFPObservation struct {
	RXPowerDBm   *float64
	TXPowerDBm   *float64
	TemperatureC *float64
	Vendor       string
}

// Interface holds cumulative counters from one RouterOS interface. Byte
// counters are required; nil packet, error, and drop counters mean unavailable.
type Interface struct {
	PoE               *PoEObservation
	Name              string
	RXBytes           uint64
	TXBytes           uint64
	RXPackets         *uint64
	TXPackets         *uint64
	RXErrors          *uint64
	TXErrors          *uint64
	RXDropped         *uint64
	TXDropped         *uint64
	LinkState         LinkState
	STP               STPState `json:"-"`
	LoopProtected     bool     `json:"-"` // Confirmed current self-disable on a mapped bridged Ethernet port.
	LinkSpeedMbps     uint32   // Zero means no negotiated speed was observed.
	LinkDuplex        LinkDuplex
	SFP               *SFPObservation `json:"-"`
	WANMedia          PortMedia       `json:"-"`
	WANMediaRequested bool            `json:"-"`
	WANOperator       WANOperator     `json:"-"`
	WANLease          netip.Prefix    `json:"-"` // Assigned DHCP IPv4 prefix for this poll only.
}

// WANOperator is origin AS evidence from the current poll. ASDescription is a
// technical routing label. The separately configured ISP name may be a brand.
type WANOperator struct {
	ASN           uint32
	ASDescription string
}

type PortMedia uint8

const (
	PortMediaUnknown PortMedia = iota
	PortMediaEthernet
	PortMediaSFPPlus
)

type LinkState uint8

const (
	LinkUnknown LinkState = iota
	LinkDown
	LinkUp
	LinkDisabled
)

// LinkDuplex is the observed negotiated duplex of an active link.
type LinkDuplex uint8

const (
	DuplexUnknown LinkDuplex = iota
	DuplexHalf
	DuplexFull
)

// STPState is current common-tree evidence from an active bridge port.
type STPState uint8

const (
	STPUnknown STPState = iota
	STPForwarding
	STPLearning
	STPDiscarding
)
