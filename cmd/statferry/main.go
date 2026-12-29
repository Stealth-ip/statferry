package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"log/slog"
	"os"
	"os/signal"
	"sync"
	"syscall"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/ipfix"
	"statferry/internal/iptoasn"
	"statferry/internal/projection"
	"statferry/internal/routeros"
	"statferry/internal/telemetry"
	"statferry/internal/unifi"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if code := run(ctx, os.Args[1:], os.Stdout, os.Stderr); code != 0 {
		os.Exit(code)
	}
}

func run(ctx context.Context, args []string, stdout, stderr io.Writer) int {
	const usage = "Usage: statferry -version | statferry -config FILE [-check | -doctor | -migration-plan OLD | -migration-import OLD | -init-companion | -synthetic | -compare-snmp | -inspect-ports | -trace-port-speed] [-report-wan-media]"
	version := runningVersion()
	if len(args) == 1 && args[0] == "-version" {
		fmt.Fprintln(stdout, version)
		return 0
	}
	flags := flag.NewFlagSet("statferry", flag.ContinueOnError)
	flags.SetOutput(io.Discard)
	path := flags.String("config", "", "")
	check := flags.Bool("check", false, "")
	doctor := flags.Bool("doctor", false, "")
	initCompanion := flags.Bool("init-companion", false, "")
	synthetic := flags.Bool("synthetic", false, "")
	compareSNMP := flags.Bool("compare-snmp", false, "")
	inspect := flags.Bool("inspect-ports", false, "")
	reportWANMedia := flags.Bool("report-wan-media", false, "")
	tracePortSpeed := flags.Bool("trace-port-speed", false, "")
	var migrationPlan, migrationImport migrationPaths
	flags.Var(&migrationPlan, "migration-plan", "")
	flags.Var(&migrationImport, "migration-import", "")
	parseErr := flags.Parse(args)
	if errors.Is(parseErr, flag.ErrHelp) {
		fmt.Fprintln(stdout, usage)
		return 0
	}
	modes := 0
	for _, enabled := range []bool{*initCompanion, *check, *doctor, *synthetic, *compareSNMP, *inspect, len(migrationPlan) > 0, len(migrationImport) > 0} {
		if enabled {
			modes++
		}
	}
	if parseErr != nil || *path == "" || flags.NArg() != 0 || modes > 1 || ((*tracePortSpeed || *reportWANMedia) && modes != 0) {
		fmt.Fprintln(stderr, usage)
		return 2
	}
	if len(migrationPlan) > 0 {
		return runCompactMigration(ctx, *path, migrationPlan, false, stdout)
	}
	if len(migrationImport) > 0 {
		return runCompactMigration(ctx, *path, migrationImport, true, stdout)
	}
	if *doctor {
		return runDoctor(ctx, *path, stdout)
	}
	logger := slog.New(slog.NewJSONHandler(stderr, nil))
	if *inspect {
		if err := inspectPorts(ctx, *path, stdout); err != nil {
			logger.Error("port inspection failed", "reason", err.Error())
			return 1
		}
		return 0
	}
	settings, err := config.Load(*path)
	if err != nil {
		logger.Error("configuration rejected", "reason", err.Error())
		return 1
	}
	if settings.Compact != nil {
		if *check {
			fmt.Fprintln(stdout, "Compact version 3 local configuration validated; run -doctor for scoped source preflight.")
			return 0
		}
		if *synthetic || *initCompanion || *compareSNMP || *reportWANMedia || *tracePortSpeed {
			logger.Error("selected option requires a supported RouterOS configuration")
			return 1
		}
		if err := runCompactRuntime(ctx, settings.Compact, logger, version); err != nil {
			logger.Error("bridge stopped", "reason", err.Error(), "version", version)
			return 1
		}
		logger.Info("service stopped", "version", version)
		return 0
	}
	if *check {
		fmt.Fprintln(stdout, "Configuration and local mounts are valid.")
		if len(settings.Instances) > 0 {
			fmt.Fprintf(stdout, "%d independent Proxmox USL48 instances validated; run -doctor for read-only preflight.\n", len(settings.Instances))
		}
		if settings.Projection != nil && settings.Projection.IsProxmox() {
			if settings.Proxmox == nil {
				fmt.Fprintln(stdout, "USL48 configuration is offline-only; Proxmox source settings are required.")
			} else {
				fmt.Fprintln(stdout, "USL48 inventory projection configuration validated; run -doctor for read-only API preflight.")
			}
		}
		return 0
	}
	if len(settings.Instances) > 0 {
		if *synthetic || *initCompanion || *compareSNMP || *reportWANMedia || *tracePortSpeed {
			logger.Error("selected option requires a RouterOS configuration")
			return 1
		}
		if err := runProxmoxMulti(ctx, settings, logger, version); err != nil {
			logger.Error("bridge stopped", "reason", err.Error(), "version", version)
			return 1
		}
		logger.Info("service stopped", "version", version)
		return 0
	}
	if settings.Projection != nil {
		if settings.Projection.IsProxmox() {
			if settings.Proxmox == nil {
				logger.Error("live Proxmox support is not available without source settings; use -check")
				return 1
			}
			if *synthetic || *initCompanion || *compareSNMP || *reportWANMedia || *tracePortSpeed {
				logger.Error("selected option requires a RouterOS configuration")
				return 1
			}
			if err := runProxmox(ctx, settings, logger, version); err != nil {
				logger.Error("bridge stopped", "reason", err.Error(), "version", version)
				return 1
			}
			logger.Info("service stopped", "version", version)
			return 0
		}
		if *synthetic || *initCompanion || *compareSNMP || *reportWANMedia {
			logger.Error("selected option requires unversioned configuration")
			return 1
		}
	}
	if settings.Mode == config.ModeSwitchOnly {
		if *synthetic || *initCompanion || *reportWANMedia || *compareSNMP {
			logger.Error("switch-only requires measured mode without gateway diagnostics")
			return 1
		}
		if err := runSwitchOnly(ctx, settings, logger, *tracePortSpeed, version); err != nil {
			logger.Error("bridge stopped", "reason", err.Error(), "version", version)
			return 1
		}
		logger.Info("service stopped", "version", version)
		return 0
	}
	if *compareSNMP {
		status, err := compareSNMPOnce(ctx, settings, stdout)
		if err != nil {
			logger.Error("SNMP comparison unavailable", "reason", err.Error())
		}
		return status
	}
	if *synthetic && len(settings.Ports) == 0 {
		logger.Error("synthetic mode requires explicit ports")
		return 1
	}
	if *synthetic && settings.Companion != nil {
		logger.Error("companion requires measured mode")
		return 1
	}
	if *initCompanion && settings.Companion == nil {
		logger.Error("companion configuration required")
		return 1
	}
	settings.ReportWANMedia = settings.ReportWANMedia || *reportWANMedia
	var autoMapping *routeros.AutoMapping
	if len(settings.Ports) == 0 && !*initCompanion {
		discovery, err := openRouterOS(settings.RouterOS, settings.Polling, nil, nil)
		if err != nil {
			logger.Error("automatic mapping failed", "reason", err.Error())
			return 1
		}
		bridge := ""
		if settings.Companion != nil && settings.Companion.WiredClients != nil {
			bridge = settings.Companion.WiredClients.Bridge
		}
		mapping, err := discovery.DiscoverAutoMapping(ctx, bridge)
		if err == nil && settings.Companion != nil {
			err = mapping.ValidateCompanion(settings.Companion.Ports)
		}
		if err != nil {
			logger.Error("automatic mapping failed", "reason", err.Error())
			return 1
		}
		settings.Ports = mapping.Ports(settings.Companion != nil)
		if settings.Companion != nil && settings.Companion.WiredClients != nil {
			settings.Companion.WiredClients.Bridge = mapping.Bridge()
		}
		autoMapping = &mapping
		logger.Info("automatic WAN and LAN mapping resolved")
	}
	state, err := openGatewayState(settings)
	if err != nil {
		logger.Error("identity state rejected", "reason", err.Error())
		return 1
	}
	var runErr error
	if autoMapping != nil {
		runErr = selectAutomaticWANSlot(state, &settings)
	} else if !*initCompanion {
		runErr = state.ClearAutomaticWANLayout()
	}
	if runErr != nil {
		_ = state.Close()
		logger.Error("gateway layout rejected", "reason", runErr.Error())
		return 1
	}
	if *initCompanion {
		var companion *identity.Store
		companion, runErr = openCompanion(*settings.Companion, state.Current())
		if runErr == nil {
			runErr = companion.Close()
		}
	} else if *synthetic {
		logger.Info("service started", "telemetry", "synthetic", "version", version)
		runErr = unifi.New(state, settings.Ports).Run(ctx, logger, settings.UniFi.InformInterval)
	} else {
		runErr = runMeasured(ctx, settings, state, logger, *tracePortSpeed, autoMapping, version)
	}
	closeErr := state.Close()
	if runErr != nil {
		logger.Error("bridge stopped", "reason", runErr.Error(), "version", version)
		return 1
	}
	if closeErr != nil {
		logger.Error("could not close identity state", "reason", closeErr.Error(), "version", version)
		return 1
	}
	logger.Info("service stopped", "version", version)
	return 0
}

