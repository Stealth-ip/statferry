package main

import (
	"context"
	"log/slog"
	"sync"
	"time"

	"statferry/internal/telemetry"
)

// One optional serial worker runs outside the normal telemetry and inform
// loops. Slow/failed sources omit accounting; they cannot block normal polls.
type accountingSource interface {
	SampleObservedConntrack(context.Context, telemetry.Snapshot, func() bool) (telemetry.ConntrackSample, error)
}
type accountingProof interface {
	VerifyNetworkLAN(context.Context, telemetry.Snapshot) bool
	NetworkLANVerified(time.Time, telemetry.Snapshot) bool
	NetworkLANSessionGeneration(time.Time) uint64
	NetworkLANCounterScope() uint64
}
type accountingWork struct {
	serial   uint64
	snapshot telemetry.Snapshot
	valid    bool
}
type observedAccounting struct {
	mu              sync.Mutex
	wake            chan struct{}
	changed         chan struct{}
	completedSerial uint64
	consumedSerial  uint64
	latest          accountingWork
	output          accountingWork
	rows            []telemetry.ConntrackTotal
	outputEpoch     uint64
	outputScope     uint64
	source          accountingSource
	proof           accountingProof
	totals          *telemetry.ConntrackTotals
	logger          *slog.Logger
	status          string
	lastStatus      map[string]time.Time
}

func newObservedAccounting(source accountingSource, proof accountingProof, maxGap time.Duration, logger *slog.Logger) *observedAccounting {
	return &observedAccounting{source: source, proof: proof, totals: telemetry.NewConntrackTotals(maxGap), wake: make(chan struct{}, 1), changed: make(chan struct{}), logger: logger, lastStatus: map[string]time.Time{}}
}
func (a *observedAccounting) offer(snapshot telemetry.Snapshot, valid bool) {
	a.mu.Lock()
	a.latest = accountingWork{serial: a.latest.serial + 1, snapshot: snapshot, valid: valid}
	a.output = accountingWork{}
	a.rows = nil
	a.outputEpoch = 0
	a.outputScope = 0
	a.signalLocked()
	a.mu.Unlock()
	select {
	case a.wake <- struct{}{}:
	default:
	}
}

// signalLocked broadcasts progress without a lost wakeup between inspecting
// a serial and subscribing. Only the normal worker performs source I/O.
func (a *observedAccounting) signalLocked() {
	close(a.changed)
	a.changed = make(chan struct{})
}
func (a *observedAccounting) finish(serial uint64) {
	a.mu.Lock()
	defer a.mu.Unlock()
	if serial > a.completedSerial {
		a.completedSerial = serial
		a.signalLocked()
	}
}

// awaitScheduledInform is a bounded handoff at the existing gateway timer.
// It neither performs source I/O nor consumes rows. A single anchored bound
// applies even if a new poll supersedes pending work. The caller recomputes
// its snapshot/time and all proof gates after returning.
func (a *observedAccounting) awaitScheduledInform(ctx context.Context, bound time.Duration) {
	if bound <= 0 || ctx.Err() != nil {
		return
	}
	deadline := time.Now().Add(bound)
	timer := time.NewTimer(bound)
	defer timer.Stop()
	for {
		if ctx.Err() != nil || !time.Now().Before(deadline) {
			return
		}
		a.mu.Lock()
		work := a.latest
		age := time.Since(work.snapshot.ObservedAt)
		freshComplete := work.serial != 0 && a.completedSerial == work.serial && a.consumedSerial != work.serial && age >= 0 && age <= 5*time.Second
		changed := a.changed
		a.mu.Unlock()
		if freshComplete {
			return
		}
		select {
		case <-ctx.Done():
			return
		case <-timer.C:
			return
		case <-changed:
		}
	}
}

func (a *observedAccounting) current(serial uint64) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.latest.serial == serial
}

