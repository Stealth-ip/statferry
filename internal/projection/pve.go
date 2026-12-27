// Package projection maps source-specific evidence into virtual layouts.
package projection

import (
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"sync"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/proxmox"
)

var ErrInventory = errors.New("invalid or out-of-scope Proxmox inventory")
var ErrBridgeIdentityConflict = errors.New("configured Proxmox bridge identity conflicts with a visible guest NIC")

// CheckBridgeIdentity checks only the selected, visible NIC inventory. It does
// not discover the actual host bridge MAC or parent forwarding evidence.
func CheckBridgeIdentity(inv proxmox.Inventory, mac string) error {
	if mac == "" {
		return nil
	}
	for _, guest := range inv.Guests {
		for _, nic := range guest.NICs {
			if nic.MAC == mac {
				return ErrBridgeIdentityConflict
			}
		}
	}
	return nil
}

const PVECapacity = 47

// PVENICKey is an in-memory logical key in the selected source/node scope.
// Unlike a switch-port number, it remains the same on a NIC's MAC change.
type PVENICKey struct {
	Kind        string
	VMID, Index int
}

// PVELogicalClient is a synthetic inventory association, not a learned FDB
// entry, external reachability, or observed VLAN. VLAN is the singular
// configured access tag or the untagged protocol filler.
type PVELogicalClient struct {
	MAC  string
	VLAN int
	IPv4 netip.Addr // configured LXC address, or a fresh exact RouterOS join
	// Only explicit per-NIC access tags or a declared native VLAN qualify.
	routerVLAN   int
	ipv4Conflict bool
}

// PVESlot describes current configuration and guest process state, not
// measured connectivity. Its index is recomputed on each complete poll.
type PVESlot struct {
	Slot                 int
	Key                  PVENICKey
	Present              bool
	State                proxmox.RunState
	Conflict             bool
	Traffic              *PVEPortTraffic
	LogicalClient        *PVELogicalClient
	AdministrativelyDown bool
}

func (s PVESlot) Label() string {
	kind := "VM"
	if s.Key.Kind == "lxc" {
		kind = "CT"
	}
	status := "uncertain"
	if s.Present {
		switch s.State {
		case proxmox.Running:
			status = "running"
		case proxmox.Stopped:
			status = "stopped"
		default:
			status = "uncertain"
		}
		if s.Conflict {
			status = "conflict"
		}
	}
	return fmt.Sprintf("%s %d net%d (%s)", kind, s.Key.VMID, s.Key.Index, status)
}

type PVESnapshot struct {
	Fresh             bool
	UplinkConflict    bool
	LLDPObservedOnly  bool
	LLDP              *proxmox.LLDPObservation
	Slots             []PVESlot
	NodeUptimeSeconds *uint64
	ManagementIPv4    netip.Addr
	NodeAggregate     *proxmox.NodeAggregate
}
type PVEReport struct{ Overflow, Conflicts int }

// PVEPortTraffic is scoped to the configured TAP, not an attached client.
type PVEPortTraffic struct {
	RXBytes, TXBytes                 uint64
	HasRates                         bool
	RXBitsPerSecond, TXBitsPerSecond float64
}

type evidence struct {
	slot                 int
	vlan                 int
	administrativelyDown bool
	state                proxmox.RunState
	conflict             bool
	tap                  *proxmox.TAPSample
	configFingerprint    [32]byte
	bridge, mac          string
	ipv4                 netip.Addr
	routerVLAN           int
	ipv4Conflict         bool
	traffic              *PVEPortTraffic
}

type PVE struct {
	mu                                        sync.Mutex
	binding                                   identity.Binding
	blockedMACs                               []string
	maxAge                                    time.Duration
	keys                                      []PVENICKey
	current                                   map[PVENICKey]evidence
	observedAt                                time.Time
	nodeUptimeSeconds                         *uint64
	managementIPv4                            netip.Addr
	nodeStatusStartedAt, nodeStatusObservedAt time.Time
	uplinkConflict                            bool
	nodeAggregate                             *proxmox.NodeAggregate
	aggregateBaseline                         *proxmox.NodeAggregate
	aggregateAccepted                         bool
}

// NewPVE receives the immutable adopted identity, never a writable store.
// No guest positions are read from or written to disk.
func NewPVE(record identity.Record, maxAge time.Duration, parentMAC string) (*PVE, error) {
	if record.Model != profile.Switch48G2 || record.Binding.Node == "" || record.Binding.SourceKind != "proxmox" ||
		maxAge <= 0 || parentMAC == record.MAC || parentMAC != "" && !identity.ValidCompanionMAC(parentMAC) {
		return nil, ErrInventory
	}
	return &PVE{binding: record.Binding, blockedMACs: []string{record.MAC, parentMAC}, maxAge: maxAge}, nil
}

