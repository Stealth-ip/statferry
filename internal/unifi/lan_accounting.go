package unifi

import (
	"net"
	"net/netip"
	"statferry/internal/telemetry"
)

// Attach accounting only to the exact Phase-A logical LAN port, never
// physical port or switch MAC table. Counter orientation is client-relative.
func populateLANAccounting(fields map[string]any, gateway, peer string, snapshot telemetry.Snapshot, totals []telemetry.ConntrackTotal) (int, bool) {
	if totals == nil || len(totals) > telemetry.MaxConntrackBindings || snapshot.Freshness != telemetry.Fresh || !snapshot.LANAssociation.Valid() || snapshot.CompanionLAN == nil {
		return 0, false
	}
	logical, ok := gatewayProfile.Port(gatewayProfile.LogicalUplink)
	if !ok {
		return 0, false
	}
	ports, ok := fields["port_table"].([]map[string]any)
	if !ok {
		return 0, false
	}
	var row map[string]any
	for _, p := range ports {
		if p["port_idx"] == logical.Slot || p["ifname"] == logical.Interface {
			if row != nil || p["port_idx"] != logical.Slot || p["ifname"] != logical.Interface || p["name"] != logical.Interface || p["mac"] != gateway || p["up"] != true || p["is_uplink"] != false {
				return 0, false
			}
			row = p
		}
	}
	if row == nil || row["mac_table"] != nil {
		return 0, false
	}
	counts := map[string]int{}
	ips := map[string]int{}
	for _, c := range snapshot.WiredClients {
		counts[c.MAC]++
		ips[c.IPv4.String()]++
	}
	seen := map[string]bool{}
	out := make([]map[string]any, 0, len(totals))
	for _, t := range totals {
		b := t.Binding
		mac, err := net.ParseMAC(b.MAC)
		if err != nil || len(mac) != 6 || mac.String() != b.MAC || mac[0]&1 != 0 || [6]byte(mac) == [6]byte{} || b.MAC == gateway || b.MAC == peer || b.VLAN != 1 || seen[b.MAC] || counts[b.MAC] != 1 || !b.IP.Is4() || b.IP == snapshot.LANAssociation.IPv4.Addr() || !snapshot.LANAssociation.IPv4.Contains(b.IP) || !(telemetry.LANAssociation{Bridge: snapshot.LANAssociation.Bridge, IPv4: netip.PrefixFrom(b.IP, snapshot.LANAssociation.IPv4.Bits())}).Valid() {
			return 0, false
		}
		mapped := 0
		for _, name := range snapshot.CompanionLAN {
			if name != "" && name == b.Interface {
				mapped++
			}
		}
		if mapped != 1 {
			return 0, false
		}
		current := false
		for _, c := range snapshot.WiredClients {
			if c.MAC != b.MAC || c.Interface != b.Interface || c.VLAN != b.VLAN {
				continue
			}
			switch b.Evidence {
			case telemetry.ConntrackReachable:
				current = c.IPv4 == b.IP && ips[b.IP.String()] == 1
			case telemetry.ConntrackConfigured:
				// A separate source proof is required. Never infer it from
				// a display IP, guest config or mere presence of the MAC.
				proofs := 0
				conflict := false
				for _, proof := range snapshot.ConfiguredAccountingBindings {
					if proof == b {
						proofs++
					} else if proof.MAC == b.MAC || proof.IP == b.IP {
						conflict = true
					}
				}
				current = proofs == 1 && !conflict &&
					(!c.IPv4.IsValid() && ips[b.IP.String()] == 0 || c.IPv4 == b.IP && ips[b.IP.String()] == 1) &&
					(t.Upload != 0 || t.Download != 0)
			}
			break
		}
		if !current {
			return 0, false
		}
		seen[b.MAC] = true
		out = append(out, map[string]any{"mac": b.MAC, "ip": b.IP.String(), "vlan": b.VLAN, "age": 0, "static": false, "rx_bytes": t.Download, "tx_bytes": t.Upload})
	}
	row["mac_table"] = out
	return len(out), true
}
