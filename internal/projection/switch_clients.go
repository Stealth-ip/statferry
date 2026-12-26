package projection

import (
	"statferry/internal/config"
	"statferry/internal/profile"
	"statferry/internal/telemetry"
)

// SwitchClientRow is the exact standalone Flex logical output slot and
// measured client candidate. Shared by the renderer and ownership gate;
// no eligible row is created from a stale sample or down/unmapped uplink.
type SwitchClientRow struct {
	Slot   int
	Client telemetry.WiredClient
}

func EligibleSwitchClientRows(snapshot telemetry.Snapshot, ports []config.LANPort, uplink int) []SwitchClientRow {
	if snapshot.Freshness != telemetry.Fresh {
		return nil
	}
	model, _ := profile.Lookup(profile.Flex25G8PoE)
	sources := make([]string, model.PortCount)
	for _, p := range ports {
		layout, ok := model.Port(p.Slot)
		if ok && (layout.Role == profile.Access || layout.Role == profile.Uplink) {
			sources[p.Slot-1] = p.CounterSource
		}
	}
	var out []SwitchClientRow
	for i, source := range sources {
		slot := i + 1
		if source == "" || slot == uplink {
			continue
		}
		stats, ok := snapshot.Interface(source)
		if !ok || stats.LinkState != telemetry.LinkUp {
			continue
		}
		for _, client := range snapshot.WiredClients {
			if client.Interface == source {
				out = append(out, SwitchClientRow{Slot: slot, Client: client})
			}
		}
	}
	return out
}

// EligibleCompanionClientRows uses the fresh automatic LAN layout, never
// fallback names or stale bridge observations, for coordinated client claims.
func EligibleCompanionClientRows(snapshot telemetry.Snapshot) []SwitchClientRow {
	if snapshot.Freshness != telemetry.Fresh || snapshot.CompanionLAN == nil {
		return nil
	}
	counts := map[string]int{}
	for _, name := range snapshot.CompanionLAN {
		if name != "" {
			counts[name]++
		}
	}
	var ports []config.LANPort
	for i, name := range snapshot.CompanionLAN {
		if name != "" && counts[name] == 1 {
			ports = append(ports, config.LANPort{Slot: i + 1, CounterSource: name})
		}
	}
	return EligibleSwitchClientRows(snapshot, ports, 10)
}
