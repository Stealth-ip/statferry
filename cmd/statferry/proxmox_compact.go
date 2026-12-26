package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"log/slog"
	"os"
	"sync"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
	"statferry/internal/unifi"
)

type compactNodeKey struct{ source, node string }
type compactDiscoveryResult struct {
	selection proxmox.Discovery
	err       error
}
type compactCandidate struct {
	key      compactNodeKey
	settings config.Config
}
type compactPollResult struct {
	candidate compactCandidate
	inventory proxmox.Inventory
	err       error
}

func discoverCompactPVE(ctx context.Context, c *config.CompactConfig) map[string]compactDiscoveryResult {
	ids := c.PVESourceIDs()
	results := make([]compactDiscoveryResult, len(ids))
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			results[i].selection, results[i].err = proxmox.Discover(ctx, c.Sources[id], c.Polling)
		}(i, id)
	}
	wg.Wait()
	out := map[string]compactDiscoveryResult{}
	for i, id := range ids {
		out[id] = results[i]
	}
	return out
}

func compactPoll(ctx context.Context, settings config.Config, knownMAC string) (proxmox.Inventory, error) {
	adapter, err := proxmox.New(settings.Projection.Binding.SourceID, *settings.Proxmox, settings.Polling)
	if err != nil {
		return proxmox.Inventory{}, err
	}
	defer adapter.Close()
	inv, err := adapter.PollAuthorized(ctx)
	if err == nil {
		err = projection.CheckBridgeIdentity(inv, knownMAC)
	}
	return inv, err
}

func pollCompactCandidates(ctx context.Context, candidates []compactCandidate, metadata map[string]config.PVEInstanceMetadata, onResult func(compactPollResult)) []compactPollResult {
	results := make([]compactPollResult, len(candidates))
	var wg sync.WaitGroup
	for i, c := range candidates {
		wg.Add(1)
		go func(i int, c compactCandidate) {
			defer wg.Done()
			inv, err := compactPoll(ctx, c.settings, metadata[c.settings.Projection.Binding.SourceID].KnownMAC)
			results[i] = compactPollResult{candidate: c, inventory: inv, err: err}
			if onResult != nil {
				onResult(results[i])
			}
		}(i, c)
	}
	wg.Wait()
	return results
}

func compactConfiguredPreflight(c *config.CompactConfig) (config.CompactStateMetadata, []config.Config, error) {
	m, err := c.CompactStatePreflight()
	if err != nil {
		return m, nil, err
	}
	known, err := c.ConfiguredPVEInstances()
	if err != nil {
		return m, nil, err
	}
	_, err = m.PreflightInstances(known)
	return m, known, err
}

func compactCandidates(c *config.CompactConfig, discovery map[string]compactDiscoveryResult, active map[compactNodeKey]*compactInformWorker) ([]compactCandidate, error) {
	var out []compactCandidate
	for _, id := range c.PVESourceIDs() {
		r := discovery[id]
		if r.err != nil || !r.selection.ValidList {
			// An unknown list cannot admit or remove nodes. Only existing workers
			// with independently refreshed exact ACL/status/inventory may continue.
			for k, w := range active {
				if k.source == id {
					out = append(out, compactCandidate{key: k, settings: w.settings})
				}
			}
			continue
		}
		for _, n := range r.selection.Nodes {
			if !n.Eligible {
				continue
			}
			settings, err := c.PVEInstance(id, n.Name)
			if err != nil {
				return nil, err
			}
			out = append(out, compactCandidate{key: compactNodeKey{id, n.Name}, settings: settings})
		}
	}
	return out, nil
}

type compactInformWorker struct {
	settings config.Config
	index    int
	state    *identity.Store
	client   *unifi.Client
	cancel   context.CancelFunc
	done     chan error
}

func (w *compactInformWorker) start(ctx context.Context, logger *slog.Logger) {
	child, cancel := context.WithCancel(ctx)
	w.cancel = cancel
	w.done = make(chan error, 1)
	go func() { w.done <- w.client.Run(child, logger, w.settings.UniFi.InformInterval); close(w.done) }()
}

func (w *compactInformWorker) stop(ctx context.Context, coord *projection.PVEMulti, withdraw bool) error {
	coord.Withdraw(w.index)
	if w.cancel != nil {
		w.cancel()
		<-w.done
	}
	if withdraw && ctx.Err() == nil {
		child, cancel := context.WithTimeout(ctx, 5*time.Second)
		_ = w.client.WithdrawPVE(child)
		cancel()
	}
	return w.state.Close()
}

