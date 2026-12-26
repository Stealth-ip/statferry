package projection

import (
	"time"

	"statferry/internal/proxmox"
)

func validTAP(sample *proxmox.TAPSample, inventoryAt, now time.Time, maxAge time.Duration) bool {
	return sample != nil && !sample.ObservedAt.IsZero() && !sample.RequestStartedAt.IsZero() &&
		!sample.ObservedAt.Before(sample.RequestStartedAt) &&
		!sample.ObservedAt.After(inventoryAt) && !sample.ObservedAt.After(now) &&
		now.Sub(sample.RequestStartedAt) <= maxAge
}

// The reported process uptime is integer seconds at some instant inside each
// status request. Bounds account for floor rounding and request duration.
// A nonmatching epoch, even with increasing counters, cannot produce a rate.
func uptimeContinuous(currentStart, currentEnd, previousStart, previousEnd time.Time, currentUptime, previousUptime uint64) bool {
	if currentStart.IsZero() || previousStart.IsZero() || currentEnd.Before(currentStart) ||
		previousEnd.Before(previousStart) || currentStart.Before(previousEnd) || currentUptime < previousUptime {
		return false
	}
	delta := float64(currentUptime - previousUptime)
	minElapsed := currentStart.Sub(previousEnd).Seconds()
	maxElapsed := currentEnd.Sub(previousStart).Seconds()
	return delta >= minElapsed-1 && delta <= maxElapsed+1
}

func sameTAPEpoch(current, previous *proxmox.TAPSample) bool {
	return current.PID != 0 && current.PID == previous.PID && current.HasUptime && previous.HasUptime &&
		uptimeContinuous(current.RequestStartedAt, current.ObservedAt, previous.RequestStartedAt, previous.ObservedAt,
			current.UptimeSeconds, previous.UptimeSeconds)
}

func portTraffic(current, previous evidence, sameNodeEpoch bool, maxAge time.Duration) *PVEPortTraffic {
	tap := current.tap
	out := &PVEPortTraffic{RXBytes: tap.RXBytes, TXBytes: tap.TXBytes}
	prior := previous.tap
	if prior == nil || current.slot != previous.slot || current.configFingerprint != previous.configFingerprint ||
		current.bridge != previous.bridge || current.mac != previous.mac ||
		!sameNodeEpoch ||
		!sameTAPEpoch(tap, prior) || tap.RXBytes < prior.RXBytes || tap.TXBytes < prior.TXBytes {
		return out
	}
	elapsed := tap.ObservedAt.Sub(prior.ObservedAt)
	// At least a second between samples avoids rates based on an immediate
	// startup preflight and insignificant intervals relative to uptime rounding.
	if elapsed < time.Second || tap.ObservedAt.Sub(prior.RequestStartedAt) > maxAge {
		return out
	}
	out.HasRates = true
	out.RXBitsPerSecond = 8 * float64(tap.RXBytes-prior.RXBytes) / elapsed.Seconds()
	out.TXBitsPerSecond = 8 * float64(tap.TXBytes-prior.TXBytes) / elapsed.Seconds()
	return out
}
