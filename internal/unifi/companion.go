package unifi

import (
	"encoding/json"
	"errors"
	"strconv"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/telemetry"
)

// The built-in legacy renderers use profile geometry while retaining
// their source-specific projection behavior.
var (
	flexProfile, _    = profile.Lookup(profile.Flex25G8PoE)
	gatewayProfile, _ = profile.Lookup(profile.GatewayFiber)
)

type wiredMAC struct {
	MAC    string `json:"mac"`
	Age    int    `json:"age"`
	VLAN   int    `json:"vlan"`
	Static bool   `json:"static"`
	IP     string `json:"ip,omitempty"`
}

func buildCompanionPayload(record identity.Record, key string, ports []config.LANPort, wiredClients bool, started, now time.Time, snapshot func(time.Time) telemetry.Snapshot, peerMAC string) ([]byte, error) {
	return buildFlexPayload(record, key, ports, wiredClients, started, now, snapshot, peerMAC, 0)
}

func buildSwitchOnlyPayload(record identity.Record, key string, ports []config.LANPort, wiredClients bool, uplinkSlot int, started, now time.Time, snapshot func(time.Time) telemetry.Snapshot) ([]byte, error) {
	return buildFlexPayload(record, key, ports, wiredClients, started, now, snapshot, "", uplinkSlot)
}

