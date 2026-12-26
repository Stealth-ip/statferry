package main

import (
	"context"
	"errors"
	"log/slog"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/projection"
	"statferry/internal/unifi"
)

func runProxmox(ctx context.Context, settings config.Config, logger *slog.Logger, version string) (resultErr error) {
	adapter, err := openProxmox(settings)
	if err != nil {
		return err
	}
	defer adapter.Close()
	p := settings.Projection
	state, err := identity.OpenProjection(settings.UniFi.StateDir, settings.UniFi.InformURL, p.Model, "", p.Binding)
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, state.Close()) }()
	parentMAC := ""
	if p.Uplink != nil {
		parentMAC = p.Uplink.ParentMAC
	}
	layout, err := projection.NewPVE(state, 2*settings.Polling.Interval+settings.Polling.Timeout, parentMAC)
	if err != nil {
		return err
	}
	client, err := unifi.NewPVE(state, p.Uplink, layout.Snapshot)
	if err != nil {
		return err
	}
	runCtx, stop := context.WithCancel(ctx)
	defer stop()
	worker := make(chan error, 1)
	logger.Info("service started", "telemetry", "inventory-only", "mode", "proxmox", "version", version)
	go func() {
		failed := false
		lastReport := projection.PVEReport{}
		defer close(worker)
		for runCtx.Err() == nil {
			inventory, err := adapter.Poll(runCtx)
			if runCtx.Err() != nil {
				return
			}
			var report projection.PVEReport
			if err == nil {
				report, err = layout.Observe(inventory, time.Now())
				if err != nil && !errors.Is(err, projection.ErrInventory) {
					layout.Withdraw()
					worker <- err
					stop()
					return
				}
			}
			if err != nil {
				layout.Withdraw()
				if !failed {
					logger.Warn("Proxmox inventory unavailable", "reason", err.Error())
				}
				failed = true
			} else {
				if failed {
					logger.Info("Proxmox inventory resumed")
				}
				failed = false
				if report != lastReport {
					if report.Overflow > 0 {
						logger.Warn("Proxmox guest slots exhausted", "unassigned_nics", report.Overflow)
					}
					if report.Conflicts > 0 {
						logger.Warn("Proxmox configured MAC conflicts", "conflicting_nics", report.Conflicts)
					}
					if report.Overflow == 0 && lastReport.Overflow > 0 {
						logger.Info("Proxmox guest slot overflow cleared")
					}
					if report.Conflicts == 0 && lastReport.Conflicts > 0 {
						logger.Info("Proxmox configured MAC conflicts cleared")
					}
					lastReport = report
				}
			}
			timer := time.NewTimer(settings.Polling.Interval)
			select {
			case <-runCtx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}()
	err = client.Run(runCtx, logger, settings.UniFi.InformInterval)
	stop()
	return errors.Join(err, <-worker)
}
