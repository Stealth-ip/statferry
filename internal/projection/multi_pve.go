package projection

import (
	"errors"
	"sync"
	"time"

	"statferry/internal/identity"
	"statferry/internal/proxmox"
)

// PVEMultiScope is immutable operator identity/scope metadata, not a
// credential or an observed physical link.
type PVEMultiScope struct {
	Binding             identity.Binding
	Origin              string // canonical HTTPS API origin for cluster VMID comparisons
	KnownMAC, ParentMAC string
	MaxAge              time.Duration
	ObserveLLDP         bool
}
type claimKey struct {
	mac, origin string
	vmid        int
}
type pveMultiNode struct {
	scope        PVEMultiScope
	layout       *PVE
	observedAt   time.Time
	lldp         proxmox.LLDPObservation
	lastLLDPAt   time.Time
	nics         map[PVENICKey]string // all visible selected configured NICs, even overflow
	gatewayKnown map[string]bool      // last complete selected NIC inventory; transient loss is not removal
	guests       map[int]bool
	ipv4         []configuredIPv4Claim
	// Claims are potential wire ownership, not FDB. Reserve before a request:
	// a transport error does not prove the controller did not process a frame.
	claims        map[claimKey]bool
	logicalClaims map[string]bool
	sequence      uint64
	inFlight      bool
}
type PVEMultiReport struct {
	ConflictingSlots     int
	WaitingForWithdrawal int
	PendingLimit         bool
}

var ErrMultiScope = errors.New("conflicting or unavailable multi-host Proxmox identity")

const maxPendingPVEClaims = 8192
const MaxDynamicPVEScopes = 64

// PVEMulti coordinates current ordered projections and conservative
// process-local handoff ownership. No source or controller I/O under mu.
type PVEMulti struct {
	mu                         sync.Mutex
	nodes                      []pveMultiNode
	dynamic                    bool
	reserved                   map[string]bool
	routers                    map[string]*routerClientOwner
	preferPVE                  bool
	routerInitial              map[string]bool
	needPVEInitial, pveInitial bool
}

func NewPVEMulti(scopes []PVEMultiScope) (*PVEMulti, error) {
	if len(scopes) == 0 || len(scopes) > 8 {
		return nil, ErrMultiScope
	}
	c := &PVEMulti{nodes: make([]pveMultiNode, len(scopes))}
	for i, s := range scopes {
		if !s.Binding.Valid() || s.Binding.SourceKind != "proxmox" || s.Binding.Node == "" || s.Origin == "" || s.MaxAge <= 0 ||
			(s.KnownMAC != "" && !identity.ValidCompanionMAC(s.KnownMAC)) || (s.ParentMAC != "" && !identity.ValidCompanionMAC(s.ParentMAC)) {
			return nil, ErrMultiScope
		}
		c.nodes[i].scope = s
	}
	for i, s := range scopes {
		for j, o := range scopes {
			if i != j && (s.Binding.SourceID == o.Binding.SourceID || s.Binding.ProjectionID == o.Binding.ProjectionID ||
				s.Origin == o.Origin && s.Binding.Node == o.Binding.Node ||
				s.KnownMAC != "" && s.KnownMAC == o.KnownMAC) {
				return nil, ErrMultiScope
			}
			if s.KnownMAC != "" && s.KnownMAC == o.ParentMAC {
				return nil, ErrMultiScope
			}
		}
	}
	return c, nil
}

// NewDynamicPVEMulti retains old scope claims in memory across compact node
// disappearance and reappearance. Active admission is bounded separately by
// the supervisor. A historical scope is never evicted to free an index.
func NewDynamicPVEMulti() *PVEMulti {
	return &PVEMulti{dynamic: true, reserved: map[string]bool{}}
}

// ReserveKnownMACs protects saved or explicitly configured identities even
// while their nodes are unavailable. They are not advertised as clients.
func (c *PVEMulti) ReserveKnownMACs(macs []string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	for _, mac := range macs {
		if c.dynamic && identity.ValidCompanionMAC(mac) {
			c.reserved[mac] = true
		}
	}
	c.clearConflictingTraffic(time.Now())
}

func (c *PVEMulti) AddScope(s PVEMultiScope) (int, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dynamic || len(c.nodes) >= MaxDynamicPVEScopes {
		return -1, ErrMultiScope
	}
	if _, err := NewPVEMulti([]PVEMultiScope{s}); err != nil {
		return -1, err
	}
	for _, n := range c.nodes {
		o := n.scope
		if s.Binding.SourceID == o.Binding.SourceID || s.Binding.ProjectionID == o.Binding.ProjectionID ||
			s.Origin == o.Origin && s.Binding.Node == o.Binding.Node || s.KnownMAC != "" && (s.KnownMAC == o.KnownMAC || s.KnownMAC == o.ParentMAC) ||
			s.ParentMAC != "" && s.ParentMAC == o.KnownMAC {
			return -1, ErrMultiScope
		}
	}
	c.nodes = append(c.nodes, pveMultiNode{scope: s})
	return len(c.nodes) - 1, nil
}

