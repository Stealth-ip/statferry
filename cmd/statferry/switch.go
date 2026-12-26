package main

import (
	"context"
	"errors"
	"log/slog"
	"sync"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/projection"
	"statferry/internal/routeros"
	"statferry/internal/telemetry"
	"statferry/internal/unifi"
)

// runSwitchOnly starts exactly one independent USW session and no WAN
// history, ISP discovery, IPFIX, or virtual gateway adoption.
func runSwitchOnly(ctx context.Context, settings config.Config, logger *slog.Logger, trace bool, version string) error {
	return runSwitchOnlyWithOpener(ctx, settings, logger, trace, version, nil, nil)
}

// Compact runtime installs the shared identity gate after read-only mapping
// and before creating the first inform-capable client. Legacy calls retain
// their existing state opening path.
func runSwitchOnlyWithOpener(ctx context.Context, settings config.Config, logger *slog.Logger, trace bool, version string,
	openState func(config.Config, string, time.Time) (*identity.Store, error), ownership *projection.PVEMulti) (resultErr error) {
	var switched config.SwitchSettings
	if settings.Switch != nil {
		switched = *settings.Switch
	}
	bridge := ""
	if switched.WiredClients != nil {
		bridge = switched.WiredClients.Bridge
	}
	discovery, err := openRouterOS(settings.RouterOS, settings.Polling, nil, nil)
	if err != nil {
		return err
	}
	mapping, err := discovery.DiscoverSwitchMapping(ctx, bridge, switched.Uplink)
	mappedAt := time.Now()
	if err != nil {
		return err
	}
	ports, uplink, err := mapping.SwitchLayout()
	if err != nil {
		return err
	}
	var wired *config.WiredClients
	if switched.WiredClients != nil {
		copy := *switched.WiredClients
		copy.Bridge = mapping.Bridge()
		wired = &copy
	}
	var speeds, poe, extended []string
	var lan []config.Port
	for _, port := range ports {
		speeds = append(speeds, port.CounterSource)
		if mapping.SwitchLANPort(port.Slot) {
			lan = append(lan, config.Port{Slot: port.Slot, Role: "lan", CounterSource: port.CounterSource})
		}
		if port.Slot >= 2 && port.Slot <= 4 {
			poe = append(poe, port.CounterSource)
		} else if port.Slot <= 8 {
			extended = append(extended, port.CounterSource)
		}
	}
	collector, err := openRouterOS(settings.RouterOS, settings.Polling, wired, speeds)
	if err != nil {
		return err
	}
	defer collector.Close()
	if ownership != nil && wired != nil {
		collector.UseBridgeClientEvidenceOnly()
	}
	collector.ObserveSwitchMapping(mapping)
	collector.ObservePoEOn(poe, extended)
	if openState == nil {
		openState = func(s config.Config, mac string, _ time.Time) (*identity.Store, error) {
			return openSwitchState(s, mac)
		}
	}
	state, err := openState(settings, switched.MAC, mappedAt)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, state.Close()) }()
	collector.ObserveLLDPOn(lan, state.Current().MAC)
	collector.ObserveSTPOn(lan)
	tracker, err := telemetry.NewTracker(2*settings.Polling.Interval + settings.Polling.Timeout)
	if err != nil {
		return err
	}
	var mu sync.Mutex
	var generation uint64
	snapshot := func(now time.Time) telemetry.Snapshot { mu.Lock(); defer mu.Unlock(); return tracker.Snapshot(now) }
	client := unifi.NewSwitchOnly(state, ports, uplink, wired != nil, snapshot)
	var epoch uint64
	ownerID := ""
	if ownership != nil && wired != nil {
		ownerID = state.Current().Binding.SourceID
		epoch, err = ownership.RegisterRouter(state.Current(), 2*settings.Polling.Interval+settings.Polling.Timeout)
		if err != nil {
			return err
		}
		defer ownership.WithdrawRouter(ownerID, epoch)
		if err = client.ConfigureCompactRouterOwnership(func(now time.Time) (telemetry.Snapshot, func(bool)) {
			mu.Lock()
			measured := tracker.Snapshot(now)
			revision := generation
			mu.Unlock()
			rows := projection.EligibleSwitchClientRows(measured, ports, uplink)
			allowed, finish := ownership.PrepareRouter(ownerID, epoch, revision, now, rows)
			measured.WiredClients = nil
			for _, row := range allowed {
				measured.WiredClients = append(measured.WiredClients, row.Client)
			}
			return measured, finish
		}); err != nil {
			return err
		}
	}
	if trace {
		client.EnablePortSpeedTrace(logger)
	}
	pollCtx, stop := context.WithCancel(ctx)
	var workers sync.WaitGroup
	logger.Info("service started", "telemetry", "measured", "mode", config.ModeSwitchOnly, "version", version)
	workers.Go(func() {
		failed := false
		collector.Run(pollCtx, func(sample telemetry.Sample, err error) {
			if ownerID != "" && err != nil {
				sample.WiredClients = nil
			}
			mu.Lock()
			tracker.Observe(sample)
			var revision uint64
			var measured telemetry.Snapshot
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
				ownership.ObserveRouter(ownerID, epoch, revision, at, projection.EligibleSwitchClientRows(measured, ports, uplink))
				ownership.MarkRouterAttempt(ownerID)
			}
			unavailable := err != nil || sample.ObservedAt.IsZero()
			switch {
			case unavailable && !failed:
				if errors.Is(err, routeros.ErrAutoMappingChanged) {
					logger.Warn("automatic switch mapping unavailable; port measurements withdrawn")
				} else {
					logger.Warn("RouterOS poll incomplete")
				}
			case !unavailable && failed:
				logger.Info("RouterOS polling resumed")
			}
			failed = unavailable
		})
	})
	err = client.Run(ctx, logger, settings.UniFi.InformInterval)
	stop()
	workers.Wait()
	return err
}

func openSwitchState(settings config.Config, mac string) (*identity.Store, error) {
	if p := settings.Projection; p != nil {
		return identity.OpenProjection(settings.UniFi.StateDir, settings.UniFi.InformURL, p.Model, mac, p.Binding)
	}
	return identity.OpenCompanionWithMAC(settings.UniFi.StateDir, settings.UniFi.InformURL, mac)
}
