package main

import (
	"context"
	"log/slog"
	"time"

	"statferry/internal/config"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func openPVELLDP(c config.Config) (*proxmox.LLDPObserver, error) {
	return proxmox.NewLLDPObserver(c.Projection.Binding.SourceID, *c.Proxmox, *c.PVELLDP, c.Projection.Binding, c.Polling)
}

func checkPVELLDP(ctx context.Context, c config.Config) (string, string) {
	observer, err := openPVELLDP(c)
	if err != nil {
		return "WARN", "observer configuration unavailable"
	}
	defer observer.Close()
	neighbor, err := observer.Read(ctx)
	if err != nil {
		return "WARN", err.Error()
	}
	if !neighbor.MatchesHint(c.Projection.Uplink) {
		return "WARN", "observed LLDP neighbor disagrees with the explicit uplink hint"
	}
	return "PASS", "fresh neighbor observed on the selected physical bridge member"
}

func (w *compactInformWorker) runLLDP(ctx context.Context, logger *slog.Logger, coord *projection.PVEMulti) {
	observer, err := openPVELLDP(w.settings)
	if err != nil {
		logger.Warn("Proxmox LLDP observer configuration unavailable")
		return
	}
	defer observer.Close()
	ticker := time.NewTicker(proxmox.PVELLDPInterval)
	defer ticker.Stop()
	lastReason := ""
	for {
		current, err := observer.Read(ctx)
		if ctx.Err() != nil {
			return
		}
		reason := ""
		if err != nil {
			reason = err.Error()
		} else if !current.MatchesHint(w.settings.Projection.Uplink) {
			reason = "observed LLDP neighbor disagrees with the explicit uplink hint"
		}
		if reason != "" {
			if reason != lastReason {
				logger.Warn("Proxmox LLDP neighbor not advertised", "reason", reason)
			}
			current = proxmox.LLDPObservation{}
		}
		lastReason = reason
		coord.UpdateLLDP(w.index, current, time.Now())
		select {
		case <-ctx.Done():
			return
		case <-ticker.C:
		}
	}
}