// Register establishes one identity-backed in-memory layout only after
// the caller has satisfied that instance's source/adoption preflight.
func (c *PVEMulti) Register(index int, record identity.Record) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if index < 0 || index >= len(c.nodes) {
		return ErrMultiScope
	}
	n := &c.nodes[index]
	if record.Binding != n.scope.Binding || !identity.ValidCompanionMAC(record.MAC) ||
		n.scope.KnownMAC != "" && record.MAC != n.scope.KnownMAC {
		return ErrMultiScope
	}
	if n.layout != nil {
		if c.dynamic && n.scope.KnownMAC == record.MAC {
			return nil
		}
		return ErrMultiScope
	}
	for i, o := range c.nodes {
		if record.MAC == o.scope.ParentMAC || i != index && record.MAC == o.scope.KnownMAC {
			return ErrMultiScope
		}
	}
	layout, err := NewPVE(record, n.scope.MaxAge, n.scope.ParentMAC)
	if err != nil {
		return err
	}
	n.scope.KnownMAC = record.MAC
	n.layout = layout
	return nil
}
func (c *PVEMulti) Observe(index int, inv proxmox.Inventory, now time.Time) (PVEReport, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if index < 0 || index >= len(c.nodes) || c.nodes[index].layout == nil {
		return PVEReport{}, ErrMultiScope
	}
	n := &c.nodes[index]
	// An old caller must not erase a newer valid scope observation.
	if !n.observedAt.IsZero() && inv.ObservedAt.Before(n.observedAt) {
		return PVEReport{}, ErrInventory
	}
	report, err := n.layout.Observe(inv, now)
	if err != nil {
		n.clearFacts()
		return report, err
	}
	n.observedAt = inv.ObservedAt
	n.nics = map[PVENICKey]string{}
	n.gatewayKnown = map[string]bool{}
	n.guests = map[int]bool{}
	n.ipv4 = nil
	if ip := boundManagementIPv4(inv, n.scope.Binding.Bridge); ip.IsValid() {
		n.ipv4 = append(n.ipv4, configuredIPv4Claim{mac: n.scope.KnownMAC, addr: ip})
	}
	for _, g := range inv.Guests {
		n.guests[g.VMID] = true
		for _, nic := range g.NICs {
			n.nics[PVENICKey{Kind: string(g.Kind), VMID: g.VMID, Index: nic.Key.Index}] = nic.MAC
			if identity.ValidCompanionMAC(nic.MAC) {
				n.gatewayKnown[nic.MAC] = true
			}
			if ip := staticGuestIPv4(nic); ip.IsValid() {
				n.ipv4 = append(n.ipv4, configuredIPv4Claim{mac: nic.MAC, addr: ip})
			}
		}
	}
	// Remove counter baselines whenever an ambiguity is observed, even
	// if no inform occurs during that interval.
	c.clearConflictingTraffic(now)
	return report, nil
}
func (n *pveMultiNode) clearFacts() {
	n.observedAt = time.Time{}
	n.nics = nil
	n.guests = nil
	n.ipv4 = nil
	n.lldp = proxmox.LLDPObservation{}
}
func (c *PVEMulti) Withdraw(index int) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if index < 0 || index >= len(c.nodes) {
		return
	}
	n := &c.nodes[index]
	if n.layout != nil {
		n.layout.Withdraw()
	}
	n.clearFacts()
	// Preserve possible old claims until an accepted empty inform.
}
func (c *PVEMulti) freshSnapshots(now time.Time) []PVESnapshot {
	// A caller can capture now before another poll commits. Evaluate against
	// the latest committed timestamp rather than destroying a newer sample.
	now = c.evaluationTime(now)
	out := make([]PVESnapshot, len(c.nodes))
	for i := range c.nodes {
		n := &c.nodes[i]
		if n.layout != nil {
			out[i] = n.layout.Snapshot(now)
			if !out[i].Fresh {
				n.clearFacts()
			}
		}
	}
	return out
}
func (c *PVEMulti) reservedMACs() map[string]bool {
	out := map[string]bool{}
	for mac := range c.reserved {
		out[mac] = true
	}
	for _, n := range c.nodes {
		if n.scope.KnownMAC != "" {
			out[n.scope.KnownMAC] = true
		}
		if n.scope.ParentMAC != "" {
			out[n.scope.ParentMAC] = true
		}
	}
	return out
}
func (c *PVEMulti) factCounts(all []PVESnapshot) (map[string]int, map[claimKey]int) {
	macCount := map[string]int{}
	guestCount := map[claimKey]int{}
	for i, other := range c.nodes {
		if !all[i].Fresh {
			continue
		}
		for _, mac := range other.nics {
			if mac != "" {
				macCount[mac]++
			}
		}
		for vmid := range other.guests {
			guestCount[claimKey{origin: other.scope.Origin, vmid: vmid}]++
		}
	}
	return macCount, guestCount
}
func (c *PVEMulti) clearConflictingTraffic(now time.Time) {
	all := c.freshSnapshots(now)
	macs, guests := c.factCounts(all)
	reserved := c.reservedMACs()
	for i, n := range c.nodes {
		if !all[i].Fresh {
			continue
		}
		var blocked []PVENICKey
		for key, mac := range n.nics {
			if mac != "" && (macs[mac] > 1 || reserved[mac]) || guests[claimKey{origin: n.scope.Origin, vmid: key.VMID}] > 1 {
				blocked = append(blocked, key)
			}
		}
		n.layout.clearTrafficBaselines(blocked)
	}
}
func (c *PVEMulti) outstandingElsewhere(index int, keys []claimKey) bool {
	for i, n := range c.nodes {
		if i == index {
			continue
		}
		for _, key := range keys {
			if n.claims[key] {
				return true
			}
		}
	}
	return false
}
func claimsFor(n *pveMultiNode, s PVESlot) []claimKey {
	keys := []claimKey{{origin: n.scope.Origin, vmid: s.Key.VMID}}
	if m := n.nics[s.Key]; m != "" {
		keys = append(keys, claimKey{mac: m})
	}
	return keys
}

