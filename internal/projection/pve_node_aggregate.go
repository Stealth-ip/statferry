package projection

import (
	"math"
	"time"

	"statferry/internal/proxmox"
)

// Only publish current native cumulative samples. Reject rollback, altered
// samples at the same timestamp and the first sample after a counter reset
// or different boot epoch. The controller derives its own graph rates.
func (p *PVE) observeAggregate(s *proxmox.NodeAggregate, now time.Time) {
	if !s.Fresh(now) || p.binding.Bridge == "" || p.uplinkConflict {
		p.aggregateAccepted = false
		return
	}
	prev := p.aggregateBaseline
	if prev != nil && s.At.Before(prev.At) {
		p.aggregateAccepted = false
		return
	}
	if prev != nil && s.At.Equal(prev.At) {
		if *s != *prev {
			p.aggregateAccepted = false
		}
		if p.aggregateAccepted {
			copy := *s
			p.nodeAggregate = &copy
		}
		return
	}
	copy := *s
	p.aggregateBaseline = &copy
	p.aggregateAccepted = true
	if prev != nil && (s.RXBytes < prev.RXBytes || s.TXBytes < prev.TXBytes ||
		math.Abs(float64(s.UptimeSeconds)-float64(prev.UptimeSeconds)-s.At.Sub(prev.At).Seconds()) > 4) {
		p.aggregateAccepted = false
		return
	}
	p.nodeAggregate = &copy
}
