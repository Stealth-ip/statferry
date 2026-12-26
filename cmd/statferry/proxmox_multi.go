package main

import (
	"bytes"
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"sync"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
	"statferry/internal/source"
	"statferry/internal/unifi"
)

type pveMultiWorker struct {
	settings config.Config
	adapter  source.Poller[proxmox.Inventory]
	coord    *projection.PVEMulti
	index    int
	logger   *slog.Logger
	state    *identity.Store
	client   *unifi.Client
}

type pveInitialPoll struct {
	inventory proxmox.Inventory
	err       error
}

// A bounded initial read cohort finishes before even the first inform. A
// failed source does not delay or prevent subsequent healthy-node polling.
func runProxmoxMulti(ctx context.Context, settings config.Config, logger *slog.Logger, version string) (resultErr error) {
	metadata, err := config.MultiPVEPreflight(settings.Instances)
	if err != nil {
		return err
	}
	scopes := make([]projection.PVEMultiScope, len(metadata))
	for i, m := range metadata {
		s := settings.Instances[i]
		scopes[i] = projection.PVEMultiScope{Binding: s.Projection.Binding, Origin: m.Origin, KnownMAC: m.KnownMAC, ParentMAC: m.ParentMAC, MaxAge: 2*s.Polling.Interval + s.Polling.Timeout}
	}
	coord, err := projection.NewPVEMulti(scopes)
	if err != nil {
		return err
	}
	workers := make([]*pveMultiWorker, 0, len(scopes))
	defer func() {
		for _, w := range workers {
			w.adapter.Close()
			if w.state != nil {
				resultErr = errors.Join(resultErr, w.state.Close())
			}
		}
	}()
	for i, instance := range settings.Instances {
		adapter, err := openProxmox(instance)
		if err != nil {
			return err
		}
		workers = append(workers, &pveMultiWorker{settings: instance, adapter: adapter, coord: coord, index: i, logger: logger.With("instance", i+1)})
	}
	initial := make([]pveInitialPoll, len(workers))
	var cohort sync.WaitGroup
	for i, w := range workers {
		cohort.Add(1)
		go func() { defer cohort.Done(); initial[i].inventory, initial[i].err = w.poll(ctx) }()
	}
	cohort.Wait()
	if ctx.Err() != nil {
		return nil
	}
	for i, w := range workers {
		r := initial[i]
		if r.err != nil && w.settings.Projection.Binding.BridgeMAC != "" {
			w.logger.Warn("Proxmox initial inventory unavailable; identity activation deferred", "reason", r.err.Error())
			continue
		}
		if err := w.activate(r); err != nil {
			if errors.Is(err, projection.ErrInventory) && w.state == nil {
				w.logger.Warn("Proxmox initial inventory expired during startup cohort; identity activation deferred")
				continue
			}
			return err
		}
	}
	logger.Info("service started", "telemetry", "logical-inventory+optional-qemu-tap", "mode", "proxmox-multi", "instances", len(workers), "version", version)
	var run sync.WaitGroup
	failures := make(chan error, len(workers))
	for _, w := range workers {
		run.Add(1)
		go func() {
			defer run.Done()
			if err := w.run(ctx); err != nil {
				w.coord.Withdraw(w.index)
				w.logger.Error("Proxmox instance stopped", "reason", err.Error())
				failures <- err
			}
		}()
	}
	run.Wait()
	close(failures)
	if ctx.Err() != nil {
		return nil
	}
	for err := range failures {
		resultErr = errors.Join(resultErr, err)
	}
	if resultErr == nil {
		resultErr = errors.New("all Proxmox instances stopped")
	}
	return resultErr
}

func (w *pveMultiWorker) poll(ctx context.Context) (proxmox.Inventory, error) {
	inv, err := w.adapter.Poll(ctx)
	if err == nil {
		err = projection.CheckBridgeIdentity(inv, w.settings.Projection.Binding.BridgeMAC)
	}
	return inv, err
}

func (r pveInitialPoll) fresh(now time.Time, maxAge time.Duration) bool {
	return r.err == nil && !r.inventory.ObservedAt.IsZero() &&
		!now.Before(r.inventory.ObservedAt) && now.Sub(r.inventory.ObservedAt) <= maxAge
}