// Discovery returns only measured fresh node uptime, never guest rows or
// ownership reservations. Initial adoption needs the same uptime metadata
// as version 2, without advertising clients until adopted.
func (c *PVEMulti) Discovery(index int, now time.Time) PVESnapshot {
	c.mu.Lock()
	defer c.mu.Unlock()
	if index < 0 || index >= len(c.nodes) || c.nodes[index].layout == nil {
		return PVESnapshot{}
	}
	all := c.freshSnapshots(now)
	snap := all[index]
	mac := c.nodes[index].scope.KnownMAC
	addresses := c.ipv4Ledger(now, all)
	return PVESnapshot{Fresh: snap.Fresh, NodeUptimeSeconds: snap.NodeUptimeSeconds,
		ManagementIPv4: addresses.confirmed(snap.ManagementIPv4, mac)}
}

// Prepare takes the exact outgoing adopted snapshot under a single lock.
// finish(true) acknowledges ONLY this sent revision and its omissions; a
// failed or unknown delivery retains previous and in-flight claims.
func (c *PVEMulti) Prepare(index int, now time.Time) (PVESnapshot, func(bool), PVEMultiReport) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if index < 0 || index >= len(c.nodes) || c.nodes[index].layout == nil {
		return PVESnapshot{}, func(bool) {}, PVEMultiReport{}
	}
	all := c.freshSnapshots(now)
	n := &c.nodes[index]
	// The runtime uses exactly one serial client per node. Do not clear
	// ownership if a second caller somehow prepares while a frame is in
	// flight: the earlier request may still arrive later.
	if n.inFlight {
		return PVESnapshot{}, func(bool) {}, PVEMultiReport{}
	}
	out := all[index]
	var report PVEMultiReport
	macCount, guestCount := c.factCounts(all)
	routerCounts := c.routerCounts(now)
	addresses := c.ipv4Ledger(now, all)
	out.ManagementIPv4 = addresses.confirmed(out.ManagementIPv4, n.scope.KnownMAC)
	reserved := c.reservedMACs()
	out.LLDPObservedOnly = n.scope.ObserveLLDP
	if out.Fresh && n.lldp.Fresh(now) && macCount[n.lldp.ChassisMAC] == 0 {
		neighbor := n.lldp
		out.LLDP = &neighbor
	}
	var blockedBaselines []PVENICKey
	if out.Fresh && (macCount[n.scope.KnownMAC] > 0 || macCount[n.scope.ParentMAC] > 0) {
		out.UplinkConflict = true
	}
	sent := map[claimKey]bool{}
	sentLogical := map[string]bool{}
	for i := range out.Slots {
		s := &out.Slots[i]
		mac := n.nics[s.Key]
		keys := claimsFor(n, *s)
		conflict := mac != "" && (macCount[mac] > 1 || reserved[mac]) || guestCount[keys[0]] > 1
		if conflict {
			s.Conflict = true
			s.LogicalClient = nil
			s.Traffic = nil
			report.ConflictingSlots++
			blockedBaselines = append(blockedBaselines, s.Key)
			continue
		}
		// Router FDB/display ownership does not dispute measured QEMU TAP
		// counters. Hold only the logical row (and hence green) across the
		// cross-source conflict/ACK barrier; retain independent traffic and
		// its baseline. PVE-to-PVE NIC ambiguity still clears both.
		if s.LogicalClient != nil {
			switch {
			case !c.clientsReady():
				s.LogicalClient = nil
			case routerCounts[mac] > 1 || routerCounts[mac] == 1 && !c.preferPVE:
				s.LogicalClient = nil
				report.ConflictingSlots++
			case c.outstandingRouterMAC("", mac) || c.outstandingGatewayMAC("", mac):
				s.LogicalClient = nil
				report.WaitingForWithdrawal++
			}
		}
		if s.LogicalClient == nil && s.Traffic == nil {
			continue
		}
		if c.outstandingElsewhere(index, keys) {
			s.LogicalClient = nil
			s.Traffic = nil
			report.WaitingForWithdrawal++
			blockedBaselines = append(blockedBaselines, s.Key)
			continue
		}
		for _, key := range keys {
			sent[key] = true
		}
		if client := s.LogicalClient; client != nil {
			sentLogical[mac] = true
			addresses.enrich(client, routerCounts[mac])
		}
	}
	// Bound unresolved claims without forgetting any potentially accepted
	// owner: at the limit send an empty inventory view until an ACK clears
	// earlier claims. Other nodes remain independently eligible.
	additions := 0
	for key := range sent {
		if !n.claims[key] {
			additions++
		}
	}
	if len(n.claims)+additions > maxPendingPVEClaims {
		for i := range out.Slots {
			out.Slots[i].LogicalClient = nil
			out.Slots[i].Traffic = nil
			blockedBaselines = append(blockedBaselines, out.Slots[i].Key)
		}
		sent = map[claimKey]bool{}
		sentLogical = map[string]bool{}
		report.PendingLimit = true
	}
	n.layout.clearTrafficBaselines(blockedBaselines)
	if n.claims == nil {
		n.claims = map[claimKey]bool{}
	}
	for key := range sent {
		n.claims[key] = true
	}
	if n.logicalClaims == nil {
		n.logicalClaims = map[string]bool{}
	}
	for mac := range sentLogical {
		n.logicalClaims[mac] = true
	}
	n.sequence++
	n.inFlight = true
	seq := n.sequence
	finish := func(accepted bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		// A stale/double ACK cannot affect a later in-flight revision.
		if node := &c.nodes[index]; node.sequence == seq && node.inFlight {
			node.inFlight = false
			if accepted {
				node.claims = sent
				node.logicalClaims = sentLogical
			}
		}
	}
	return out, finish, report
}

