package unifi

import "statferry/internal/telemetry"

// This is observed state only. Do not declare switch STP capabilities or
// port controls: the controller has no way to configure RouterOS STP.
func addPortSTP(row map[string]any, stats telemetry.InterfaceStats) {
	if stats.LinkState != telemetry.LinkUp {
		return
	}
	switch stats.STP {
	case telemetry.STPForwarding:
		row["stp_state"] = "forwarding"
	case telemetry.STPLearning:
		row["stp_state"] = "learning"
	case telemetry.STPDiscarding:
		row["stp_state"] = "discarding"
	}
}