// Observe consumes complete current inventory and sorts all NICs by numeric
// VMID/net index. Only the first 47 receive a virtual port. Current stopped or
// uncertain NICs keep positions in this snapshot but never become clients.
func (p *PVE) Observe(inv proxmox.Inventory, now time.Time) (PVEReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	validInventory := false
	defer func() {
		if !validInventory {
			p.aggregateAccepted = false
		}
	}()
	previous := p.observedAt
	prior := p.current
	priorNodeUptime := p.nodeUptimeSeconds
	sameNodeEpoch := inv.NodeUptimeSeconds != nil && priorNodeUptime != nil &&
		!inv.NodeStatusObservedAt.After(inv.ObservedAt) &&
		now.Sub(inv.NodeStatusStartedAt) <= p.maxAge && now.Sub(p.nodeStatusStartedAt) <= p.maxAge &&
		uptimeContinuous(inv.NodeStatusStartedAt, inv.NodeStatusObservedAt, p.nodeStatusStartedAt, p.nodeStatusObservedAt, *inv.NodeUptimeSeconds, *priorNodeUptime)
	p.current = nil
	p.keys = nil
	p.uplinkConflict = false
	p.observedAt = time.Time{}
	p.nodeUptimeSeconds = nil
	p.nodeAggregate = nil
	p.managementIPv4 = netip.Addr{}
	p.nodeStatusStartedAt, p.nodeStatusObservedAt = time.Time{}, time.Time{}
	if inv.SourceID != p.binding.SourceID || inv.Node != p.binding.Node || inv.ObservedAt.IsZero() ||
		inv.ObservedAt.After(now) || now.Sub(inv.ObservedAt) > p.maxAge || (!previous.IsZero() && inv.ObservedAt.Before(previous)) {
		return PVEReport{}, ErrInventory
	}
	if err := CheckBridgeIdentity(inv, p.binding.BridgeMAC); err != nil {
		return PVEReport{}, err
	}
	current := map[PVENICKey]evidence{}
	macs := map[string][]PVENICKey{}
	guests := map[int]bool{}
	var keys []PVENICKey
	management := boundManagementIPv4(inv, p.binding.Bridge)
	ipv4Owners := map[netip.Addr]int{}
	if management.IsValid() {
		ipv4Owners[management]++
	}
	for _, guest := range inv.Guests {
		if guest.VMID < 100 || guest.VMID > 999999999 || guests[guest.VMID] ||
			(guest.Kind != proxmox.QEMU && guest.Kind != proxmox.LXC) || guest.State > proxmox.Stopped {
			return PVEReport{}, ErrInventory
		}
		guests[guest.VMID] = true
		for _, nic := range guest.NICs {
			key := PVENICKey{Kind: string(nic.Key.Kind), VMID: nic.Key.VMID, Index: nic.Key.Index}
			if nic.Key.SourceID != p.binding.SourceID || nic.Key.Kind != guest.Kind || nic.Key.VMID != guest.VMID ||
				nic.Key.Index < 0 || nic.Key.Index > 255 || nic.Bridge == "" || nic.VLAN < 0 || nic.VLAN > 4094 ||
				nic.NativeVLAN < 0 || nic.NativeVLAN > 4094 {
				return PVEReport{}, ErrInventory
			}
			if _, exists := current[key]; exists {
				return PVEReport{}, ErrInventory
			}
			if nic.MAC != "" {
				if !identity.ValidCompanionMAC(nic.MAC) {
					return PVEReport{}, ErrInventory
				}
				macs[nic.MAC] = append(macs[nic.MAC], key)
			}
			keys = append(keys, key)
			// A configured tag or declared native VLAN is not a measured
			// VLAN. Unknown/trunk-ambiguous rows only use 1 as wire filler.
			vlan, routerVLAN := 1, 0
			if len(nic.Trunks) == 0 {
				routerVLAN = nic.VLAN
				if routerVLAN == 0 {
					routerVLAN = nic.NativeVLAN
				}
				if routerVLAN > 0 {
					vlan = routerVLAN
				}
			}
			v := evidence{routerVLAN: routerVLAN, state: guest.State, configFingerprint: nic.ConfigFingerprint, bridge: nic.Bridge, mac: nic.MAC, administrativelyDown: nic.AdministrativelyDown, vlan: vlan}
			configuredIP := staticGuestIPv4(nic)
			if configuredIP.IsValid() {
				ipv4Owners[configuredIP]++
			}
			if len(nic.Trunks) == 0 {
				v.ipv4 = configuredIP
			}
			if guest.Kind == proxmox.QEMU && guest.State == proxmox.Running && !nic.AdministrativelyDown && validTAP(nic.TAP, inv.ObservedAt, now, p.maxAge) {
				copy := *nic.TAP
				v.tap = &copy
			}
			current[key] = v
		}
	}
	if len(keys) > 4096 {
		return PVEReport{}, ErrInventory
	}
	var report PVEReport
	for mac, owners := range macs {
		if len(owners) > 1 || slices.Contains(p.blockedMACs, mac) {
			if slices.Contains(p.blockedMACs, mac) {
				p.uplinkConflict = true
			}
			for _, key := range owners {
				v := current[key]
				v.conflict = true
				v.tap = nil
				current[key] = v
				report.Conflicts++
			}
		}
	}
	// Ambiguous configured addresses do not remove a legitimate logical MAC
	// attachment. Check the full selected inventory, including overflow.
	for key, v := range current {
		if ipv4Owners[v.ipv4] > 1 {
			v.ipv4 = netip.Addr{}
			v.ipv4Conflict = true
			current[key] = v
		}
	}
	// Conflicts are checked over the full scope before truncation, including
	// NICs that will not fit and stopped/disabled NICs.
	slices.SortFunc(keys, func(a, b PVENICKey) int {
		if a.VMID != b.VMID {
			return a.VMID - b.VMID
		}
		return a.Index - b.Index
	})
	report.Overflow = max(0, len(keys)-PVECapacity)
	allocated := keys[:min(len(keys), PVECapacity)]
	p.keys = slices.Clone(allocated)
	assigned := make(map[PVENICKey]evidence, len(allocated))
	for i, key := range allocated {
		v := current[key]
		v.slot = i + 1
		if v.tap != nil {
			v.traffic = portTraffic(v, prior[key], sameNodeEpoch, p.maxAge)
		}
		assigned[key] = v
	}
	p.current = assigned
	p.observedAt = inv.ObservedAt
	if ipv4Owners[management] == 1 {
		p.managementIPv4 = management
	}
	if inv.NodeUptimeSeconds != nil {
		uptime := *inv.NodeUptimeSeconds
		p.nodeUptimeSeconds = &uptime
		if !inv.NodeStatusObservedAt.After(inv.ObservedAt) && !inv.NodeStatusObservedAt.Before(inv.NodeStatusStartedAt) && !inv.NodeStatusStartedAt.IsZero() {
			p.nodeStatusStartedAt, p.nodeStatusObservedAt = inv.NodeStatusStartedAt, inv.NodeStatusObservedAt
		}
	}
	p.observeAggregate(inv.NodeAggregate, now)
	validInventory = true
	return report, nil
}