// ReserveDeviceMAC protects a compact non-PVE primary before its first
// inform. A current PVE configuration or unresolved sent claim using this
// MAC blocks admission, rather than inventing a replacement identity.
func (c *PVEMulti) ReserveDeviceMAC(mac string) error {
	return c.reserveDeviceMAC(mac, identity.Binding{}, false)
}

// ReservePVEDeviceMAC allows ordinary physical RouterOS FDB learning of
// an explicitly declared PVE bridge identity, but never an outstanding
// client row or conflicting PVE guest. Generated identities fail closed
// on either kind of current client observation.
func (c *PVEMulti) ReserveRouterDeviceMAC(mac string, binding identity.Binding) error {
	return c.reserveDeviceMAC(mac, binding, binding.DeviceMAC == mac)
}
func (c *PVEMulti) ReservePVEDeviceMAC(mac string, binding identity.Binding) error {
	return c.reserveDeviceMAC(mac, binding, binding.BridgeMAC == mac)
}
func (c *PVEMulti) reserveDeviceMAC(mac string, binding identity.Binding, physical bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dynamic || !identity.ValidCompanionMAC(mac) {
		return ErrMultiScope
	}
	now := time.Now()
	all := c.freshSnapshots(now)
	for i, n := range c.nodes {
		if n.scope.KnownMAC == mac && n.scope.Binding != binding || n.scope.ParentMAC == mac || n.claims[claimKey{mac: mac}] {
			return ErrMultiScope
		}
		if all[i].Fresh {
			for _, m := range n.nics {
				if m == mac {
					return ErrMultiScope
				}
			}
		}
	}
	if c.outstandingRouterMAC("", mac) || c.outstandingGatewayMAC("", mac) || !physical && c.routerCounts(now)[mac] > 0 {
		return ErrMultiScope
	}
	c.reserved[mac] = true
	c.clearConflictingTraffic(now)
	return nil
}
