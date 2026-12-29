package routeros

import (
	"context"
	"slices"
	"sync"

	"statferry/internal/telemetry"
)

// conntrackCapture retains one exact, ephemeral candidate set from the current
// normal FDB/ARP poll, never raw flow records. Starting another poll invalidates
// it even if that poll subsequently fails. A candidate is consumed at most once.
type conntrackCapture struct {
	mu     sync.Mutex
	epoch  uint64
	input  conntrackInput
	reader conntrackReader
}

func (c *conntrackCapture) invalidate() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.epoch++
	c.input = conntrackInput{}
}
func (c *conntrackCapture) capture(input conntrackInput) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.input = input
}
func (c *conntrackCapture) consume(sample telemetry.Snapshot) (conntrackInput, uint64, bool) {
	c.mu.Lock()
	defer c.mu.Unlock()
	input, epoch := c.input, c.epoch
	c.input = conntrackInput{}
	ok := sample.Freshness == telemetry.Fresh && !input.at.IsZero() && sample.ObservedAt == input.at && sample.LANAssociation == input.scope.LAN && len(input.bindings) > 0
	if ok {
		for _, b := range input.bindings {
			if b.Evidence == telemetry.ConntrackConfigured && !slices.Contains(sample.ConfiguredAccountingBindings, b) {
				ok = false
				break
			}
		}
	}
	return input, epoch, ok
}
func (c *conntrackCapture) current(epoch uint64) bool {
	c.mu.Lock()
	defer c.mu.Unlock()
	return c.epoch == epoch
}

// EnableObservedConntrackCapture enables only reuse of current normal source
// evidence. It does not perform any connection-table requests. This must be
// configured before Run, only for compact paired RouterOS with native VLAN 1.
func (c *Collector) EnableObservedConntrackCapture() error {
	if c.observedConntrack != nil || c.switchOnly || c.autoMapping == nil || c.companion == nil || !c.compactLANAssociation || !c.bridgeClientEvidenceOnly || c.wiredClients.UntaggedVLAN != 1 || c.wanLeaseSource == "" {
		return errConntrackEvidence
	}
	reader, err := newConntrackReader()
	if err != nil {
		return errConntrackEvidence
	}
	c.observedConntrack = &conntrackCapture{reader: reader}
	return nil
}

// SampleObservedConntrack consumes the current source candidate only after a
// caller-supplied independently verified native proof. It rechecks the gate
// after the bounded read and discards any result invalidated by a newer poll.
// The normal collector remains unaffected by optional errors or unsupported
// runtime evidence. No raw flow fields are persisted or logged.
func (c *Collector) SampleObservedConntrack(ctx context.Context, snapshot telemetry.Snapshot, verified func() bool) (telemetry.ConntrackSample, error) {
	capture := c.observedConntrack
	if capture == nil || verified == nil {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	input, epoch, ok := capture.consume(snapshot)
	if !ok || !verified() || !capture.current(epoch) {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	sample, err := capture.reader.poll(ctx, c, input)
	if err != nil || !capture.current(epoch) || !verified() {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	return sample, nil
}
