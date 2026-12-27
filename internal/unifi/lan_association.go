package unifi

import (
	"net"

	"statferry/internal/telemetry"
)

// populateLANAssociation describes the verified logical gateway-to-Flex LAN
// interface. It does not assert any physical link speed, raw LAN counters, or
// client accounting. The existing synthetic management/adoption IP is not
// changed. The evidence alone does not prove a matching controller network.
func populateLANAssociation(fields map[string]any, gatewayMAC string, association telemetry.LANAssociation) {
	if !association.Valid() {
		return
	}
	logical, ok := gatewayProfile.Port(gatewayProfile.LogicalUplink)
	if !ok {
		return
	}
	name := logical.Interface
	ports, portsOK := fields["port_table"].([]map[string]any)
	configs, configsOK := fields["config_port_table"].([]map[string]string)
	ifs, ifsOK := fields["if_table"].([]map[string]any)
	networks, networksOK := fields["network_table"].([]map[string]any)
	if !portsOK || !configsOK || !ifsOK || !networksOK {
		return
	}
	// Require the existing reserved, unmeasured logical row, not an explicit
	// physical WAN/LAN mapping. Validate all targets before mutating any row.
	var port, network map[string]any
	for _, row := range ports {
		if row["port_idx"] == logical.Slot || row["ifname"] == name || row["name"] == name {
			if port != nil || row["port_idx"] != logical.Slot || row["ifname"] != name || len(row) != 3 {
				return
			}
			port = row
		}
	}
	for _, row := range configs {
		if row["ifname"] == name || row["name"] == name {
			return
		}
	}
	for _, row := range ifs {
		if row["name"] == name {
			return
		}
	}
	for _, row := range networks {
		if row["name"] == name {
			return
		}
		if row["name"] == "br0" {
			if network != nil || len(row) != 1 {
				return
			}
			network = row
		}
	}
	if port == nil || network == nil {
		return
	}
	prefix := association.IPv4
	ip, mask := prefix.Addr().String(), net.IP(net.CIDRMask(prefix.Bits(), 32)).String()
	port["name"], port["mac"], port["up"], port["enable"], port["is_uplink"] = name, gatewayMAC, true, true, false
	network["name"], network["mac"], network["address"], network["addresses"], network["up"] =
		name, gatewayMAC, prefix.String(), []string{prefix.String()}, true
	row := map[string]any{
		"name": name, "ip": ip, "netmask": mask, "mac": gatewayMAC,
		"num_port": 1, "up": true, "enable": true,
	}
	if uptime, ok := fields["uptime"]; ok {
		row["uptime"] = uptime
	}
	fields["if_table"] = append(ifs, row)
	fields["config_port_table"] = append(configs, map[string]string{
		"ifname": name, "name": name, "type": "lan", "networkgroup": "LAN",
	})
}
