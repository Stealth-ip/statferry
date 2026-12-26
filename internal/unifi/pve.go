package unifi

import (
	"encoding/json"
	"errors"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

func NewPVE(state *identity.Store, uplink *config.PVEUplink, snapshot func(time.Time) projection.PVESnapshot) (*Client, error) {
	record := state.Current()
	if record.Model != profile.Switch48G2 || record.Binding.Node == "" || snapshot == nil {
		return nil, errors.New("invalid USL48 projection")
	}
	client := newClient(state, nil)
	client.pveSnapshot = snapshot
	if uplink != nil {
		parent, ok := flexProfile.Port(uplink.ParentPort)
		if uplink.ParentMAC == record.MAC || !identity.ValidCompanionMAC(uplink.ParentMAC) || !ok || parent.Role != profile.Access {
			return nil, errors.New("invalid configured USL48 parent")
		}
		copy := *uplink
		client.pveUplink = &copy
	}
	return client, nil
}

func buildPVEPayload(record identity.Record, key string, now time.Time, snapshot projection.PVESnapshot, uplink *config.PVEUplink) ([]byte, error) {
	model, _ := profile.Lookup(profile.Switch48G2)
	fields := informIdentity(record, key, now)
	applyModelProfile(fields, model)
	fields["hostname"] = record.Binding.Node
	if snapshot.Fresh && snapshot.NodeUptimeSeconds != nil {
		fields["uptime"] = *snapshot.NodeUptimeSeconds
	}
	if !record.Session.Adopted {
		return json.Marshal(fields)
	}
	fields["name"] = "StatFerry " + record.Binding.Node
	fields["ethernet_table"] = []map[string]any{{"mac": record.MAC, "name": "eth0", "num_port": model.PortCount}}
	fields["lldp_table"] = []map[string]any{}
	fields["if_table"] = []map[string]any{}
	bySlot := map[int]projection.PVESlot{}
	for _, slot := range snapshot.Slots {
		port, ok := model.Port(slot.Slot)
		if !ok || port.Role != profile.Access {
			return nil, errors.New("invalid USL48 guest slot")
		}
		if _, exists := bySlot[slot.Slot]; exists {
			return nil, errors.New("duplicate USL48 guest slot")
		}
		bySlot[slot.Slot] = slot
	}
	rows := make([]map[string]any, 0, model.PortCount)
	for slot := 1; slot <= model.PortCount; slot++ {
		port, _ := model.Port(slot)
		row := modelPortRow(port, model.LogicalUplink)
		// Configured MAC or a running guest is not a learned client.
		// Explicitly clear any active client rows; there is no PVE-only
		// evidence to populate them.
		row["mac_table"] = []wiredMAC{}
		if slot == model.LogicalUplink {
			row["name"] = "Host uplink"
		}
		if assigned, ok := bySlot[slot]; ok {
			if !snapshot.Fresh {
				assigned.Present = false
				assigned.Conflict = false
			}
			row["name"] = assigned.Label()
			if traffic := assigned.Traffic; snapshot.Fresh && assigned.Present && !assigned.Conflict && assigned.State == proxmox.Running && assigned.Key.Kind == "qemu" && traffic != nil {
				row["rx_bytes"], row["tx_bytes"] = traffic.RXBytes, traffic.TXBytes
				if traffic.HasRates {
					row["rx_rate"], row["tx_rate"] = traffic.RXBitsPerSecond, traffic.TXBitsPerSecond
				}
			}
			// Confirmed stopped process is negative evidence only. No running
			// guest is promoted to link-up based on configuration alone.
			if assigned.Present && assigned.State == proxmox.Stopped && !assigned.Conflict {
				row["up"] = false
			}
		}
		rows = append(rows, row)
	}
	fields["port_table"] = rows
	// This is a configured, child-side logical hint, not measured LLDP.
	// It cannot establish a reciprocal physical link or parent port state.
	if snapshot.Fresh && !snapshot.UplinkConflict && uplink != nil {
		populateLogicalPeer(fields, uplink.ParentMAC, model.LogicalUplink, uplink.ParentPort)
	}
	return json.Marshal(fields)
}
