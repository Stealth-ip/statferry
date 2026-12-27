package proxmox

import (
	"context"
	"encoding/json"
	"net/netip"
	"time"
)

// ManagementIPv4 is a fresh static address from the exact selected bridge's
// configuration, not a reachability test or an address inferred from API DNS.
type ManagementIPv4 struct {
	Bridge string
	Addr   netip.Addr
}

func staticIPv4(s string) netip.Addr {
	ip, err := netip.ParsePrefix(s)
	if err != nil || !ip.Addr().Is4() || !ip.Addr().IsGlobalUnicast() {
		return netip.Addr{}
	}
	// Reject a subnet identifier or directed broadcast. /31 point-to-point
	// and /32 host addresses do not have reserved network/broadcast hosts.
	if ip.Bits() < 31 {
		b := ip.Addr().As4()
		v := uint32(b[0])<<24 | uint32(b[1])<<16 | uint32(b[2])<<8 | uint32(b[3])
		hostMask := ^uint32(0) >> ip.Bits()
		if v&hostMask == 0 || v&hostMask == hostMask {
			return netip.Addr{}
		}
	}
	return ip.Addr()
}

func parseManagementIPv4(raw json.RawMessage, bridge string) netip.Addr {
	row := uniqueObject(raw, 128)
	if row == nil {
		return netip.Addr{}
	}
	str := func(key string) string {
		var s string
		_ = json.Unmarshal(row[key], &s)
		return s
	}
	if kind := str("type"); kind != "bridge" && kind != "OVSBridge" {
		return netip.Addr{}
	}
	if str("method") != "static" {
		return netip.Addr{}
	}
	if _, present := row["iface"]; present && str("iface") != bridge {
		return netip.Addr{}
	}
	addr := staticIPv4(str("cidr"))
	if _, present := row["address"]; present && str("address") != addr.String() {
		return netip.Addr{}
	}
	return addr
}

func (a *Adapter) managementIPv4(parent context.Context, nodePath string) ManagementIPv4 {
	// A sole scoped bridge gives us an exact target. No scan of other node
	// interfaces, guessing from the API address or fallback address.
	if len(a.settings.Bridges) != 1 || !interfaceName(a.settings.Bridges[0]) {
		return ManagementIPv4{}
	}
	bridge := a.settings.Bridges[0]
	ctx, cancel := context.WithTimeout(parent, min(time.Second, a.timeout))
	defer cancel()
	var raw json.RawMessage
	if err := a.get(ctx, nodePath+"/network/"+bridge, false, &raw); err != nil {
		return ManagementIPv4{}
	}
	if addr := parseManagementIPv4(raw, bridge); addr.IsValid() {
		return ManagementIPv4{Bridge: bridge, Addr: addr}
	}
	return ManagementIPv4{}
}
