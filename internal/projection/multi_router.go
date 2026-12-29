package projection

import (
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/telemetry"
	"time"
)

type routerClientOwner struct {
	binding                   identity.Binding
	mac                       string
	maxAge                    time.Duration
	epoch, revision, sequence uint64
	observedAt                time.Time
	rows                      map[SwitchClientRow]int
	claims                    map[string]bool
	inFlight                  bool
	gatewayClaims             map[string]bool
	gatewaySequence           uint64
	gatewayInFlight           bool
}

// ConfigureClientOwnership installs a compact-only, bounded first-attempt
// barrier and policy before workers start. The barrier gates only client
// rows; device uptime/measurements and adoption are not held.
func (c *PVEMulti) ConfigureClientOwnership(preferPVE bool, wiredSources []string, needPVE bool) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if !c.dynamic || len(c.nodes) != 0 || len(c.routers) != 0 || len(wiredSources) > 8 {
		return ErrMultiScope
	}
	c.preferPVE = preferPVE
	c.routerInitial = map[string]bool{}
	for _, id := range wiredSources {
		if id == "" {
			return ErrMultiScope
		}
		if _, ok := c.routerInitial[id]; ok {
			return ErrMultiScope
		}
		c.routerInitial[id] = false
	}
	c.needPVEInitial = needPVE && len(wiredSources) > 0
	return nil
}
func (c *PVEMulti) MarkRouterAttempt(id string) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if _, ok := c.routerInitial[id]; ok {
		c.routerInitial[id] = true
	}
}
func (c *PVEMulti) MarkPVEAttempt() { c.mu.Lock(); defer c.mu.Unlock(); c.pveInitial = true }
func (c *PVEMulti) clientsReady() bool {
	if c.needPVEInitial && !c.pveInitial {
		return false
	}
	for _, ready := range c.routerInitial {
		if !ready {
			return false
		}
	}
	return true
}

// RegisterRouter preserves pending wire claims across source-worker
// restarts. Epoch isolates late callbacks from an old worker.
func (c *PVEMulti) RegisterRouter(record identity.Record, maxAge time.Duration) (uint64, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	id := record.Binding.SourceID
	if !c.dynamic || record.Model != profile.Flex25G8PoE || !record.Binding.Valid() || record.Binding.SourceKind != "routeros" || record.Binding.SourceEndpoint == "" ||
		!identity.ValidCompanionMAC(record.MAC) || maxAge <= 0 {
		return 0, ErrMultiScope
	}
	if c.routers == nil {
		c.routers = map[string]*routerClientOwner{}
	}
	for other, owner := range c.routers {
		if other != id && owner.mac == record.MAC {
			return 0, ErrMultiScope
		}
	}
	for _, owner := range c.nodes {
		if owner.scope.KnownMAC == record.MAC || owner.scope.ParentMAC == record.MAC {
			return 0, ErrMultiScope
		}
	}
	n := c.routers[id]
	if n == nil {
		if len(c.routers) >= 8 {
			return 0, ErrMultiScope
		}
		n = &routerClientOwner{binding: record.Binding, mac: record.MAC, maxAge: maxAge}
		c.routers[id] = n
	} else if n.binding != record.Binding || n.mac != record.MAC || n.maxAge != maxAge || n.inFlight || n.gatewayInFlight {
		return 0, ErrMultiScope
	}
	// The primary was admitted by the shared root; reserve it only after
	// this registration succeeds, never for a rejected immutable binding.
	c.reserved[record.MAC] = true
	n.epoch++
	n.revision = 0
	n.observedAt = time.Time{}
	n.rows = nil
	return n.epoch, nil
}
func validSwitchRow(row SwitchClientRow) bool {
	return row.Slot >= 1 && row.Slot <= 10 && row.Client.Interface != "" && identity.ValidCompanionMAC(row.Client.MAC) && row.Client.VLAN >= 1 && row.Client.VLAN <= 4094
}

