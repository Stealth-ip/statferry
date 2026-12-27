package projection

import (
	"net/netip"
	"time"

	"statferry/internal/proxmox"
)

func staticGuestIPv4(nic proxmox.NIC) netip.Addr {
	if nic.Key.Kind == proxmox.LXC && nic.MAC != "" &&
		nic.ConfiguredIPv4.Is4() && nic.ConfiguredIPv4.IsGlobalUnicast() {
		return nic.ConfiguredIPv4
	}
	return netip.Addr{}
}

func boundManagementIPv4(inv proxmox.Inventory, expectedBridge string) netip.Addr {
	m := inv.ManagementIPv4
	if m.Bridge != "" && (expectedBridge == "" || m.Bridge == expectedBridge) &&
		m.Addr.Is4() && m.Addr.IsGlobalUnicast() {
		return m.Addr
	}
	return netip.Addr{}
}

type configuredIPv4Claim struct {
	mac  string
	addr netip.Addr
}
type addressOwner struct {
	mac        string
	configured int
	conflicted bool
}
type routerIPClaim struct {
	addr       netip.Addr
	vlan       int
	conflicted bool
}
type pveIPv4Ledger struct {
	owners map[netip.Addr]addressOwner
	router map[string]routerIPClaim
}

func (l pveIPv4Ledger) record(addr netip.Addr, mac string, config bool) {
	o := l.owners[addr]
	if o.mac == "" {
		o.mac = mac
	} else if o.mac != mac {
		o.conflicted = true
	}
	if config {
		o.configured++
		o.conflicted = o.conflicted || o.configured > 1
	}
	l.owners[addr] = o
}

// ipv4Ledger checks every fresh address observation before choosing matches.
// Stopped and overflow configuration can still conflict. Separate bridges
// or origins must not be assumed to prove separate address spaces.
func (c *PVEMulti) ipv4Ledger(now time.Time, all []PVESnapshot) pveIPv4Ledger {
	now = c.evaluationTime(now)
	l := pveIPv4Ledger{owners: map[netip.Addr]addressOwner{}, router: map[string]routerIPClaim{}}
	for i, n := range c.nodes {
		if all[i].Fresh {
			for _, f := range n.ipv4 {
				l.record(f.addr, f.mac, true)
			}
		}
	}
	for _, n := range c.routers {
		if !n.fresh(now) {
			continue
		}
		for row, count := range n.rows {
			r := row.Client
			if !r.IPv4.Is4() || !r.IPv4.IsGlobalUnicast() {
				continue
			}
			l.record(r.IPv4, r.MAC, false)
			if prev, exists := l.router[r.MAC]; exists {
				prev.conflicted = true
				l.router[r.MAC] = prev
			} else {
				l.router[r.MAC] = routerIPClaim{addr: r.IPv4, vlan: r.VLAN, conflicted: count != 1}
			}
		}
	}
	return l
}

func (l pveIPv4Ledger) confirmed(ip netip.Addr, mac string) netip.Addr {
	o, ok := l.owners[ip]
	r := l.router[mac]
	if ok && !o.conflicted && o.mac == mac && (!r.addr.IsValid() || !r.conflicted && r.addr == ip) {
		return ip
	}
	return netip.Addr{}
}

func (l pveIPv4Ledger) enrich(client *PVELogicalClient, routerMatches int) {
	if client.IPv4.IsValid() {
		// No fallback when an independent address contradicts current config.
		client.IPv4 = l.confirmed(client.IPv4, client.MAC)
		return
	}
	// An unknown wire VLAN placeholder cannot join RouterOS evidence.
	// routerVLAN means an explicit tag or operator-confirmed native VLAN.
	r := l.router[client.MAC]
	if !client.ipv4Conflict && routerMatches == 1 && client.routerVLAN > 0 && r.vlan == client.routerVLAN {
		client.IPv4 = l.confirmed(r.addr, client.MAC)
	}
}