type compactSupervisor struct {
	config  *config.CompactConfig
	coord   *projection.PVEMulti
	active  map[compactNodeKey]*compactInformWorker
	indexes map[compactNodeKey]int
	lock    *os.File
	logger  *slog.Logger
}

func (s *compactSupervisor) beginStopWorkers(ctx context.Context, keep map[compactNodeKey]bool, withdraw bool, unsafe map[compactNodeKey]bool) func() {
	var wg sync.WaitGroup
	for key, w := range s.active {
		if keep[key] {
			continue
		}
		// Clear all unavailable ownership evidence before any new observation.
		s.coord.Withdraw(w.index)
		delete(s.active, key)
		wg.Add(1)
		go func(w *compactInformWorker, mayWithdraw bool) {
			defer wg.Done()
			if err := w.stop(ctx, s.coord, mayWithdraw); err != nil {
				s.logger.Warn("compact Proxmox worker state close failed")
			}
		}(w, withdraw && !unsafe[key])
	}
	return wg.Wait
}
func (s *compactSupervisor) stopWorkers(ctx context.Context, keep map[compactNodeKey]bool, withdraw bool) {
	s.beginStopWorkers(ctx, keep, withdraw, nil)()
}

func (s *compactSupervisor) openWorker(c compactCandidate, metadata config.PVEInstanceMetadata, inventory proxmox.Inventory) (*compactInformWorker, error) {
	settings := c.settings
	idx, known := s.indexes[c.key]
	if !known {
		var err error
		idx, err = s.coord.AddScope(projection.PVEMultiScope{Binding: settings.Projection.Binding, Origin: metadata.Origin, KnownMAC: metadata.KnownMAC, ParentMAC: metadata.ParentMAC, MaxAge: 2*settings.Polling.Interval + settings.Polling.Timeout})
		if err != nil {
			return nil, err
		}
		s.indexes[c.key] = idx
	}
	if err := s.config.PrepareStateDirectory(settings.UniFi.StateDir); err != nil {
		return nil, err
	}
	p := settings.Projection
	state, err := identity.OpenProjection(settings.UniFi.StateDir, settings.UniFi.InformURL, p.Model, p.Binding.BridgeMAC, p.Binding)
	if err != nil {
		return nil, err
	}
	if e := projection.CheckBridgeIdentity(inventory, state.Current().MAC); e != nil {
		state.Close()
		return nil, e
	}
	freshMeta, e := s.config.CompactStatePreflight()
	if e != nil {
		state.Close()
		return nil, e
	}
	if _, e = freshMeta.InspectInstance(settings); e != nil {
		state.Close()
		return nil, e
	}
	configured, e := s.config.ConfiguredPVEInstances()
	if e != nil {
		state.Close()
		return nil, e
	}
	if _, e = freshMeta.PreflightInstances(append(configured, settings)); e != nil {
		state.Close()
		return nil, e
	}
	s.coord.ReserveKnownMACs(freshMeta.ReservedMACs())
	if err = s.coord.Register(idx, state.Current()); err != nil {
		state.Close()
		return nil, err
	}
	client, err := unifi.NewCoordinatedPVE(state, p.Uplink, func(now time.Time) projection.PVESnapshot { return s.coord.Discovery(idx, now) }, func(now time.Time) (projection.PVESnapshot, func(bool)) {
		snap, finish, _ := s.coord.Prepare(idx, now)
		return snap, finish
	})
	if err != nil {
		state.Close()
		return nil, err
	}
	return &compactInformWorker{settings: settings, index: idx, state: state, client: client}, nil
}