func openGatewayState(settings config.Config) (*identity.Store, error) {
	if p := settings.Projection; p != nil {
		return identity.OpenProjection(settings.UniFi.StateDir, settings.UniFi.InformURL, p.Model, "", p.Binding)
	}
	return identity.Open(settings.UniFi.StateDir, settings.UniFi.InformURL)
}

// For an existing adopted layout the saved controller slot wins. The
// gateway-only aggregate moves to an unclaimed LAN slot if necessary.
func selectAutomaticWANSlot(state *identity.Store, settings *config.Config) error {
	slot, err := state.AutomaticWANSlot(settings.Ports[0].Slot)
	if err != nil {
		return err
	}
	if slot == 6 && settings.Companion != nil && settings.Companion.LogicalUplink != nil {
		return errors.New("saved WAN slot overlaps reserved logical uplink; retain explicit ports")
	}
	settings.Ports[0].Slot = slot
	if len(settings.Ports) > 1 && settings.Ports[1].Slot == slot {
		settings.Ports[1].Slot = 2
	}
	return nil
}

func runMeasured(ctx context.Context, settings config.Config, state *identity.Store, logger *slog.Logger, tracePortSpeed bool, autoMapping *routeros.AutoMapping, version string) error {
	var companionState *identity.Store
	if settings.Companion != nil {
		var err error
		companionState, err = openCompanion(*settings.Companion, state.Current())
		if err != nil {
			if settings.Companion.MAC != "" {
				return err
			}
			logger.Warn("companion identity state rejected", "reason", err.Error())
		} else {
			defer companionState.Close()
		}
	}
	return runMeasuredPrepared(ctx, settings, state, companionState, nil, logger, tracePortSpeed, autoMapping, version)
}