func buildFlexPayload(record identity.Record, key string, ports []config.LANPort, wiredClients bool, started, now time.Time, snapshot func(time.Time) telemetry.Snapshot, peerMAC string, switchUplink int) ([]byte, error) {
	standalone := switchUplink != 0
	fields := informIdentity(record, key, now)

	applyModelProfile(fields, flexProfile)
	fields["hostname"], fields["ip"] = "StatFerry-LAN", "192.0.2.3"
	if standalone {
		fields["hostname"] = "StatFerry-Switch"
	}
	uptimeSeconds := int64(max(now.Sub(started), 0) / time.Second)
	fields["uptime"] = uptimeSeconds
	if !record.Session.Adopted {
		return json.Marshal(fields)
	}
	fields["name"] = "StatFerry LAN"
	if standalone {
		fields["name"] = "StatFerry Switch"
		// Explicitly withdraw a prior companion's logical peer and interface table.
		// Current physical observations may populate these fields below.
		fields["lldp_table"] = []map[string]any{}
		fields["if_table"] = []map[string]any{}
	}
	fields["ethernet_table"] = []map[string]any{{"mac": record.MAC, "name": "eth0", "num_port": flexProfile.PortCount}}

	sources := make([]string, flexProfile.PortCount)
	for _, port := range ports {
		layout, exists := flexProfile.Port(port.Slot)
		if exists && (layout.Role == profile.Access || standalone && layout.Role == profile.Uplink) {
			sources[port.Slot-1] = port.CounterSource
		}
	}
	var measured telemetry.Snapshot
	if snapshot != nil {
		measured = snapshot(now)
		// Clear a previous reading when this poll has no fresh sensor data.
		fields["has_temperature"] = false
		if measured.Freshness == telemetry.Fresh && measured.DeviceTemperatureC != nil {
			fields["has_temperature"] = true
			fields["general_temperature"] = *measured.DeviceTemperatureC
		}
	}
	if measured.Freshness == telemetry.Fresh && measured.PoEBudgetWatts != nil {
		fields["total_max_power"] = *measured.PoEBudgetWatts
	}
	if !standalone && measured.CompanionLAN != nil {
		copy(sources, measured.CompanionLAN[:])
	}
	clients := make(map[string][]wiredMAC)
	standaloneClients := make(map[int][]wiredMAC)
	asWire := func(client telemetry.WiredClient) wiredMAC {
		row := wiredMAC{MAC: client.MAC, VLAN: client.VLAN}
		if client.IPv4.Is4() {
			row.IP = client.IPv4.String()
		}
		return row
	}
	if wiredClients && measured.Freshness == telemetry.Fresh {
		if standalone {
			for _, row := range projection.EligibleSwitchClientRows(measured, ports, switchUplink) {
				standaloneClients[row.Slot] = append(standaloneClients[row.Slot], asWire(row.Client))
			}
		} else {
			// Legacy gateway companion retains its existing dynamic mapping.
			for _, client := range measured.WiredClients {
				clients[client.Interface] = append(clients[client.Interface], asWire(client))
			}
		}
	}
	uplinkSlot := flexProfile.LogicalUplink
	if standalone {
		uplinkSlot = switchUplink
	}
	uplink, exists := flexProfile.Port(uplinkSlot)
	if !exists || uplink.Role == profile.AlternateCombo {
		return nil, errors.New("invalid Flex uplink slot")
	}
	portTable := make([]map[string]any, 0, flexProfile.PortCount)
	for slot := 1; slot <= flexProfile.PortCount; slot++ {
		layout, _ := flexProfile.Port(slot)
		row := modelPortRow(layout, uplinkSlot)
		switch layout.Role {
		case profile.AlternateCombo:
			if standalone {
				row["up"] = false
			}
		case profile.Uplink:
			if peerMAC != "" {
				row["up"] = true
			}
		case profile.Access:
			if !standalone {
				row["poe_caps"] = layout.PoECaps
			} else {
				row["poe_caps"] = 0
			}
		}
		if sources[slot-1] != "" || (!standalone && layout.Role == profile.Access && measured.CompanionLAN != nil) {
			source := sources[slot-1]
			if wiredClients || standalone {
				// An empty array explicitly withdraws this port's observations.
				row["mac_table"] = []wiredMAC{}
			}
			if measured.Freshness == telemetry.Fresh {
				if stats, found := measured.Interface(source); found {
					addPortStats(row, stats)
					if standalone && slot == flexProfile.LogicalUplink && stats.WANMedia == telemetry.PortMediaSFPPlus && stats.LinkState == telemetry.LinkUp {
						if sfp := stats.SFP; sfp != nil {
							row["sfp_found"] = true
							if sfp.RXPowerDBm != nil {
								row["sfp_rxpower"] = *sfp.RXPowerDBm
							}
							if sfp.TXPowerDBm != nil {
								row["sfp_txpower"] = *sfp.TXPowerDBm
							}
							if sfp.TemperatureC != nil {
								row["sfp_temperature"] = *sfp.TemperatureC
							}
							if sfp.Vendor != "" {
								row["sfp_vendor"] = sfp.Vendor
							}
						}
					}
					addPortSTP(row, stats)
					if stats.LoopProtected && stats.LinkState == telemetry.LinkDown {
						// Observed Loop Protect shutdown, not an instruction
						// to recover the port or a general health score.
						row["error_disabled"], row["error_disabled_reason"] = true, 1
					}
					if stats.PoE != nil && layout.PoECaps != 0 {
						if stats.PoE.StandardPoE {
							if standalone {
								row["poe_caps"] = layout.PoECaps
							}
							switch stats.PoE.ConfiguredMode {
							case "auto-on":
								row["poe_mode"] = "auto"
								// UniFi's live Power column substitutes zero for a missing reading.
								// Show it only when delivery and the measurement are both known.
								if stats.PoE.Delivering != nil && *stats.PoE.Delivering && stats.PoE.Watts != nil {
									row["poe_enable"] = true
								}
							case "off":
								row["poe_mode"] = "off"
								if stats.PoE.Delivering == nil || !*stats.PoE.Delivering {
									row["poe_enable"] = false
								}
							}
						}
						if stats.PoE.Delivering != nil {
							row["poe_good"] = *stats.PoE.Delivering
						}
						if stats.PoE.Watts != nil {
							row["poe_power"] = strconv.FormatFloat(*stats.PoE.Watts, 'f', -1, 64)
						}
					}
					if standalone {
						if len(standaloneClients[slot]) > 0 {
							row["mac_table"] = standaloneClients[slot]
						}
					} else if stats.LinkState == telemetry.LinkUp && len(clients[source]) > 0 {
						row["mac_table"] = clients[source]
					}
				}
			}
		}
		portTable = append(portTable, row)
	}
	if standalone {
		if measured.Freshness == telemetry.Fresh && measured.Resources != nil {
			populateResources(fields, *measured.Resources)
		}
		if measured.Freshness == telemetry.Fresh {
			if stats, ok := measured.Interface(sources[uplinkSlot-1]); ok && stats.LinkState == telemetry.LinkUp {
				fields["uplink"] = uplink.Interface
				fields["if_table"] = []map[string]any{{"name": fields["uplink"], "mac": record.MAC, "num_port": 1, "up": true}}
			}
		}
	} else if peerMAC != "" {
		// The configured adopted pair shares this RouterOS snapshot.
		if measured.Freshness == telemetry.Fresh && measured.Resources != nil {
			populateResourceStats(fields, *measured.Resources, uptimeSeconds)
		}
		populateLogicalPeer(fields, peerMAC, flexProfile.LogicalUplink, gatewayProfile.LogicalUplink)
		fields["uplink"] = uplink.Interface
		fields["if_table"] = []map[string]any{{"name": uplink.Interface, "mac": record.MAC, "num_port": 1, "up": true}}
	}
	for i, source := range sources {
		if standalone && i+1 == switchUplink {
			continue
		}
		appendObservedLLDP(fields, measured, now, source, i+1, record.MAC, peerMAC)
	}
	fields["port_table"] = portTable
	return json.Marshal(fields)
}

// UniFi resolves the logical peer from reciprocal LLDP-shaped hints. The
// descriptions identify these as configured links, not physical observations.
func populateLogicalPeer(fields map[string]any, peerMAC string, localSlot, remoteSlot int) {
	fields["lldp_table"] = []map[string]any{{
		"local_port_idx": localSlot, "local_port_name": "eth" + strconv.Itoa(localSlot-1), "is_wired": true,
		"chassis_id": peerMAC, "chassis_descr": "StatFerry logical uplink",
		"port_id": "eth" + strconv.Itoa(remoteSlot-1), "port_descr": "Logical port " + strconv.Itoa(remoteSlot),
	}}
}