func (w *pveMultiWorker) activate(initial pveInitialPoll) error {
	p := w.settings.Projection
	maxAge := 2*w.settings.Polling.Interval + w.settings.Polling.Timeout
	// A slow sibling's initial poll may outlast this instance's freshness
	// window. Never open/create a declared bridge identity on stale proof.
	if p.Binding.BridgeMAC != "" && !initial.fresh(time.Now(), maxAge) {
		return projection.ErrInventory
	}
	state, err := identity.OpenProjection(w.settings.UniFi.StateDir, w.settings.UniFi.InformURL, p.Model, p.Binding.BridgeMAC, p.Binding)
	if err != nil {
		return err
	}
	w.state = state
	if err = w.coord.Register(w.index, state.Current()); err != nil {
		return err
	}
	if initial.fresh(time.Now(), maxAge) {
		if _, err = w.coord.Observe(w.index, initial.inventory, time.Now()); err != nil {
			if !errors.Is(err, projection.ErrInventory) {
				return err
			}
			w.coord.Withdraw(w.index)
		}
	}
	var last projection.PVEMultiReport
	w.client, err = unifi.NewCoordinatedPVE(state, p.Uplink, func(now time.Time) projection.PVESnapshot { return w.coord.Discovery(w.index, now) }, func(now time.Time) (projection.PVESnapshot, func(bool)) {
		snapshot, finish, report := w.coord.Prepare(w.index, now)
		if report != last {
			if report != (projection.PVEMultiReport{}) {
				w.logger.Warn("Proxmox multi-host logical ownership restricted", "conflicting_slots", report.ConflictingSlots, "waiting_for_withdrawal", report.WaitingForWithdrawal, "pending_claim_limit", report.PendingLimit)
			} else {
				w.logger.Info("Proxmox multi-host logical ownership restrictions cleared")
			}
			last = report
		}
		return snapshot, finish
	})
	return err
}

func waitPVEInterval(ctx context.Context, interval time.Duration) bool {
	timer := time.NewTimer(interval)
	defer timer.Stop()
	select {
	case <-ctx.Done():
		return false
	case <-timer.C:
		return true
	}
}

func (w *pveMultiWorker) run(ctx context.Context) error {
	// An explicitly declared bridge identity is not created or informed until
	// its own complete conflict-free initial poll succeeds.
	for w.client == nil && waitPVEInterval(ctx, w.settings.Polling.Interval) {
		inv, err := w.poll(ctx)
		if ctx.Err() != nil {
			return nil
		}
		if err != nil {
			continue
		}
		if err = w.activate(pveInitialPoll{inventory: inv}); err != nil {
			if errors.Is(err, projection.ErrInventory) && w.state == nil {
				continue
			}
			return err
		}
		w.logger.Info("Proxmox deferred instance activated")
	}
	if ctx.Err() != nil {
		return nil
	}
	runCtx, cancel := context.WithCancel(ctx)
	defer cancel()
	done := make(chan error, 1)
	go func() {
		done <- w.pollLoop(runCtx)
		cancel()
	}()
	err := w.client.Run(runCtx, w.logger, w.settings.UniFi.InformInterval)
	cancel()
	return errors.Join(err, <-done)
}

func (w *pveMultiWorker) pollLoop(ctx context.Context) error {
	failed := false
	last := projection.PVEReport{}
	// Initial cohort was already polled; wait one interval before refresh.
	for waitPVEInterval(ctx, w.settings.Polling.Interval) {
		inv, err := w.adapter.Poll(ctx)
		if ctx.Err() != nil {
			return nil
		}
		var report projection.PVEReport
		if err == nil {
			report, err = w.coord.Observe(w.index, inv, time.Now())
			if err != nil && !errors.Is(err, projection.ErrInventory) {
				w.coord.Withdraw(w.index)
				return err
			}
		}
		if err != nil {
			w.coord.Withdraw(w.index)
			if !failed {
				w.logger.Warn("Proxmox inventory unavailable", "reason", err.Error())
			}
			failed = true
			continue
		}
		if failed {
			w.logger.Info("Proxmox inventory resumed")
		}
		failed = false
		if report != last {
			w.logger.Info("Proxmox current guest slot report", "unassigned_nics", report.Overflow, "conflicting_nics", report.Conflicts)
			last = report
		}
	}
	return nil
}

func runProxmoxMultiDoctor(ctx context.Context, settings config.Config, out io.Writer) int {
	type result struct {
		output bytes.Buffer
		status int
	}
	results := make([]result, len(settings.Instances))
	var group sync.WaitGroup
	for i, instance := range settings.Instances {
		group.Add(1)
		go func() { defer group.Done(); results[i].status = runProxmoxDoctor(ctx, instance, &results[i].output) }()
	}
	group.Wait()
	code := 0
	for i, r := range results {
		fmt.Fprintf(out, "INFO Proxmox instance %d of %d\n", i+1, len(results))
		fmt.Fprint(out, r.output.String())
		if r.status != 0 {
			code = 1
		}
	}
	fmt.Fprintln(out, "INFO Independent source preflight does not establish cross-host logical ownership, migration handoff or controller acceptance.")
	return code
}
