package unifi

import (
	"context"
	"encoding/json"
	"errors"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

// UniFi's virtual USL48 access ports use a nominal GbE presentation to
// highlight eligible logical client links. This is not PHY or TAP telemetry.
const pveNominalGuestSpeedMbps = 1000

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

// NewCoordinatedPVE reserves exact outgoing inventory ownership through
// prepare and reports an explicit adopted inform acceptance. It is used
// only by multi-host PVE; legacy and single-host inform behavior is unchanged.
func NewCoordinatedPVE(state *identity.Store, uplink *config.PVEUplink, discovery func(time.Time) projection.PVESnapshot, prepare func(time.Time) (projection.PVESnapshot, func(bool))) (*Client, error) {
	if discovery == nil || prepare == nil {
		return nil, errors.New("missing coordinated USL48 snapshot")
	}
	c, err := NewPVE(state, uplink, discovery)
	if err != nil {
		return nil, err
	}
	c.pvePrepare = prepare
	return c, nil
}

func buildPVEPayload(record identity.Record, key string, now time.Time, snapshot projection.PVESnapshot, uplink *config.PVEUplink) ([]byte, error) {
	model, _ := profile.Lookup(profile.Switch48G2)
	fields := informIdentity(record, key, now)
	applyModelProfile(fields, model)
	fields["hostname"] = record.Binding.Node
	if snapshot.Fresh && !snapshot.UplinkConflict && snapshot.ManagementIPv4.Is4() && snapshot.ManagementIPv4.IsGlobalUnicast() {
		fields["ip"] = snapshot.ManagementIPv4.String()
	}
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
	logicalMACCounts := map[string]int{}
	for _, slot := range snapshot.Slots {
		port, ok := model.Port(slot.Slot)
		if !ok || port.Role != profile.Access {
			return nil, errors.New("invalid USL48 guest slot")
		}
		if _, exists := bySlot[slot.Slot]; exists {
			return nil, errors.New("duplicate USL48 guest slot")
		}
		if snapshot.Fresh && slot.Present {
			bySlot[slot.Slot] = slot
			if slot.LogicalClient != nil {
				logicalMACCounts[slot.LogicalClient.MAC]++
			}
		}
	}
	rows := make([]map[string]any, 0, model.PortCount)
	for slot := 1; slot <= model.PortCount; slot++ {
		port, _ := model.Port(slot)
		row := modelPortRow(port, model.LogicalUplink)
		// Explicit logical inventory associations, not learned MAC/FDB data.
		// Unassigned, stopped, uncertain, disabled, conflicting and stale
		// slots always withdraw their logical rows.
		row["mac_table"] = []wiredMAC{}
		if slot == model.LogicalUplink {
			row["name"] = "Host uplink"
		}
		if assigned, ok := bySlot[slot]; ok {
			row["name"] = assigned.Label()
			if logical := assigned.LogicalClient; assigned.State == proxmox.Running && !assigned.Conflict && !assigned.AdministrativelyDown && logical != nil &&
				(assigned.Key.Kind == "qemu" || assigned.Key.Kind == "lxc") &&
				identity.ValidCompanionMAC(logical.MAC) && logical.MAC != record.MAC && (uplink == nil || logical.MAC != uplink.ParentMAC) &&
				logicalMACCounts[logical.MAC] == 1 && logical.VLAN >= 1 && logical.VLAN <= 4094 {
				client := wiredMAC{MAC: logical.MAC, VLAN: logical.VLAN, Static: true}
				if logical.IPv4.Is4() && logical.IPv4.IsGlobalUnicast() {
					client.IP = logical.IPv4.String()
				}
				row["mac_table"] = []wiredMAC{client}
				// Nominal visual status follows logical ownership only. Do
				// not emit it on physical uplinks, stopped, stale, missing,
				// or ownership-withheld rows, and do not claim duplex.
				row["up"], row["speed"] = true, pveNominalGuestSpeedMbps
			}
			if traffic := assigned.Traffic; snapshot.Fresh && assigned.Present && !assigned.Conflict && assigned.State == proxmox.Running && !assigned.AdministrativelyDown && assigned.Key.Kind == "qemu" && traffic != nil {
				row["rx_bytes"], row["tx_bytes"] = traffic.RXBytes, traffic.TXBytes
				if traffic.HasRates {
					row["rx_rate"], row["tx_rate"] = traffic.RXBitsPerSecond, traffic.TXBitsPerSecond
				}
			}
			// Confirmed stopped guests remain down; other ineligible rows
			// omit up rather than making an unsupported physical claim.
			if assigned.Present && assigned.State == proxmox.Stopped && !assigned.Conflict {
				row["up"] = false
			}
		}
		rows = append(rows, row)
	}
	fields["port_table"] = rows
	// The explicit bridge identity lets the controller match its own learned
	// parent forwarding entry. Identify the local logical uplink only, so the
	// native graph can use that independent evidence. Never claim a remote
	// MAC, physical carrier, speed or duplex from PVE inventory alone.
	if snapshot.Fresh && !snapshot.UplinkConflict && record.Binding.Bridge != "" &&
		record.Binding.BridgeMAC == record.MAC && identity.ValidCompanionMAC(record.MAC) {
		port, _ := model.Port(model.LogicalUplink)
		fields["uplink"] = port.Interface
		row := map[string]any{"name": port.Interface, "mac": record.MAC, "num_port": 1}
		// Device graph uses the raw node aggregate; do not place these
		// totals on the physical port row or claim a link speed.
		if sample := snapshot.NodeAggregate; sample.Fresh(now) {
			row["rx_bytes"], row["tx_bytes"] = sample.RXBytes, sample.TXBytes
		}
		fields["if_table"] = []map[string]any{row}
	}
	// This is a configured, child-side logical hint, not measured LLDP.
	// It cannot establish a reciprocal physical link or parent port state.
	if snapshot.Fresh && !snapshot.UplinkConflict {
		if snapshot.LLDPObservedOnly {
			if neighbor := snapshot.LLDP; neighbor != nil && neighbor.Fresh(now) && neighbor.MatchesHint(uplink) &&
				record.Binding.Bridge != "" && record.Binding.BridgeMAC == record.MAC &&
				identity.ValidCompanionMAC(neighbor.ChassisMAC) && neighbor.ChassisMAC != record.MAC {
				port, _ := model.Port(model.LogicalUplink)
				row := map[string]any{"local_port_idx": model.LogicalUplink, "local_port_name": port.Interface, "is_wired": true,
					"chassis_id": neighbor.ChassisMAC, "port_id": neighbor.PortID}
				if neighbor.PortDescription != "" {
					row["port_descr"] = neighbor.PortDescription
				}
				fields["lldp_table"] = []map[string]any{row}
			}
		} else if uplink != nil {
			populateLogicalPeer(fields, uplink.ParentMAC, model.LogicalUplink, uplink.ParentPort)
		}
	}
	return json.Marshal(fields)
}

// WithdrawPVE sends one bounded coordinated adopted snapshot after the caller
// has stopped the serial Run loop and withdrawn its inventory. The ordinary
// verified acceptance hook controls ownership release; 204/404 or timeout do
// not acknowledge omission. It never starts adoption of an unavailable node.
func (c *Client) WithdrawPVE(ctx context.Context) error {
	if c.pvePrepare == nil || !c.state.Current().Session.Adopted {
		return nil
	}
	defer c.http.CloseIdleConnections()
	return c.exchange(ctx, time.Now())
}