func (p *PVE) Withdraw() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = nil
	p.keys = nil
	p.uplinkConflict = false
	p.observedAt = time.Time{}
	p.nodeUptimeSeconds = nil
	p.nodeAggregate = nil
	p.aggregateAccepted = false
	p.managementIPv4 = netip.Addr{}
	p.nodeStatusStartedAt, p.nodeStatusObservedAt = time.Time{}, time.Time{}
}

func (p *PVE) Snapshot(now time.Time) PVESnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	// A caller may have obtained a timestamp before a newer poll committed.
	// That snapshot is unavailable, but must not erase the newer observation.
	if now.Before(p.observedAt) {
		return PVESnapshot{}
	}
	// Only real expiration withdraws current positions and baselines.
	fresh := !p.observedAt.IsZero() && now.Sub(p.observedAt) <= p.maxAge
	if !fresh {
		p.current = nil
		p.keys = nil
		p.uplinkConflict = false
		p.observedAt = time.Time{}
		p.nodeUptimeSeconds = nil
		p.nodeAggregate = nil
		p.aggregateAccepted = false
		p.managementIPv4 = netip.Addr{}
		p.nodeStatusStartedAt, p.nodeStatusObservedAt = time.Time{}, time.Time{}
	}
	result := PVESnapshot{Fresh: fresh, ManagementIPv4: p.managementIPv4, UplinkConflict: fresh && p.uplinkConflict, Slots: make([]PVESlot, 0, len(p.keys))}
	if fresh && p.nodeUptimeSeconds != nil {
		uptime := *p.nodeUptimeSeconds
		result.NodeUptimeSeconds = &uptime
	}
	if fresh && !p.uplinkConflict && p.nodeAggregate.Fresh(now) {
		copy := *p.nodeAggregate
		result.NodeAggregate = &copy
	}
	for i, key := range p.keys {
		entry := PVESlot{Slot: i + 1, Key: key}
		if observation, ok := p.current[key]; fresh && ok {
			entry.Present = true
			entry.State = observation.state
			entry.Conflict = observation.conflict
			entry.AdministrativelyDown = observation.administrativelyDown
			if observation.state == proxmox.Running && !observation.administrativelyDown && !observation.conflict && observation.mac != "" {
				entry.LogicalClient = &PVELogicalClient{MAC: observation.mac, VLAN: observation.vlan, IPv4: observation.ipv4, routerVLAN: observation.routerVLAN, ipv4Conflict: observation.ipv4Conflict}
			}
			if observation.traffic != nil && validTAP(observation.tap, p.observedAt, now, p.maxAge) {
				traffic := *observation.traffic
				entry.Traffic = &traffic
			}
		}
		result.Slots = append(result.Slots, entry)
	}
	return result
}

// clearTrafficBaselines is used only by the multi-host coordinator after
// externally ambiguous ownership. No rate may bridge a withheld observation.
func (p *PVE) clearTrafficBaselines(keys []PVENICKey) {
	p.mu.Lock()
	defer p.mu.Unlock()
	for _, k := range keys {
		if v, ok := p.current[k]; ok {
			v.tap = nil
			v.traffic = nil
			p.current[k] = v
		}
	}
}
