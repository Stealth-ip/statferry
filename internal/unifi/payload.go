package unifi

import (
	"encoding/json"
	"math/bits"
	"net"
	"strconv"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

const syntheticIP = "192.0.2.2"

func buildPayload(record identity.Record, key string, ports []config.Port, started, now time.Time, snapshot func(time.Time) telemetry.Snapshot, peerMAC string) ([]byte, error) {
	return buildGatewayPayload(record, key, ports, started, now, snapshot, peerMAC, false, false)
}

func buildGatewayPayload(record identity.Record, key string, ports []config.Port, started, now time.Time, snapshot func(time.Time) telemetry.Snapshot, peerMAC string, virtualWAN, canReassign bool) ([]byte, error) {
	return buildGatewayPayloadWithAccounting(record, key, ports, started, now, snapshot, peerMAC, virtualWAN, canReassign, nil)
}
func buildGatewayPayloadWithAccounting(record identity.Record, key string, ports []config.Port, started, now time.Time, snapshot func(time.Time) telemetry.Snapshot, peerMAC string, virtualWAN, canReassign bool, accounting []telemetry.ConntrackTotal) ([]byte, error) {
	payload, _, _, err := buildGatewayPayloadWithAccountingCount(record, key, ports, started, now, snapshot, peerMAC, virtualWAN, canReassign, accounting)
	return payload, err
}
func buildGatewayPayloadWithAccountingCount(record identity.Record, key string, ports []config.Port, started, now time.Time, snapshot func(time.Time) telemetry.Snapshot, peerMAC string, virtualWAN, canReassign bool, accounting []telemetry.ConntrackTotal) ([]byte, int, bool, error) {
	accountingCount := 0
	accountingTable := false
	fields := informIdentity(record, key, now)
	if canReassign {
		fields["usg_caps"] = wanReassignmentCapability
	}
	applyModelProfile(fields, gatewayProfile)
	fields["hostname"], fields["ip"] = "StatFerry-synthetic", syntheticIP
	fields["udapi_version"], fields["udapi_caps"] = map[string]string{"version": "2.0.0"}, 0
	synthetic := snapshot == nil
	if synthetic {
		fields["uptime"] = int64(max(now.Sub(started), 0) / time.Second)
	}
	var measured telemetry.Snapshot
	if record.Session.Adopted {
		if synthetic {
			uptime := max(now.Sub(started), 0)
			const mib = 1 << 20
			populateResources(fields, telemetry.Resources{CPUPercent: 2, MemoryTotalBytes: 128 * mib, MemoryFreeBytes: 64 * mib, Uptime: uptime})
			fields["config_network_wan"] = map[string]string{"type": "dhcp"}
			fields["netmask"] = "255.255.255.0"
			populatePorts(fields, ports, true, func(port config.Port) (telemetry.InterfaceStats, bool) {
				rx := uint64(uptime/time.Second) * uint64(port.Slot) * 1024
				return telemetry.InterfaceStats{Interface: telemetry.Interface{
					RXBytes: rx, TXBytes: rx / 2, LinkState: telemetry.LinkUp,
				}}, true
			})
		} else {
			measured = snapshot(now)
			if measured.Freshness != telemetry.Fresh {
				measured = telemetry.Snapshot{}
			}
			if measured.Resources != nil {
				populateResources(fields, *measured.Resources)
			}
			fields["config_network_wan"] = map[string]string{}
			populateWANMonitor(fields, measured.WANMonitor, now)
			populatePorts(fields, ports, false, func(port config.Port) (telemetry.InterfaceStats, bool) {
				stats, ok := measured.Interface(port.CounterSource)
				if port.Slot == gatewayProfile.LogicalUplink && (virtualWAN || peerMAC != "") {
					stats.STP = telemetry.STPUnknown
				}
				return stats, ok
			})
		}
	}
	if virtualWAN {
		if rows, ok := fields["port_table"].([]map[string]any); ok {
			// Refresh the model's copper jack after WAN media moves off eth4.
			copperWAN, _ := gatewayProfile.Port(gatewayProfile.CopperWAN)
			missingCopper := true
			for _, row := range rows {
				row["name"] = row["ifname"]
				if row["ifname"] == copperWAN.Interface {
					if row["is_uplink"] == false {
						row["media"] = copperWAN.Media
					}
					missingCopper = false
				}
			}
			if missingCopper {
				fields["port_table"] = append(rows, map[string]any{
					"port_idx": copperWAN.Slot, "ifname": copperWAN.Interface, "name": copperWAN.Interface, "media": copperWAN.Media,
				})
			}
		}
		if rows, ok := fields["config_port_table"].([]map[string]string); ok {
			for _, row := range rows {
				row["name"] = row["ifname"]
			}
		}
	}
	// Network needs an interface entry to offer the model's spare SFP port.
	// Its link and accounting data only belong to the currently assigned WAN.
	sfpWAN, _ := gatewayProfile.Port(gatewayProfile.SFPWAN)
	if canReassign && fields["uplink"] != sfpWAN.Interface {
		fields["port_table"] = append(fields["port_table"].([]map[string]any), map[string]any{
			"port_idx": sfpWAN.Slot, "ifname": sfpWAN.Interface, "name": sfpWAN.Interface, "media": sfpWAN.Media,
		})
		fields["config_port_table"] = append(fields["config_port_table"].([]map[string]string), map[string]string{
			"ifname": sfpWAN.Interface, "name": sfpWAN.Interface,
		})
	}
	if peerMAC != "" && record.Session.Adopted && !synthetic {
		populateLogicalPeer(fields, peerMAC, gatewayProfile.LogicalUplink, flexProfile.LogicalUplink)
		if portTable, ok := fields["port_table"].([]map[string]any); ok {
			uplink, _ := gatewayProfile.Port(gatewayProfile.LogicalUplink)
			fields["port_table"] = append(portTable, map[string]any{
				"port_idx": uplink.Slot, "ifname": uplink.Interface, "media": uplink.Media,
			})
		}
	}
	if record.Session.Adopted && !synthetic {
		if peerMAC != "" {
			populateLANAssociation(fields, record.MAC, measured.LANAssociation)
			accountingCount, accountingTable = populateLANAccounting(fields, record.MAC, peerMAC, measured, accounting)
		}
		for _, port := range ports {
			if port.Role == "lan" && (port.Slot != gatewayProfile.LogicalUplink || (!virtualWAN && peerMAC == "")) {
				appendObservedLLDP(fields, measured, now, port.CounterSource, port.Slot, record.MAC, peerMAC)
			}
		}
	}
	payload, err := json.Marshal(fields)
	if err != nil {
		return nil, 0, false, err
	}
	return payload, accountingCount, accountingTable, nil
}

func informIdentity(record identity.Record, key string, now time.Time) map[string]any {
	version := record.Session.ConfigVersion
	if version == "" {
		version = "0"
	}
	adopted := record.Session.Adopted
	state := 1
	if adopted {
		state = 4
	}
	return map[string]any{
		"mac": record.MAC, "serial": record.Serial, "model": record.Model, "inform_url": record.InformURL,
		"time": now.Unix(), "cfgversion": version, "x_authkey": key,
		"default": !adopted, "_default_key": !adopted, "state": state,
		"fw_caps": 0, "selfrun_beacon": true, "isolated": false,
	}
}

func populateResources(fields map[string]any, resources telemetry.Resources) {
	uptimeSeconds := int64(resources.Uptime / time.Second)
	fields["uptime"] = uptimeSeconds
	populateResourceStats(fields, resources, uptimeSeconds)
}

func populateResourceStats(fields map[string]any, resources telemetry.Resources, uptimeSeconds int64) {
	used := resources.MemoryTotalBytes - resources.MemoryFreeBytes
	fields["sys_stats"] = map[string]any{"cpu": resources.CPUPercent, "mem_total": resources.MemoryTotalBytes, "mem_used": used}
	summary := map[string]string{
		"cpu":    strconv.Itoa(int(resources.CPUPercent)),
		"uptime": strconv.FormatInt(uptimeSeconds, 10),
	}
	if resources.MemoryTotalBytes > 0 {
		hi, lo := bits.Mul64(100, used)
		percent, _ := bits.Div64(hi, lo, resources.MemoryTotalBytes)
		summary["mem"] = strconv.FormatUint(percent, 10)
	}
	fields["system-stats"] = summary
}

func populatePorts(fields map[string]any, ports []config.Port, synthetic bool, measurement func(config.Port) (telemetry.InterfaceStats, bool)) {
	wan := make([]map[string]any, 0, len(ports))
	portTable := make([]map[string]any, 0, len(ports))
	var portConfig []map[string]string
	type provider struct {
		ISPName string `json:"isp_name"`
		ASN     uint32 `json:"asn,omitempty"`
	}
	var providerInfo map[string]provider
	lan := map[string]any{"name": "br0"}
	if synthetic {
		lan["up"], lan["addresses"] = true, []string{}
	}
	networks := []map[string]any{lan}
	lanSources := 0
	var lanStats telemetry.InterfaceStats
	var lanMeasured bool
	for _, port := range ports {
		name := "eth" + strconv.Itoa(port.Slot-1)
		isWAN := port.Role == "wan"
		stats, measured := measurement(port)
		if !synthetic {
			entry := map[string]string{"ifname": name, "name": port.Role}
			switch {
			case !isWAN:
				entry["networkgroup"] = "LAN"
			case len(wan) == 0:
				entry["networkgroup"] = "WAN"
			case len(wan) == 1:
				entry["networkgroup"] = "WAN2"
			}
			if group := entry["networkgroup"]; isWAN && group != "" {
				info := provider{ISPName: port.ISPName}
				if info.ISPName == "" && measured && stats.LinkState == telemetry.LinkUp {
					info.ISPName = stats.WANOperator.ASDescription
					info.ASN = stats.WANOperator.ASN
				}
				if info.ISPName != "" {
					if providerInfo == nil {
						providerInfo = make(map[string]provider)
					}
					providerInfo[group] = info
				}
			}
			portConfig = append(portConfig, entry)
		}
		portRow := map[string]any{
			"ifname": name, "name": port.Role, "port_idx": port.Slot,
			"is_uplink": isWAN,
		}
		// Network matches measured WAN history to the interface name.
		if !synthetic && isWAN {
			portRow["name"] = name
		}
		if measured {
			portStats := stats
			if isWAN && !synthetic {
				switch stats.WANMedia {
				case telemetry.PortMediaSFPPlus:
					portRow["media"] = "SFP+"
					if sfp := stats.SFP; sfp != nil {
						if sfp.RXPowerDBm != nil {
							portRow["sfp_rxpower"] = *sfp.RXPowerDBm
						}
						if sfp.TXPowerDBm != nil {
							portRow["sfp_txpower"] = *sfp.TXPowerDBm
						}
						if sfp.TemperatureC != nil {
							portRow["sfp_temperature"] = *sfp.TemperatureC
						}
						if sfp.Vendor != "" {
							portRow["sfp_vendor"] = sfp.Vendor
						}
					}
				case telemetry.PortMediaEthernet:
					portRow["media"] = "GE"
				case telemetry.PortMediaUnknown:
					if stats.WANMediaRequested {
						portStats.LinkState = telemetry.LinkUnknown
					}
				}
			}
			addPortStats(portRow, portStats)
			if !synthetic && !isWAN {
				addPortSTP(portRow, portStats)
			}
		}
		portTable = append(portTable, portRow)
		if !isWAN {
			lanSources++
			lanStats, lanMeasured = stats, measured
			continue
		}
		if len(wan) == 0 {
			fields["uplink"] = name
		}
		wanRow := map[string]any{"name": name, "physical_ports": []int{port.Slot}}
		network := map[string]any{"name": name}
		if synthetic {
			wanRow["ip"] = syntheticIP
			network["addresses"] = []string{syntheticIP + "/24"}
		}
		if measured {
			if !synthetic && stats.LinkState == telemetry.LinkUp && stats.WANLease.IsValid() &&
				stats.WANLease.Addr().Is4() && stats.WANLease.Addr().IsGlobalUnicast() {
				wanRow["ip"] = stats.WANLease.Addr().String()
				wanRow["netmask"] = net.IP(net.CIDRMask(stats.WANLease.Bits(), 32)).String()
				network["addresses"] = []string{stats.WANLease.String()}
			}
			addCounters(wanRow, stats)
			if addLink(wanRow, stats.LinkState) {
				wanRow["enable"] = stats.LinkState != telemetry.LinkDisabled
			}
			addLink(network, stats.LinkState)
			if stats.HasRates {
				// Polls and informs have independent schedules. Direct rates
				// keep repeated informs from changing a sampled rate.
				wanRow["rx_bytes-r"] = stats.RXBytesPerSecond
				wanRow["tx_bytes-r"] = stats.TXBytesPerSecond
				wanRow["bytes-r"] = stats.RXBytesPerSecond + stats.TXBytesPerSecond
			}
			if !synthetic {
				addNetworkStats(network, stats)
			}
		}
		wan = append(wan, wanRow)
		networks = append(networks, network)
	}
	// A single mapped LAN source can describe the bridge. With multiple
	// sources, preserve each port without asserting an unmeasured total.
	if !synthetic && lanSources == 1 && lanMeasured {
		addLink(lan, lanStats.LinkState)
		addNetworkStats(lan, lanStats)
	}
	if len(providerInfo) > 0 {
		fields["geo_info"] = providerInfo
	}
	// The WAN configuration is device-wide. Only a single addressed WAN
	// can establish its DHCP type from the measured lease.
	if !synthetic && len(wan) == 1 && wan[0]["ip"] != nil {
		fields["config_network_wan"] = map[string]string{"type": "dhcp"}
	}
	fields["if_table"] = wan
	fields["port_table"] = portTable
	fields["network_table"] = networks
	if !synthetic && len(portConfig) > 0 {
		fields["config_port_table"] = portConfig
	}
}

func addPortStats(row map[string]any, stats telemetry.InterfaceStats) {
	addCounters(row, stats)
	for _, counter := range [...]struct {
		name  string
		value *uint64
	}{
		{"rx_packets", stats.RXPackets},
		{"tx_packets", stats.TXPackets},
		{"rx_errors", stats.RXErrors},
		{"tx_errors", stats.TXErrors},
		{"rx_dropped", stats.RXDropped},
		{"tx_dropped", stats.TXDropped},
	} {
		if counter.value != nil {
			row[counter.name] = *counter.value
		}
	}
	addLink(row, stats.LinkState)
	if stats.LinkState == telemetry.LinkUp {
		if stats.LinkSpeedMbps > 0 {
			row["speed"] = stats.LinkSpeedMbps
		}
		switch stats.LinkDuplex {
		case telemetry.DuplexFull:
			row["full_duplex"] = true
		case telemetry.DuplexHalf:
			row["full_duplex"] = false
		}
	}
	if stats.HasRates {
		// Port Manager reads these wire fields in bits per second.
		row["rx_rate"] = 8 * stats.RXBytesPerSecond
		row["tx_rate"] = 8 * stats.TXBytesPerSecond
	}
}

func addCounters(row map[string]any, stats telemetry.InterfaceStats) {
	row["rx_bytes"], row["tx_bytes"] = stats.RXBytes, stats.TXBytes
}

func addLink(row map[string]any, link telemetry.LinkState) bool {
	switch link {
	case telemetry.LinkUp:
		row["up"] = true
	case telemetry.LinkDown, telemetry.LinkDisabled:
		row["up"] = false
	default:
		return false
	}
	return true
}

func addNetworkStats(row map[string]any, stats telemetry.InterfaceStats) {
	values := map[string]any{}
	addCounters(values, stats)
	if stats.HasRates {
		values["rx_rate"], values["tx_rate"] = stats.RXBytesPerSecond, stats.TXBytesPerSecond
	}
	row["stats"] = values
}
