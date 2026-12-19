package unifi

import (
	"slices"
	"time"

	"statferry/internal/telemetry"
)

func populateWANMonitor(fields map[string]any, measurements telemetry.WANMonitorMeasurements, now time.Time) {
	allDown := measurements.AllDown && !slices.ContainsFunc(measurements.Targets, func(observation telemetry.WANMonitorObservation) bool {
		return !now.Before(observation.ValidUntil)
	})
	uptime := int64(measurements.ObservedUptime / time.Second)
	passing := uptime > 0 && now.Before(measurements.RespondingUntil)
	if !passing && !allDown {
		// UniFi labels a WAN monitor object without positive uptime as down.
		// Wait for measured reachability or confirmed failures.
		return
	}
	wan := make(map[string]any)
	if passing {
		wan["uptime"] = uptime
	}
	monitors := make([]any, 0, len(measurements.Targets))
	alerting := make([]any, 0, cap(monitors))
	for _, observation := range measurements.Targets {
		observedRatio := hasWANAvailability(observation)
		if !now.Before(observation.ValidUntil) || !observation.Target.Is4() || (observation.RTT <= 0 && !observedRatio) {
			continue
		}
		monitor := wanMonitorFields(observation)
		monitors = append(monitors, monitor)
		// UniFi treats missing availability as 0% in this list. A failed
		// target belongs here only when every eligible target has failed.
		if observedRatio && (observation.RTT > 0 || (observation.Down && allDown)) {
			alerting = append(alerting, monitor)
		}
	}
	if len(monitors) == 0 {
		return
	}
	wan["monitors"] = monitors
	wan["alerting_monitors"] = alerting
	fields["uptime_stats"] = map[string]any{"WAN": wan}
}

func wanMonitorFields(observation telemetry.WANMonitorObservation) map[string]any {
	monitor := map[string]any{"target": observation.Target.String(), "type": "icmp"}
	if observation.RTT > 0 {
		monitor["latency_average"] = float64(observation.RTT) / float64(time.Millisecond)
	}
	if hasWANAvailability(observation) {
		monitor["availability"] = 100 * float64(observation.Completed-observation.Failed) / float64(observation.Completed)
	}
	return monitor
}

func hasWANAvailability(observation telemetry.WANMonitorObservation) bool {
	return observation.Completed >= 3 && observation.Failed <= observation.Completed && observation.Window >= time.Second
}