func (s *compactSupervisor) reconcile(ctx context.Context) error {
	discovery := discoverCompactPVE(ctx, s.config)
	for _, r := range discovery {
		if r.err != nil {
			s.logger.Warn("compact Proxmox membership discovery unavailable; retaining only independently confirmed workers")
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	candidates, err := compactCandidates(s.config, discovery, s.active)
	if err != nil {
		return err
	}
	if len(candidates) > config.MaxPVEInstances {
		// Never choose the first eight. Only already-active nodes with current
		// independent proofs may continue; no new identity admission on overflow.
		s.logger.Warn("compact Proxmox node admission limit exceeded; refusing new nodes", "eligible_nodes", len(candidates))
		filtered := candidates[:0]
		for _, c := range candidates {
			if s.active[c.key] != nil {
				filtered = append(filtered, c)
			}
		}
		candidates = filtered
	}
	// Revalidate every known binding, including dormant aliases/collisions,
	// before any new state directory or inform can be created this round.
	stateMeta, configured, err := compactConfiguredPreflight(s.config)
	if err != nil {
		return err
	}
	all := append([]config.Config(nil), configured...)
	for _, c := range candidates {
		all = append(all, c.settings)
	}
	metadata, err := stateMeta.PreflightInstances(all)
	if err != nil {
		return err
	}
	s.coord.ReserveKnownMACs(stateMeta.ReservedMACs())
	desired := map[compactNodeKey]bool{}
	for _, c := range candidates {
		desired[c.key] = true
	}
	defer s.beginStopWorkers(ctx, desired, true, nil)()
	// Existing workers receive each fresh result immediately, not after a
	// slow sibling's inventory finishes. The map is immutable until this
	// bounded cohort returns; the coordinator serializes concurrent facts.
	var observationMu sync.Mutex
	var observationErr error
	results := pollCompactCandidates(ctx, candidates, metadata, func(r compactPollResult) {
		w := s.active[r.candidate.key]
		if w == nil {
			return
		}
		if r.err != nil {
			if errors.Is(r.err, projection.ErrBridgeIdentityConflict) && w.cancel != nil {
				w.cancel()
			}
			s.coord.Withdraw(w.index)
			return
		}
		if _, err := s.coord.Observe(w.index, r.inventory, time.Now()); err != nil {
			s.coord.Withdraw(w.index)
			if !errors.Is(err, projection.ErrInventory) {
				observationMu.Lock()
				observationErr = errors.Join(observationErr, err)
				observationMu.Unlock()
			}
		}
	})
	if observationErr != nil {
		return observationErr
	}
	if ctx.Err() != nil {
		return nil
	}
	now := time.Now()
	keep := map[compactNodeKey]bool{}
	unsafe := map[compactNodeKey]bool{}
	var fresh []compactPollResult
	for _, r := range results {
		maxAge := 2*r.candidate.settings.Polling.Interval + r.candidate.settings.Polling.Timeout
		if (pveInitialPoll{inventory: r.inventory, err: r.err}).fresh(now, maxAge) {
			keep[r.candidate.key] = true
			fresh = append(fresh, r)
		} else {
			if errors.Is(r.err, projection.ErrBridgeIdentityConflict) {
				unsafe[r.candidate.key] = true
				s.logger.Warn("compact Proxmox device identity conflict; stopping without further inform")
			} else {
				s.logger.Warn("compact Proxmox node inventory unavailable")
			}
		}
	}
	// Stop failed/disappeared workers and attempt bounded empty informs before
	// admitting new nodes. A failed omission retains old claims in coordinator.
	defer s.beginStopWorkers(ctx, keep, true, unsafe)()
	if ctx.Err() != nil {
		return nil
	}
	if len(fresh) == 0 {
		s.logger.Warn("no fresh compact Proxmox nodes admitted; verify scoped API access and node status")
		return nil
	}
	if s.lock == nil {
		s.lock, err = s.config.LockCompactRoot()
		if err != nil {
			return err
		}
		// Re-check after acquiring the root lock, before creating any identity.
		stateMeta, configured, err = compactConfiguredPreflight(s.config)
		if err != nil {
			return err
		}
		all = append([]config.Config(nil), configured...)
		for _, r := range fresh {
			all = append(all, r.candidate.settings)
		}
		metadata, err = stateMeta.PreflightInstances(all)
		if err != nil {
			return err
		}
		s.coord.ReserveKnownMACs(stateMeta.ReservedMACs())
	}
	// Complete the bounded fresh cohort before starting new inform workers.
	// Existing workers continue to send their old fresh snapshots while source
	// polls run, and latest ownership conflict facts are applied on each Observe.
	var start []*compactInformWorker
	for _, r := range fresh {
		c := r.candidate
		if !(pveInitialPoll{inventory: r.inventory}).fresh(time.Now(), 2*c.settings.Polling.Interval+c.settings.Polling.Timeout) {
			if w := s.active[c.key]; w != nil {
				s.coord.Withdraw(w.index)
			}
			continue
		}
		w := s.active[c.key]
		newlyActivated := w == nil
		if w == nil {
			w, err = s.openWorker(c, metadata[c.settings.Projection.Binding.SourceID], r.inventory)
			if err != nil {
				s.logger.Warn("compact Proxmox node identity activation unavailable", "reason", err.Error())
				continue
			}
			s.active[c.key] = w
		} else {
			select {
			case <-w.done:
				s.coord.Withdraw(w.index)
				_ = w.stop(ctx, s.coord, false)
				delete(s.active, c.key)
				s.logger.Warn("compact Proxmox inform worker stopped; retrying on next authorized poll")
				continue
			default:
			}
		}
		if !newlyActivated {
			continue
		}
		if _, err = s.coord.Observe(w.index, r.inventory, time.Now()); err != nil {
			s.coord.Withdraw(w.index)
			_ = w.stop(ctx, s.coord, false)
			delete(s.active, c.key)
			if !errors.Is(err, projection.ErrInventory) {
				return err
			}
			continue
		}
		start = append(start, w)
	}
	for _, w := range start {
		w.start(ctx, s.logger)
	}
	return nil
}

func runCompactPVE(ctx context.Context, c *config.CompactConfig, logger *slog.Logger, version string) error {
	if !c.SupportsPVECompact() {
		return errors.New("compact runtime currently supports Proxmox-only sources without ownership policy")
	}
	s := compactSupervisor{config: c, coord: projection.NewDynamicPVEMulti(), active: map[compactNodeKey]*compactInformWorker{}, indexes: map[compactNodeKey]int{}, logger: logger}
	defer func() {
		s.stopWorkers(ctx, nil, false)
		if s.lock != nil {
			s.lock.Close()
		}
	}()
	if _, _, err := compactConfiguredPreflight(c); err != nil {
		return err
	}
	logger.Info("service started", "mode", "compact-proxmox", "version", version)
	for ctx.Err() == nil {
		next := time.Now().Add(c.Polling.Interval)
		if err := s.reconcile(ctx); err != nil {
			return err
		}
		if !waitPVEInterval(ctx, max(time.Until(next), time.Millisecond)) {
			break
		}
	}
	return nil
}

func runCompactPVEDoctor(ctx context.Context, c *config.CompactConfig, out io.Writer) int {
	if !c.SupportsPVECompact() {
		fmt.Fprintln(out, "FAIL Compact doctor currently supports Proxmox-only sources without ownership policy; use -check.")
		return 1
	}
	meta, known, err := compactConfiguredPreflight(c)
	if err != nil {
		fmt.Fprintln(out, "FAIL", err.Error())
		return 1
	}
	discovery := discoverCompactPVE(ctx, c)
	failed := false
	for _, id := range c.PVESourceIDs() {
		r := discovery[id]
		if r.err != nil {
			fmt.Fprintln(out, "FAIL Proxmox source discovery unavailable")
			failed = true
			continue
		}
		eligible := 0
		for _, n := range r.selection.Nodes {
			if n.Eligible {
				eligible++
			}
		}
		fmt.Fprintf(out, "INFO Proxmox discovery: %d eligible, %d unavailable or denied nodes\n", eligible, len(r.selection.Nodes)-eligible)
		for _, n := range r.selection.Nodes {
			if n.Eligible {
				continue
			}
			if c.Sources[id].PVEFilter() == nil && errors.Is(n.Err, proxmox.ErrDenied) {
				fmt.Fprintln(out, "WARN Node excluded by token audit scope")
			} else {
				failed = true
			}
		}
	}
	candidates, err := compactCandidates(c, discovery, nil)
	if err != nil || len(candidates) == 0 || len(candidates) > config.MaxPVEInstances {
		fmt.Fprintln(out, "FAIL Compact Proxmox requires 1 to 8 admitted nodes; no guest inventory read.")
		return 1
	}
	for _, c := range candidates {
		known = append(known, c.settings)
	}
	metadata, err := meta.PreflightInstances(known)
	if err != nil {
		fmt.Fprintln(out, "FAIL", err.Error())
		return 1
	}
	for i, r := range pollCompactCandidates(ctx, candidates, metadata, nil) {
		if r.err != nil {
			fmt.Fprintf(out, "FAIL Proxmox node %d inventory unavailable\n", i+1)
			failed = true
			continue
		}
		nics := 0
		for _, g := range r.inventory.Guests {
			nics += len(g.NICs)
		}
		fmt.Fprintf(out, "PASS Proxmox node %d: %d visible guests, %d configured NICs on selected bridges\n", i+1, len(r.inventory.Guests), nics)
	}
	fmt.Fprintln(out, "INFO Read-only scoped discovery and inventory; no state write, controller connection, inform or adoption. Identity writability/locking and native UI acceptance are not proven.")
	if failed {
		return 1
	}
	return 0
}
