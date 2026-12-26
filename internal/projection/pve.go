// Package projection maps source-specific evidence into stable virtual layouts.
package projection

import (
	"errors"
	"fmt"
	"slices"
	"sync"
	"time"

	"statferry/internal/identity"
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

// PVESlot describes configuration and guest process state, never measured
// connectivity. The stable key omits MAC, node and current guest state.
type PVESlot struct {
	Slot     int
	Key      identity.PVENICKey
	Present  bool
	State    proxmox.RunState
	Conflict bool
	Traffic  *PVEPortTraffic
}

func (s PVESlot) Label() string {
	kind := "VM"
	if s.Key.Kind == "lxc" {
		kind = "CT"
	}
	status := "reserved"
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
	Slots             []PVESlot
	NodeUptimeSeconds *uint64
}
type PVEReport struct{ Overflow, Conflicts int }

// PVEPortTraffic is scoped to the configured TAP, not an attached client.
type PVEPortTraffic struct {
	RXBytes, TXBytes                 uint64
	HasRates                         bool
	RXBitsPerSecond, TXBitsPerSecond float64
}

type evidence struct {
	state             proxmox.RunState
	conflict          bool
	tap               *proxmox.TAPSample
	configFingerprint [32]byte
	bridge, mac       string
	traffic           *PVEPortTraffic
}

type PVE struct {
	mu                                        sync.Mutex
	state                                     *identity.Store
	binding                                   identity.Binding
	blockedMACs                               []string
	maxAge                                    time.Duration
	keys                                      []identity.PVENICKey
	current                                   map[identity.PVENICKey]evidence
	observedAt                                time.Time
	nodeUptimeSeconds                         *uint64
	nodeStatusStartedAt, nodeStatusObservedAt time.Time
	uplinkConflict                            bool
}

func NewPVE(state *identity.Store, maxAge time.Duration, parentMAC string) (*PVE, error) {
	record := state.Current()
	if record.Binding.Node == "" || maxAge <= 0 || parentMAC == record.MAC {
		return nil, ErrInventory
	}
	keys, _, err := state.EnsurePVESlots(nil)
	if err != nil {
		return nil, err
	}
	return &PVE{state: state, binding: record.Binding, blockedMACs: []string{record.MAC, parentMAC}, maxAge: maxAge, keys: keys}, nil
}

// Observe commits newly allocated stable slots before exposing them in a
// snapshot. A failed poll or conflicting inventory never rewrites a slot.
func (p *PVE) Observe(inv proxmox.Inventory, now time.Time) (PVEReport, error) {
	p.mu.Lock()
	defer p.mu.Unlock()
	previous := p.observedAt
	prior := p.current
	priorNodeUptime := p.nodeUptimeSeconds
	sameNodeEpoch := inv.NodeUptimeSeconds != nil && priorNodeUptime != nil &&
		!inv.NodeStatusObservedAt.After(inv.ObservedAt) &&
		now.Sub(inv.NodeStatusStartedAt) <= p.maxAge && now.Sub(p.nodeStatusStartedAt) <= p.maxAge &&
		uptimeContinuous(inv.NodeStatusStartedAt, inv.NodeStatusObservedAt, p.nodeStatusStartedAt, p.nodeStatusObservedAt, *inv.NodeUptimeSeconds, *priorNodeUptime)
	p.current = nil
	p.uplinkConflict = false
	p.observedAt = time.Time{}
	p.nodeUptimeSeconds = nil
	p.nodeStatusStartedAt, p.nodeStatusObservedAt = time.Time{}, time.Time{}
	if inv.SourceID != p.binding.SourceID || inv.Node != p.binding.Node || inv.ObservedAt.IsZero() ||
		inv.ObservedAt.After(now) || now.Sub(inv.ObservedAt) > p.maxAge || (!previous.IsZero() && inv.ObservedAt.Before(previous)) {
		return PVEReport{}, ErrInventory
	}
	if err := CheckBridgeIdentity(inv, p.binding.BridgeMAC); err != nil {
		return PVEReport{}, err
	}
	current := map[identity.PVENICKey]evidence{}
	macs := map[string][]identity.PVENICKey{}
	guests := map[int]bool{}
	var keys []identity.PVENICKey
	for _, guest := range inv.Guests {
		if guest.VMID < 100 || guest.VMID > 999999999 || guests[guest.VMID] ||
			(guest.Kind != proxmox.QEMU && guest.Kind != proxmox.LXC) || guest.State > proxmox.Stopped {
			return PVEReport{}, ErrInventory
		}
		guests[guest.VMID] = true
		for _, nic := range guest.NICs {
			key := identity.PVENICKey{Kind: string(nic.Key.Kind), VMID: nic.Key.VMID, Index: nic.Key.Index}
			if nic.Key.SourceID != p.binding.SourceID || nic.Key.Kind != guest.Kind || nic.Key.VMID != guest.VMID ||
				nic.Key.Index < 0 || nic.Key.Index > 255 || nic.Bridge == "" {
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
			v := evidence{state: guest.State, configFingerprint: nic.ConfigFingerprint, bridge: nic.Bridge, mac: nic.MAC}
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
	allocated, overflow, err := p.state.EnsurePVESlots(keys)
	if err != nil {
		return PVEReport{}, err
	}
	// Only keep observations for allocated slots, including rate baselines.
	// Rebuilding the evidence map each poll clears missing/stopped/conflicting
	// interfaces and prevents bridging gaps, migration or an outage.
	p.keys = allocated
	assigned := make(map[identity.PVENICKey]evidence, len(allocated))
	for _, key := range allocated {
		v, ok := current[key]
		if !ok {
			continue
		}
		if v.tap != nil {
			v.traffic = portTraffic(v, prior[key], sameNodeEpoch, p.maxAge)
		}
		assigned[key] = v
	}
	p.current = assigned
	p.observedAt = inv.ObservedAt
	if inv.NodeUptimeSeconds != nil {
		uptime := *inv.NodeUptimeSeconds
		p.nodeUptimeSeconds = &uptime
		if !inv.NodeStatusObservedAt.After(inv.ObservedAt) && !inv.NodeStatusObservedAt.Before(inv.NodeStatusStartedAt) && !inv.NodeStatusStartedAt.IsZero() {
			p.nodeStatusStartedAt, p.nodeStatusObservedAt = inv.NodeStatusStartedAt, inv.NodeStatusObservedAt
		}
	}
	report.Overflow = overflow
	return report, nil
}

func (p *PVE) Withdraw() {
	p.mu.Lock()
	defer p.mu.Unlock()
	p.current = nil
	p.uplinkConflict = false
	p.observedAt = time.Time{}
	p.nodeUptimeSeconds = nil
	p.nodeStatusStartedAt, p.nodeStatusObservedAt = time.Time{}, time.Time{}
}

func (p *PVE) Snapshot(now time.Time) PVESnapshot {
	p.mu.Lock()
	defer p.mu.Unlock()
	// Drop expired observations from memory; only slot keys survive.
	fresh := !p.observedAt.IsZero() && !now.Before(p.observedAt) && now.Sub(p.observedAt) <= p.maxAge
	if !fresh {
		p.current = nil
		p.observedAt = time.Time{}
		p.nodeUptimeSeconds = nil
		p.nodeStatusStartedAt, p.nodeStatusObservedAt = time.Time{}, time.Time{}
	}
	result := PVESnapshot{Fresh: fresh, UplinkConflict: fresh && p.uplinkConflict, Slots: make([]PVESlot, 0, len(p.keys))}
	if fresh && p.nodeUptimeSeconds != nil {
		uptime := *p.nodeUptimeSeconds
		result.NodeUptimeSeconds = &uptime
	}
	for i, key := range p.keys {
		entry := PVESlot{Slot: i + 1, Key: key}
		if observation, ok := p.current[key]; fresh && ok {
			entry.Present = true
			entry.State = observation.state
			entry.Conflict = observation.conflict
			if observation.traffic != nil && validTAP(observation.tap, p.observedAt, now, p.maxAge) {
				traffic := *observation.traffic
				entry.Traffic = &traffic
			}
		}
		result.Slots = append(result.Slots, entry)
	}
	return result
}