// report runs only on the serial accounting worker. Log bounded category
// transitions and never source identifiers, addresses, tuples, or errors.
func (a *observedAccounting) report(ctx context.Context, state string, count int) {
	if ctx.Err() != nil || a.logger == nil || a.status == state {
		return
	}
	a.status = state
	now := time.Now()
	if last := a.lastStatus[state]; !last.IsZero() && now.Sub(last) < time.Minute {
		return
	}
	a.lastStatus[state] = now
	if state == "comparable totals ready" {
		a.logger.Info("observed accounting status", "state", state, "comparable_clients", count)
	} else {
		a.logger.Info("observed accounting status", "state", state)
	}
}
func (a *observedAccounting) run(ctx context.Context) {
	var previous, previousAuth uint64
	for {
		select {
		case <-ctx.Done():
			return
		case <-a.wake:
		}
		a.mu.Lock()
		work := a.latest
		a.mu.Unlock()
		if work.serial == previous {
			continue
		}
		if work.serial != previous+1 {
			a.totals.Gap()
		}
		previous = work.serial
		func() {
			defer a.finish(work.serial)
			if !work.valid || !a.current(work.serial) {
				a.report(ctx, "source observation unavailable", 0)
				a.totals.Gap()
				return
			}
			epoch := a.proof.NetworkLANSessionGeneration(time.Now())
			if epoch != previousAuth {
				a.totals.Gap()
			}
			previousAuth = epoch
			if epoch == 0 {
				a.report(ctx, "waiting for accepted paired session", 0)
				a.totals.Gap()
				return
			}
			if !a.proof.VerifyNetworkLAN(ctx, work.snapshot) {
				a.report(ctx, "native LAN proof unavailable", 0)
				a.totals.Gap()
				return
			}
			counterScope := a.proof.NetworkLANCounterScope()
			verified := func() bool {
				now := time.Now()
				return ctx.Err() == nil && a.current(work.serial) && a.proof.NetworkLANSessionGeneration(now) == epoch && counterScope != 0 && a.proof.NetworkLANCounterScope() == counterScope && a.proof.NetworkLANVerified(now, work.snapshot)
			}
			if !verified() {
				a.report(ctx, "native LAN proof withdrawn", 0)
				a.totals.Gap()
				return
			}
			sample, err := a.source.SampleObservedConntrack(ctx, work.snapshot, verified)
			if err != nil || !verified() || sample.Scope.LAN != work.snapshot.LANAssociation {
				a.report(ctx, "bounded source evidence unavailable", 0)
				a.totals.Gap()
				return
			}
			rows := a.totals.Observe(sample, counterScope)
			if len(rows) == 0 {
				a.report(ctx, "no comparable adjacent observations", 0)
			} else {
				a.report(ctx, "comparable totals ready", len(rows))
			}
			a.mu.Lock()
			if a.latest.serial == work.serial {
				a.output = work
				a.rows = rows
				a.outputEpoch = epoch
				a.outputScope = counterScope
			} else {
				a.totals.Gap()
			}
			a.mu.Unlock()
		}()
	}
}

// take never blocks on source/network I/O. Emit at most one fresh observation
// per actual source generation, even when the inform cadence is faster.
func (a *observedAccounting) take(now time.Time, snapshot telemetry.Snapshot) []telemetry.ConntrackTotal {
	a.mu.Lock()
	work, rows, epoch, scope := a.output, a.rows, a.outputEpoch, a.outputScope
	if work.serial == 0 || len(rows) == 0 || work.serial != a.latest.serial || snapshot.ObservedAt != work.snapshot.ObservedAt || snapshot.LANAssociation != work.snapshot.LANAssociation ||
		snapshot.Freshness != telemetry.Fresh || now.Before(snapshot.ObservedAt) || now.Sub(snapshot.ObservedAt) > 5*time.Second {
		a.mu.Unlock()
		return nil
	}
	a.output = accountingWork{}
	a.rows = nil
	a.outputEpoch = 0
	a.outputScope = 0
	a.consumedSerial = work.serial
	a.mu.Unlock()
	if !a.current(work.serial) || epoch == 0 || scope == 0 || a.proof.NetworkLANSessionGeneration(now) != epoch || a.proof.NetworkLANCounterScope() != scope || !a.proof.NetworkLANVerified(now, snapshot) {
		return nil
	}
	return rows
}