func (c *PVEMulti) ObserveRouter(id string, epoch, revision uint64, at time.Time, rows []SwitchClientRow) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.routers[id]
	if n == nil || n.epoch != epoch || revision <= n.revision {
		return
	}
	n.revision = revision
	n.rows = nil
	if at.IsZero() || !n.observedAt.IsZero() && at.Before(n.observedAt) {
		n.observedAt = time.Time{}
	} else {
		n.observedAt = at
		n.rows = map[SwitchClientRow]int{}
		if len(rows) <= maxPendingPVEClaims {
			for _, r := range rows {
				if validSwitchRow(r) {
					n.rows[r]++
				}
			}
		} else {
			n.observedAt = time.Time{}
		}
	}
	c.clearConflictingTraffic(time.Now())
}
func (c *PVEMulti) WithdrawRouter(id string, epoch uint64) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.routers[id]
	if n == nil || n.epoch != epoch {
		return
	}
	n.revision++
	n.observedAt = time.Time{}
	n.rows = nil
	// Pending claims remain until a verified omission, even on worker stop.
}

func (c *PVEMulti) evaluationTime(now time.Time) time.Time {
	for _, n := range c.nodes {
		if now.Before(n.observedAt) {
			now = n.observedAt
		}
	}
	for _, n := range c.routers {
		if now.Before(n.observedAt) {
			now = n.observedAt
		}
	}
	return now
}
func (n *routerClientOwner) fresh(now time.Time) bool {
	if n.observedAt.IsZero() {
		return false
	}
	if now.Before(n.observedAt) {
		return true
	}
	if now.Sub(n.observedAt) > n.maxAge {
		n.observedAt = time.Time{}
		n.rows = nil
		return false
	}
	return true
}
func (c *PVEMulti) routerCounts(now time.Time) map[string]int {
	now = c.evaluationTime(now)
	out := map[string]int{}
	for _, n := range c.routers {
		if n.fresh(now) {
			for row, count := range n.rows {
				out[row.Client.MAC] += count
			}
		}
	}
	return out
}

func (c *PVEMulti) outstandingRouterMAC(except string, mac string) bool {
	for id, n := range c.routers {
		if id != except && n.claims[mac] {
			return true
		}
	}
	return false
}
func (c *PVEMulti) outstandingPVELogicalMAC(mac string) bool {
	for _, n := range c.nodes {
		if n.logicalClaims[mac] {
			return true
		}
	}
	return false
}

type pveMACFact struct {
	eligible int
	disputed bool
}

func (c *PVEMulti) pveClientFacts(now time.Time) map[string]pveMACFact {
	all := c.freshSnapshots(now)
	macs, guests := c.factCounts(all)
	reserved := c.reservedMACs()
	out := map[string]pveMACFact{}
	for i, n := range c.nodes {
		if !all[i].Fresh {
			continue
		}
		for key, mac := range n.nics {
			if mac == "" {
				continue
			}
			f := out[mac]
			if macs[mac] > 1 || reserved[mac] || guests[claimKey{origin: n.scope.Origin, vmid: key.VMID}] > 1 {
				f.disputed = true
			}
			out[mac] = f
		}
		for _, s := range all[i].Slots {
			if s.LogicalClient != nil {
				mac := s.LogicalClient.MAC
				f := out[mac]
				f.eligible++
				out[mac] = f
			}
		}
	}
	return out
}

// PrepareRouter reserves exactly the rows present in the caller's captured
// current generation. Stale captures can emit only a withdrawal, never
// replace newer facts. The serial accepted-inform hook acknowledges that
// exact omission; unknown responses retain previously possible ownership.
func (c *PVEMulti) PrepareRouter(id string, epoch, revision uint64, now time.Time, rows []SwitchClientRow) ([]SwitchClientRow, func(bool)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.routers[id]
	if n == nil || n.epoch != epoch || n.inFlight {
		return nil, func(bool) {}
	}
	now = c.evaluationTime(now)
	sent := map[string]bool{}
	var allowed []SwitchClientRow
	if n.revision == revision && n.fresh(now) && c.clientsReady() {
		counts := c.routerCounts(now)
		pve := c.pveClientFacts(now)
		reserved := c.reservedMACs()
		// Require captured rows to match the observed generation exactly;
		// malformed/partial handoff cannot reserve an unobserved MAC.
		captured := map[SwitchClientRow]int{}
		for _, row := range rows {
			if validSwitchRow(row) {
				captured[row]++
			}
		}
		same := len(captured) == len(n.rows)
		for row, count := range captured {
			if n.rows[row] != count {
				same = false
				break
			}
		}
		if same {
			for _, row := range rows {
				mac := row.Client.MAC
				f := pve[mac]
				if !validSwitchRow(row) || counts[mac] != 1 || f.disputed || f.eligible > 0 || reserved[mac] ||
					c.outstandingRouterMAC(id, mac) || c.outstandingPVELogicalMAC(mac) {
					continue
				}
				sent[mac] = true
				allowed = append(allowed, row)
			}
		}
	}
	additions := 0
	for mac := range sent {
		if !n.claims[mac] {
			additions++
		}
	}
	if len(n.claims)+additions > maxPendingPVEClaims {
		sent = map[string]bool{}
		allowed = nil
	}
	if n.claims == nil {
		n.claims = map[string]bool{}
	}
	for mac := range sent {
		n.claims[mac] = true
	}
	n.sequence++
	n.inFlight = true
	seq := n.sequence
	finish := func(accepted bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		node := c.routers[id]
		if node != nil && node.epoch == epoch && node.sequence == seq && node.inFlight {
			node.inFlight = false
			if accepted {
				node.claims = sent
			}
		}
	}
	return allowed, finish
}

