package projection

import (
	"time"

	"statferry/internal/identity"
	"statferry/internal/proxmox"
)

// UpdateLLDP stores optional facts but not a fallback. A repeated scrape
// cannot refresh its own age; a withdrawn or older sample cannot reappear.
func (c *PVEMulti) UpdateLLDP(index int, sample proxmox.LLDPObservation, now time.Time) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if index < 0 || index >= len(c.nodes) {
		return
	}
	n := &c.nodes[index]
	if !n.scope.ObserveLLDP || n.layout == nil {
		return
	}
	if !sample.Fresh(now) || !identity.ValidCompanionMAC(sample.ChassisMAC) || sample.ChassisMAC == n.scope.KnownMAC ||
		sample.SnapshotAt.Before(n.lastLLDPAt) || (sample.SnapshotAt.Equal(n.lastLLDPAt) && sample != n.lldp) {
		n.lldp = proxmox.LLDPObservation{}
		return
	}
	n.lastLLDPAt = sample.SnapshotAt
	n.lldp = sample
}