// runMeasuredPrepared shares one RouterOS poll for the bound gateway and
// separate companion. Compact state is already opened through the global gate.
func runMeasuredPrepared(ctx context.Context, settings config.Config, state, companionState *identity.Store, ownership *projection.PVEMulti, logger *slog.Logger, tracePortSpeed bool, autoMapping *routeros.AutoMapping, version string) error {
	var wiredClients *config.WiredClients
	if settings.Companion != nil {
		wiredClients = settings.Companion.WiredClients
	}
	var speedSources []string
	if settings.RouterOS.PortSpeed {
		for _, port := range settings.Ports {
			speedSources = append(speedSources, port.CounterSource)
		}
		if settings.Companion != nil {
			for _, port := range settings.Companion.Ports {
				speedSources = append(speedSources, port.CounterSource)
			}
		}
	}
	collector, err := openRouterOS(settings.RouterOS, settings.Polling, wiredClients, speedSources)
	if err != nil {
		return err
	}
	defer collector.Close()
	if ownership != nil && wiredClients != nil {
		collector.UseBridgeClientEvidenceOnly()
	}
	if autoMapping != nil {
		collector.ObserveAutoMapping(*autoMapping)
	}
	if ownership != nil && autoMapping != nil && companionState != nil && settings.Companion != nil && settings.Companion.LogicalUplink != nil {
		collector.ObserveCompactLANAssociation()
	}
	identities := []string{state.Current().MAC}
	if companionState != nil {
		collector.ObserveCompanionLAN(settings.Companion.Ports, settings.Ports)
		identities = append(identities, companionState.Current().MAC)
	}
	collector.ObserveLLDPOn(settings.Ports, identities...)
	collector.ObserveSTPOn(settings.Ports)
	if settings.Companion != nil && settings.RouterOS.PoEInventory {
		var sources, extended []string
		for _, port := range settings.Companion.Ports {
			if port.Slot >= 2 && port.Slot <= 4 {
				sources = append(sources, port.CounterSource)
			} else {
				extended = append(extended, port.CounterSource)
			}
		}
		collector.ObservePoEOn(sources, extended)
	}
	var wanPorts int
	var wanSource string
	var wanOperatorSources []string
	for _, port := range settings.Ports {
		if port.Role != "wan" {
			continue
		}
		wanPorts++
		wanSource = port.CounterSource
		collector.ObserveWANLinkOn(port.CounterSource, settings.ReportWANMedia)
		if wanPorts <= 2 && port.ISPName == "" {
			wanOperatorSources = append(wanOperatorSources, port.CounterSource)
		}
		if settings.ReportWANLease {
			collector.ObserveWANLeaseOn(port.CounterSource)
		}
	}
	if wanPorts == 1 {
		collector.ObserveWANMonitor(wanSource)
	}
	if len(wanOperatorSources) != 0 {
		db, err := iptoasn.Load()
		if err != nil {
			logger.Warn("automatic WAN operator lookup unavailable", "reason", err.Error())
		} else {
			collector.ObserveWANOperatorOn(db, wanOperatorSources)
		}
	}
	tracker, err := telemetry.NewTracker(2*settings.Polling.Interval + settings.Polling.Timeout)
	if err != nil {
		return err
	}
	var receiver *ipfix.Receiver
	if settings.IPFIX != nil {
		receiver, err = ipfix.Open(*settings.IPFIX)
		if err != nil {
			return err
		}
	}
	var mu sync.Mutex
	var generation uint64
	var ownerID string
	var epoch uint64
	snapshot := func(now time.Time) telemetry.Snapshot {
		mu.Lock()
		defer mu.Unlock()
		current := tracker.Snapshot(now)
		if autoMapping != nil && settings.Companion != nil && current.CompanionLAN == nil {
			// On an outage, automatic slots must not fall back to explicit
			// override names. Preserve the empty layout so the companion
			// sends empty client tables even when the last poll is stale.
			current.CompanionLAN = &[8]string{}
		}
		return current
	}
	client := unifi.NewWithTelemetry(state, settings.Ports, snapshot)
	client.ConfigureVirtualWAN(settings.Companion != nil && settings.Companion.LogicalUplink != nil)
	if ownership != nil && wiredClients != nil && companionState != nil {
		ownerID = companionState.Current().Binding.SourceID
		epoch, err = ownership.RegisterRouter(companionState.Current(), 2*settings.Polling.Interval+settings.Polling.Timeout)
		if err != nil {
			return err
		}
		defer ownership.WithdrawRouter(ownerID, epoch)
	}
	if settings.ClientAccounting == config.ClientAccountingConntrackObserved && (ownerID == "" || companionState == nil || settings.Companion == nil || settings.Companion.LogicalUplink == nil || wanPorts != 1) {
		return errors.New("observed accounting requires one compact paired gateway with verified logical LAN")
	}
	pollCtx, stopPolling := context.WithCancel(ctx)
	var workers sync.WaitGroup
	companionResult := make(chan error, 1)
	var accounting *observedAccounting
	logger.Info("service started", "telemetry", "measured", "version", version)
	if receiver != nil {
		workers.Go(func() {
			if err := receiver.Run(pollCtx, logger); err != nil {
				logger.Warn("IPFIX receiver stopped", "reason", err.Error())
			}
		})
	}
	if companionState != nil {
		companionLogger := logger.With("device", "companion")
		companion := unifi.NewCompanion(companionState, *settings.Companion, snapshot)
		if ownerID != "" {
			if err = companion.ConfigureCompactRouterOwnership(func(now time.Time) (telemetry.Snapshot, func(bool)) {
				mu.Lock()
				measured := tracker.Snapshot(now)
				revision := generation
				mu.Unlock()
				if measured.CompanionLAN == nil {
					measured.CompanionLAN = &[8]string{}
				}
				rows := projection.EligibleCompanionClientRows(measured)
				allowed, finish := ownership.PrepareRouter(ownerID, epoch, revision, now, rows)
				measured.WiredClients = nil
				for _, row := range allowed {
					measured.WiredClients = append(measured.WiredClients, row.Client)
				}
				return measured, finish
			}); err != nil {
				stopPolling()
				workers.Wait()
				return err
			}
		}
		if link := settings.Companion.LogicalUplink; link != nil {
			unifi.ConfigureLogicalUplink(client, companion, *link)
			if settings.ClientAccounting == config.ClientAccountingConntrackObserved {
				if settings.ControllerAPI == nil {
					stopPolling()
					workers.Wait()
					return errors.New("missing configured controller API")
				}
				api, openErr := unifi.OpenNetworkAPI(*settings.ControllerAPI)
				if openErr != nil {
					stopPolling()
					workers.Wait()
					return openErr
				}
				defer api.Close()
				if err = client.ConfigureNetworkLANProof(api, settings.UniFi.InformInterval); err != nil {
					stopPolling()
					workers.Wait()
					return err
				}
				if err = collector.EnableObservedConntrackCapture(); err != nil {
					stopPolling()
					workers.Wait()
					return err
				}
				accounting = newObservedAccounting(collector, client, 2*settings.Polling.Interval+settings.Polling.Timeout, logger)
				if err = client.ConfigureObservedAccounting(accounting.take, accounting.awaitScheduledInform); err != nil {
					stopPolling()
					workers.Wait()
					return err
				}
				if err = client.ConfigureGatewayAccountingOwnership(func(now time.Time, measured telemetry.Snapshot, rows []telemetry.ConntrackTotal) ([]telemetry.ConntrackTotal, func(bool)) {
					return ownership.PrepareGatewayAccounting(ownerID, epoch, measured.ObservedAt, now, rows)
				}); err != nil {
					stopPolling()
					workers.Wait()
					return err
				}
				logger.Info("optional observed accounting configured", "mode", "sampled-lower-bound")
				workers.Go(func() { accounting.run(pollCtx) })
			}
		}
		if tracePortSpeed {
			companion.EnablePortSpeedTrace(companionLogger)
		}
		workers.Go(func() {
			e := companion.Run(pollCtx, companionLogger, settings.UniFi.InformInterval)
			if e != nil {
				companionLogger.Warn("companion inform stopped", "reason", e.Error())
			}
			if ownership != nil {
				companionResult <- e
				stopPolling()
			}
		})
	}
	workers.Go(func() {
		failed := false
		collector.Run(pollCtx, func(sample telemetry.Sample, err error) {
			if err != nil {
				sample.LANAssociation = telemetry.LANAssociation{}
			}
			if ownerID != "" && err != nil {
				sample.WiredClients = nil
			}
			mu.Lock()
			tracker.Observe(sample)
			var measured telemetry.Snapshot
			var revision uint64
			if ownerID != "" {
				generation++
				revision = generation
				measured = tracker.Snapshot(time.Now())
			}
			mu.Unlock()
			if ownerID != "" {
				at := measured.ObservedAt
				if err != nil || measured.Freshness != telemetry.Fresh {
					at = time.Time{}
				}
				ownership.ObserveRouter(ownerID, epoch, revision, at, projection.EligibleCompanionClientRows(measured))
				ownership.MarkRouterAttempt(ownerID)
			}
			unavailable := err != nil || sample.ObservedAt.IsZero()
			if accounting != nil {
				accounting.offer(measured, !unavailable)
			}
			switch {
			case unavailable && !failed:
				if errors.Is(err, routeros.ErrAutoMappingChanged) {
					logger.Warn("automatic WAN or LAN mapping unavailable; port measurements withdrawn")
				} else {
					logger.Warn("RouterOS poll incomplete")
				}
			case !unavailable && failed:
				logger.Info("RouterOS polling resumed")
			}
			failed = unavailable
		})
	})
	if tracePortSpeed {
		client.EnablePortSpeedTrace(logger)
	}
	runCtx := ctx
	if ownership != nil {
		runCtx = pollCtx
	}
	err = client.Run(runCtx, logger, settings.UniFi.InformInterval)
	stopPolling()
	workers.Wait()
	if ownership != nil && companionState != nil {
		select {
		case e := <-companionResult:
			err = errors.Join(err, e)
		default:
		}
	}
	return err
}

func openCompanion(settings config.Companion, gateway identity.Record) (*identity.Store, error) {
	if settings.MAC != "" {
		if settings.MAC == gateway.MAC {
			return nil, errors.New("companion.mac overlaps the gateway")
		}
		if link := settings.LogicalUplink; link != nil && link.GatewayMAC != gateway.MAC {
			return nil, errors.New("companion.logical_uplink.gateway_mac does not match the gateway identity")
		}
	}
	state, err := identity.OpenCompanionWithMAC(settings.StateDir, gateway.InformURL, settings.MAC)
	if err != nil {
		return nil, err
	}
	if state.Current().MAC == gateway.MAC {
		state.Close()
		return nil, errors.New("companion identity overlaps the gateway")
	}
	return state, nil
}
