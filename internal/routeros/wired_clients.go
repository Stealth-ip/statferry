package routeros

import (
	"cmp"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

func (s session) wiredClients(settings config.WiredClients, ports []PhysicalPort, physical map[string]bool, bridgeMAC map[string]bool) []telemetry.WiredClient {
	if ports == nil {
		var err error
		ports, err = s.ethernetPorts()
		if err != nil {
			return nil
		}
	}
	up := make(map[string]bool, len(ports))
	for _, port := range ports {
		if !port.IdentityAmbiguous && port.LinkState == "up" {
			up[port.Name] = true
			physical[port.Name] = true
		}
	}
	if len(up) == 0 {
		return nil
	}
	if err := writeSentence(s.conn, "/interface/bridge/host/print",
		"=.proplist=bridge,on-interface,mac-address,vid,dynamic,local,disabled,invalid"); err != nil {
		clear(physical)
		return nil
	}
	learned := make(map[string]telemetry.WiredClient)
	conflicts := make(map[string]bool)
	if err := s.readRows(func(fields map[string]string) {
		if !flagSet(fields["dynamic"]) ||
			!flagUnset(fields["local"]) || !flagUnset(fields["disabled"]) || !flagUnset(fields["invalid"]) {
			return
		}
		mac, ok := clientMAC(fields["mac-address"])
		if !ok {
			return
		}
		bridgeMAC[mac] = true
		if fields["bridge"] != settings.Bridge {
			return
		}
		row := telemetry.WiredClient{MAC: mac, Interface: fields["on-interface"], VLAN: bridgeHostVLAN(fields["vid"], settings.UntaggedVLAN)}
		if prior, exists := learned[mac]; exists && prior != row {
			conflicts[mac] = true
		}
		learned[mac] = row
	}); err != nil {
		clear(physical)
		return nil
	}
	rows := make([]telemetry.WiredClient, 0, len(learned))
	for mac, row := range learned {
		if up[row.Interface] && row.VLAN != 0 && !conflicts[mac] {
			rows = append(rows, row)
		}
	}
	slices.SortFunc(rows, func(a, b telemetry.WiredClient) int { return cmp.Compare(a.MAC, b.MAC) })
	return rows
}

func bridgeHostVLAN(value string, untagged int) int {
	if value == "" || value == "0" {
		return untagged
	}
	vlan, err := strconv.ParseUint(value, 10, 12)
	if err != nil || vlan < 1 || vlan > 4094 {
		return 0
	}
	return int(vlan)
}

func flagUnset(value string) bool {
	return value == "" || value == "false" || value == "no"
}

// enrichWiredIPv4 associates current bindings on the bridge's native network.
// Bridge forwarding evidence remains the sole source of port and presence.
func enrichWiredIPv4(clients []telemetry.WiredClient, arp, leases []telemetry.ClientObservation, settings config.WiredClients) {
	bindings := make(map[string]telemetry.ClientObservation)
	owners := make(map[netip.Addr]string)
	conflictingMAC := make(map[string]bool)
	conflictingIP := make(map[netip.Addr]bool)
	record := func(row telemetry.ClientObservation) {
		if previous, ok := bindings[row.MAC]; ok && previous.IP != row.IP {
			conflictingMAC[row.MAC] = true
		}
		if owner, ok := owners[row.IP]; ok && owner != row.MAC {
			conflictingIP[row.IP] = true
		}
		owners[row.IP] = row.MAC
		if previous := bindings[row.MAC]; previous.State != telemetry.ClientCurrent {
			bindings[row.MAC] = row
		}
	}
	for _, row := range arp {
		if row.Interface == settings.Bridge && row.VRF == "main" {
			record(row)
		}
	}
	// DHCP servers expose their interface, but their leases carry no VRF.
	// Keep the ARP scope as independent evidence before using a lease.
	scopedARP := make(map[string]bool, len(bindings))
	for mac := range bindings {
		scopedARP[mac] = true
	}
	for _, lease := range leases {
		if scopedARP[lease.MAC] {
			record(lease)
			continue
		}
		if owner, ok := owners[lease.IP]; ok && owner != lease.MAC {
			conflictingIP[lease.IP] = true
		}
	}

	for i := range clients {
		client := &clients[i]
		row := bindings[client.MAC]
		if client.VLAN == settings.UntaggedVLAN && row.State == telemetry.ClientCurrent &&
			!conflictingMAC[client.MAC] && !conflictingIP[row.IP] {
			client.IPv4 = row.IP
		}
	}
}

// wiredDHCPBindings reads current assignments from servers explicitly bound to
// the configured bridge. It does not use configured reservation addresses.
func (s session) wiredDHCPBindings(bridge string) []telemetry.ClientObservation {
	if err := writeSentence(s.conn, "/ip/dhcp-server/print",
		"=.proplist=name,interface,disabled,invalid"); err != nil {
		return nil
	}
	servers := make(map[string]string)
	ambiguous := make(map[string]bool)
	if err := s.readRows(func(fields map[string]string) {
		name, iface := clientScope(fields["name"]), clientScope(fields["interface"])
		if name == "" || !flagUnset(fields["disabled"]) || !flagUnset(fields["invalid"]) {
			return
		}
		if prior, ok := servers[name]; ok && prior != iface {
			ambiguous[name] = true
		}
		servers[name] = iface
	}); err != nil {
		return nil
	}
	found := false
	for name, iface := range servers {
		found = found || iface == bridge && !ambiguous[name]
	}
	if !found {
		return nil
	}
	if err := writeSentence(s.conn, "/ip/dhcp-server/lease/print",
		"=.proplist=status,expires-after,active-address,active-mac-address,active-server,disabled,block-access"); err != nil {
		return nil
	}
	rows, _ := s.readClientRows(func(fields map[string]string, at time.Time) (telemetry.ClientObservation, bool) {
		server := fields["active-server"]
		if server == "" || servers[server] != bridge || ambiguous[server] ||
			fields["active-address"] == "" || fields["active-mac-address"] == "" {
			return telemetry.ClientObservation{}, false
		}
		row, ok := dhcpObservation(fields, at)
		return row, ok && row.State == telemetry.ClientCurrent
	})
	return rows
}
