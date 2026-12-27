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
)

// One lifecycle per configured RouterOS source. Initial read-only mapping
// failures are retried independently; the immutable-state gate is shared.
func runCompactRouterOSWorker(ctx context.Context, settings config.Config, companion *config.Config, root *compactIdentityRoot, logger *slog.Logger, version string) error {
	for ctx.Err() == nil {
		var identityErr error
		opener := func(settings config.Config, mac string, mappedAt time.Time) (*identity.Store, error) {
			// A supplied device identity must exactly match the explicit
			// immutable compact declaration; never infer a physical MAC.
			if mac != settings.Projection.Binding.DeviceMAC {
				identityErr = config.ErrCompactState
				return nil, identityErr
			}
			state, _, err := root.open(settings, nil, func() bool {
				now := time.Now()
				return ctx.Err() == nil && !mappedAt.IsZero() && !now.Before(mappedAt) && now.Sub(mappedAt) <= settings.Polling.Interval+settings.Polling.Timeout
			})
			if !errors.Is(err, projection.ErrInventory) && !errors.Is(err, errCompactDeviceAdmission) {
				identityErr = err
			}
			return state, err
		}
		var err error
		if settings.Mode == config.ModeSwitchOnly {
			err = runSwitchOnlyWithOpener(ctx, settings, logger, false, version, opener, root.coord)
		} else {
			err = runCompactRouterGateway(ctx, settings, companion, root.coord, logger, version, opener)
		}
		root.coord.MarkRouterAttempt(settings.Projection.Binding.SourceID)
		if companion != nil {
			root.coord.MarkRouterAttempt(companion.Projection.Binding.SourceID)
		}
		if ctx.Err() != nil {
			return nil
		}
		if identityErr != nil {
			return identityErr
		}
		if errors.Is(err, config.ErrCompactState) {
			return err
		}
		if err != nil {
			logger.Warn("compact RouterOS source unavailable; retrying independently")
		} else {
			logger.Warn("compact RouterOS worker stopped; retrying independently")
		}
		if !waitPVEInterval(ctx, settings.Polling.Interval) {
			break
		}
	}
	return nil
}

func runCompactRouterGateway(ctx context.Context, settings config.Config, companion *config.Config, coord *projection.PVEMulti, logger *slog.Logger, version string, opener func(config.Config, string, time.Time) (*identity.Store, error)) (resultErr error) {
	discovery, err := openRouterOS(settings.RouterOS, settings.Polling, nil, nil)
	if err != nil {
		return err
	}
	bridge := ""
	if settings.Companion != nil && settings.Companion.WiredClients != nil {
		bridge = settings.Companion.WiredClients.Bridge
	}
	mapping, err := discovery.DiscoverAutoMapping(ctx, bridge)
	mappedAt := time.Now()
	discovery.Close()
	if err != nil {
		return err
	}
	if companion != nil {
		if settings.Companion == nil {
			return config.ErrCompactState
		}
		copy := *settings.Companion
		settings.Companion = &copy
		if copy.WiredClients != nil {
			w := *copy.WiredClients
			w.Bridge = mapping.Bridge()
			settings.Companion.WiredClients = &w
		}
		if err := mapping.ValidateCompanion(settings.Companion.Ports); err != nil {
			return err
		}
	}
	settings.Ports = mapping.Ports(companion != nil)
	if ctx.Err() != nil {
		return nil
	}
	state, err := opener(settings, "", mappedAt)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, state.Close()) }()
	if companion != nil {
		settings.Companion.LogicalUplink = &config.LogicalUplink{GatewayMAC: state.Current().MAC, CompanionMAC: companion.Projection.Binding.DeviceMAC}
	}
	if err = selectAutomaticWANSlot(state, &settings); err != nil {
		return errors.Join(config.ErrCompactState, err)
	}
	if companion == nil {
		return runMeasured(ctx, settings, state, logger, false, &mapping, version)
	}
	companionState, err := opener(*companion, companion.Projection.Binding.DeviceMAC, mappedAt)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, companionState.Close()) }()
	if companionState.Current().MAC != settings.Companion.MAC || companionState.Current().MAC == state.Current().MAC {
		return config.ErrCompactState
	}
	return runMeasuredPrepared(ctx, settings, state, companionState, coord, logger, false, &mapping, version)
}

