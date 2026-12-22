package unifi

import (
	"strconv"
	"strings"
	"time"

	"statferry/internal/telemetry"
)

// Observed peers only get rows for an up measured port. The caller adds the
// logical peer first and reserves its slot; the two kinds of evidence never mix.
func appendObservedLLDP(fields map[string]any, measured telemetry.Snapshot, now time.Time, source string, slot int, self, peer string) {
	if measured.Freshness != telemetry.Fresh || source == "" {
		return
	}
	if stats, ok := measured.Interface(source); !ok || stats.LinkState != telemetry.LinkUp {
		return
	}
	for _, neighbor := range measured.LLDPNeighbors {
		if neighbor.Interface != source || !now.Before(neighbor.ValidUntil) || strings.EqualFold(neighbor.Chassis, self) || strings.EqualFold(neighbor.Chassis, peer) {
			continue
		}
		row := map[string]any{"local_port_idx": slot, "local_port_name": "eth" + strconv.Itoa(slot-1), "is_wired": true, "chassis_id": neighbor.Chassis, "port_id": neighbor.PortID}
		if neighbor.ChassisDescription != "" {
			row["chassis_descr"] = neighbor.ChassisDescription
		}
		if neighbor.PortDescription != "" {
			row["port_descr"] = neighbor.PortDescription
		}
		rows, _ := fields["lldp_table"].([]map[string]any)
		fields["lldp_table"] = append(rows, row)
		break
	}
}