// PrepareGatewayAccounting grants a separate wire reservation for the paired
// gateway's accounting rows. A gateway row is also a topology claim in
// Network, even when it is meant only to carry counters. Sharing its MAC
// with a PVE access port must therefore use the same omission/ACK barrier.
// Gateway accounting and its own Flex FDB are intentionally not exclusive.
func (c *PVEMulti) PrepareGatewayAccounting(id string, epoch uint64, observedAt, now time.Time, rows []telemetry.ConntrackTotal) ([]telemetry.ConntrackTotal, func(bool)) {
	c.mu.Lock()
	defer c.mu.Unlock()
	n := c.routers[id]
	if n == nil || n.epoch != epoch || n.gatewayInFlight {
		return nil, func(bool) {}
	}
	now = c.evaluationTime(now)
	sent := map[string]bool{}
	var allowed []telemetry.ConntrackTotal
	// Keep known PVE guest MACs out of the gateway's accounting table
	// across transient inventory failures or momentarily unavailable slots.
	// Only a new complete inventory for that node can remove this reservation.
	c.freshSnapshots(now)
	reserved := c.reservedMACs()
	blocked := func(mac string) bool {
		if reserved[mac] || c.outstandingPVELogicalMAC(mac) || c.outstandingGatewayMAC(id, mac) {
			return true
		}
		for _, node := range c.nodes {
			if node.gatewayKnown[mac] {
				return true
			}
		}
		return false
	}
	// Ordinary no-sample frames must not clear unrelated live accounting.
	// An explicit empty table is needed only for a potential competing claim
	// (or to drain the bounded pending ledger).
	for mac := range n.gatewayClaims {
		if blocked(mac) {
			allowed = []telemetry.ConntrackTotal{}
			break
		}
	}
	if len(rows) <= telemetry.MaxConntrackBindings && c.clientsReady() && n.fresh(now) && n.observedAt == observedAt {
		counts := map[string]int{}
		for _, row := range rows {
			counts[row.Binding.MAC]++
		}
		for _, row := range rows {
			mac := row.Binding.MAC
			if counts[mac] != 1 || !identity.ValidCompanionMAC(mac) || blocked(mac) {
				continue
			}
			sent[mac] = true
			allowed = append(allowed, row)
		}
	}
	additions := 0
	for mac := range sent {
		if !n.gatewayClaims[mac] {
			additions++
		}
	}
	if len(n.gatewayClaims)+additions > maxPendingPVEClaims {
		sent = map[string]bool{}
		allowed = []telemetry.ConntrackTotal{}
	}
	if n.gatewayClaims == nil {
		n.gatewayClaims = map[string]bool{}
	}
	for mac := range sent {
		n.gatewayClaims[mac] = true
	}
	n.gatewaySequence++
	n.gatewayInFlight = true
	seq := n.gatewaySequence
	return allowed, func(accepted bool) {
		c.mu.Lock()
		defer c.mu.Unlock()
		if cur := c.routers[id]; cur != nil && cur.epoch == epoch && cur.gatewaySequence == seq && cur.gatewayInFlight {
			cur.gatewayInFlight = false
			if accepted && allowed != nil {
				cur.gatewayClaims = sent
			}
		}
	}
}

func (c *PVEMulti) outstandingGatewayMAC(except, mac string) bool {
	for id, n := range c.routers {
		if id != except && n.gatewayClaims[mac] {
			return true
		}
	}
	return false
}