func runCompactRuntime(ctx context.Context, c *config.CompactConfig, logger *slog.Logger, version string) error {
	if !c.SupportsCompactRuntime() {
		return errors.New("compact runtime configuration not supported")
	}
	root := &compactIdentityRoot{config: c, coord: projection.NewDynamicPVEMulti()}
	defer root.close()
	if _, err := root.preflight(nil); err != nil {
		return err
	}
	// Translate every static source before any worker contacts its API, and
	// keep the global state gate available to dynamically discovered PVE nodes.
	var routers []config.Config
	var companions []*config.Config
	for _, id := range c.RouterOSSourceIDs() {
		s, err := c.RouterOSInstance(id)
		if err != nil {
			return err
		}
		routers = append(routers, s)
		var companion *config.Config
		if s.Companion != nil {
			p, err := c.RouterOSCompanionInstance(id, s)
			if err != nil {
				return err
			}
			companion = &p
		}
		companions = append(companions, companion)
	}
	var wiredSources []string
	for i, r := range routers {
		if r.Switch != nil && r.Switch.WiredClients != nil {
			wiredSources = append(wiredSources, r.Projection.Binding.SourceID)
		}
		if r.Companion != nil && r.Companion.WiredClients != nil {
			wiredSources = append(wiredSources, companions[i].Projection.Binding.SourceID)
		}
	}
	if err := root.coord.ConfigureClientOwnership(c.PreferPVEClients(), wiredSources, len(c.PVESourceIDs()) > 0); err != nil {
		return err
	}
	child, cancel := context.WithCancel(ctx)
	defer cancel()
	count := len(routers)
	if len(c.PVESourceIDs()) > 0 {
		count++
	}
	results := make(chan error, count)
	logger.Info("service started", "mode", "compact-sources", "version", version, "routeros_sources", len(routers), "proxmox_sources", len(c.PVESourceIDs()))
	if len(c.PVESourceIDs()) > 0 {
		go func() { results <- runCompactPVEWorker(child, c, root, logger.With("source_kind", "proxmox")) }()
	}
	for i, s := range routers {
		go func(i int, s config.Config) {
			results <- runCompactRouterOSWorker(child, s, companions[i], root, logger.With("source_kind", "routeros", "source_index", i+1), version)
		}(i, s)
	}
	var err error
	for i := 0; i < count; i++ {
		if e := <-results; e != nil {
			err = errors.Join(err, e)
			cancel()
		}
	}
	if ctx.Err() != nil {
		return nil
	}
	return err
}

// Source-only compact doctor preserves the read-only/no-inform contract. It
// does not connect to the controller or create a root lock/state directory.
func runCompactDoctor(ctx context.Context, c *config.CompactConfig, out io.Writer) int {
	if !c.SupportsCompactRuntime() {
		fmt.Fprintln(out, "FAIL Compact doctor configuration not supported.")
		return 1
	}
	if _, _, err := compactConfiguredPreflight(c); err != nil {
		fmt.Fprintln(out, "FAIL", err.Error())
		return 1
	}
	type result struct {
		out  bytes.Buffer
		code int
	}
	ids := c.RouterOSSourceIDs()
	count := len(ids)
	if len(c.PVESourceIDs()) > 0 {
		count++
	}
	results := make([]result, count)
	var wg sync.WaitGroup
	for i, id := range ids {
		wg.Add(1)
		go func(i int, id string) {
			defer wg.Done()
			r := &results[i]
			settings, err := c.RouterOSInstance(id)
			if err != nil {
				fmt.Fprintln(&r.out, "FAIL Compact RouterOS source configuration unavailable")
				r.code = 1
				return
			}
			collector, err := openRouterOS(settings.RouterOS, settings.Polling, nil, nil)
			if err != nil {
				fmt.Fprintln(&r.out, "FAIL Compact RouterOS diagnostic initialization unavailable")
				r.code = 1
				return
			}
			defer collector.Close()
			if settings.Switch != nil && settings.Switch.WiredClients != nil || settings.Companion != nil && settings.Companion.WiredClients != nil {
				collector.UseBridgeClientEvidenceOnly()
			}
			fmt.Fprintf(&r.out, "INFO RouterOS source %d\n", i+1)
			if settings.ClientAccounting == config.ClientAccountingConntrackObserved {
				fmt.Fprintln(&r.out, "INFO Optional conntrack observed accounting configured: HTTPS username/password and trust file access validated locally; runtime native LAN proof, View Only role and accounting acceptance not established; no connection rows queried.")
			}
			for _, check := range collector.Diagnose(ctx, settings) {
				fmt.Fprintf(&r.out, "%s %s\n", check.Status, check.Message)
				if check.Status == "FAIL" {
					r.code = 1
				}
			}
		}(i, id)
	}
	if len(c.PVESourceIDs()) > 0 {
		wg.Add(1)
		go func() { defer wg.Done(); r := &results[len(ids)]; r.code = runCompactPVEDoctor(ctx, c, &r.out) }()
	}
	wg.Wait()
	code := 0
	for _, r := range results {
		fmt.Fprint(out, r.out.String())
		if r.code != 0 {
			code = 1
		}
	}
	fmt.Fprintln(out, "INFO Compact source-only preflight; no controller connection, inform, adoption, state creation, or source changes.")
	return code
}
