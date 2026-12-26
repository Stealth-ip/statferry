package proxmox

import (
	"context"
	"encoding/json"
	"net"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

// LXCRuntimeSample describes an explicitly selected live container namespace
// interface matching current config. It is not a host bridge/FDB observation,
// a client attachment, a link state, or proof of reachability. It stays in
// memory for the current observation only and is not used by the inform encoder.
type LXCRuntimeSample struct {
	Name, MAC                    string
	Addresses                    []netip.Prefix
	RequestStartedAt, ObservedAt time.Time
}

type lxcClaim struct {
	index       int
	name, mac   string
	fingerprint [32]byte
}

type lxcRuntimePlan struct {
	guestIndex int
	path       string
	claims     []lxcClaim
	initialPID uint64
	startedAt  time.Time
}

func interfaceName(s string) bool {
	if len(s) == 0 || len(s) > 15 || s == "." || s == ".." {
		return false
	}
	for _, c := range s {
		if !(c >= '0' && c <= '9' || c >= 'a' && c <= 'z' || c >= 'A' && c <= 'Z' || c == '.' || c == '_' || c == '-') {
			return false
		}
	}
	return true
}

func unicastMAC(s string) string {
	mac, err := net.ParseMAC(s)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || mac.String() == "00:00:00:00:00:00" {
		return ""
	}
	return mac.String()
}

// eligibleLXCClaims additionally scans all configured netN declarations,
// including excluded bridges, for duplicate names/MACs. Never use an excluded
// declaration as an observation candidate; only existing scoped NICs qualify.
func eligibleLXCClaims(raw json.RawMessage, nics []NIC) []lxcClaim {
	config := uniqueObject(raw, 1024)
	if config == nil {
		return nil
	}
	type claim struct{ name, mac string }
	all := map[int]claim{}
	names, macs := map[string]int{}, map[string]int{}
	for k, v := range config {
		if !strings.HasPrefix(k, "net") || len(k) <= 3 || k[3] < '0' || k[3] > '9' {
			continue
		}
		idx, err := strconv.Atoi(k[3:])
		if err != nil || idx < 0 || idx > 255 || strconv.Itoa(idx) != k[3:] {
			return nil
		}
		var property string
		if json.Unmarshal(v, &property) != nil || len(property) == 0 || len(property) > 4096 {
			return nil
		}
		props := map[string]string{}
		for j, p := range strings.Split(property, ",") {
			key, val, ok := strings.Cut(p, "=")
			if !ok && j == 0 {
				key, val, ok = "name", p, true
			}
			if !ok || key == "" || val == "" || props[key] != "" {
				return nil
			}
			props[key] = val
		}
		// Count even non-veth or excluded declarations with the same identity.
		name, mac := props["name"], unicastMAC(props["hwaddr"])
		if name != "" {
			names[name]++
		}
		if mac != "" {
			macs[mac]++
		}
		if interfaceName(name) && mac != "" && (props["type"] == "" || props["type"] == "veth") {
			all[idx] = claim{name, mac}
		}
	}
	var out []lxcClaim
	for _, n := range nics {
		c, ok := all[n.Key.Index]
		if ok && n.Key.Kind == LXC && !n.AdministrativelyDown && n.MAC == c.mac && names[c.name] == 1 && macs[c.mac] == 1 {
			out = append(out, lxcClaim{n.Key.Index, c.name, c.mac, n.ConfigFingerprint})
		}
	}
	return out
}

type lxcRuntimeRow struct {
	name, mac   string
	claimedMACs []string
	addresses   []netip.Prefix
	valid       bool
}

// Parse addresses conservatively without masking away the actual host bits.
func lxcAddress(value, family string, prefix int) (netip.Prefix, bool) {
	addr, err := netip.ParseAddr(value)
	if err != nil || addr.Zone() != "" || addr.Is4In6() ||
		(family == "inet" && !addr.Is4()) || (family == "inet6" && !addr.Is6()) ||
		(family != "inet" && family != "inet6") || prefix < 0 || prefix > addr.BitLen() {
		return netip.Prefix{}, false
	}
	return netip.PrefixFrom(addr, prefix), true
}
func legacyAddress(raw json.RawMessage, family string) (netip.Prefix, bool) {
	var value string
	if json.Unmarshal(raw, &value) != nil {
		return netip.Prefix{}, false
	}
	p, err := netip.ParsePrefix(value)
	if err != nil {
		return netip.Prefix{}, false
	}
	return lxcAddress(p.Addr().String(), family, p.Bits())
}

// PVE documents prefix as an integer, but the Perl API also returns the
// canonical decimal string form on real hosts. Accept only these two
// encodings; family-specific bounds are checked by lxcAddress.
func lxcPrefix(raw json.RawMessage) (int, bool) {
	var number *int
	if json.Unmarshal(raw, &number) == nil && number != nil {
		return *number, *number >= 0 && *number <= 128 && strconv.Itoa(*number) == string(raw)
	}
	var value string
	if json.Unmarshal(raw, &value) != nil || len(value) == 0 || len(value) > 3 {
		return 0, false
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	prefix, err := strconv.Atoi(value)
	return prefix, err == nil && strconv.Itoa(prefix) == value && prefix <= 128
}
func parseLXCAddresses(fields map[string]json.RawMessage) ([]netip.Prefix, bool) {
	var result []netip.Prefix
	modern, exists := fields["ip-addresses"]
	if exists {
		var rows []json.RawMessage
		if json.Unmarshal(modern, &rows) != nil || rows == nil || len(rows) > 128 {
			return nil, false
		}
		seen := map[netip.Addr]bool{}
		for _, r := range rows {
			row := uniqueObject(r, 16)
			var value, family string
			prefix, validPrefix := lxcPrefix(row["prefix"])
			if row == nil || json.Unmarshal(row["ip-address"], &value) != nil ||
				json.Unmarshal(row["ip-address-type"], &family) != nil ||
				!validPrefix {
				return nil, false
			}
			p, ok := lxcAddress(value, family, prefix)
			if !ok || seen[p.Addr()] {
				return nil, false
			}
			seen[p.Addr()] = true
			result = append(result, p)
		}
	}
	for _, family := range []string{"inet", "inet6"} {
		raw, existsLegacy := fields[family]
		if !existsLegacy {
			continue
		}
		p, ok := legacyAddress(raw, family)
		if !ok {
			return nil, false
		}
		if exists {
			// PVE 9 also includes the last address of each family in its
			// deprecated scalar fields. It must be present in the full array.
			if !slices.Contains(result, p) {
				return nil, false
			}
		} else {
			result = append(result, p)
		}
	}
	// Only preserve addresses with the modern array or a valid legacy
	// address field; an otherwise valid MAC still provides observation.
	return result, true
}

func parseLXCRows(raw json.RawMessage) []lxcRuntimeRow {
	var items []json.RawMessage
	if json.Unmarshal(raw, &items) != nil || items == nil || len(items) > 256 {
		return nil
	}
	rows := make([]lxcRuntimeRow, 0, len(items))
	for _, item := range items {
		fields := uniqueObject(item, 32)
		if fields == nil {
			return nil
		}
		var name, modern, legacy string
		if json.Unmarshal(fields["name"], &name) != nil || len(name) > 128 || name == "" {
			return nil
		}
		row := lxcRuntimeRow{name: name}
		modernRaw, hasModern := fields["hardware-address"]
		legacyRaw, hasLegacy := fields["hwaddr"]
		if hasModern {
			_ = json.Unmarshal(modernRaw, &modern)
			row.mac = unicastMAC(modern)
		}
		if hasLegacy {
			_ = json.Unmarshal(legacyRaw, &legacy)
			if !hasModern {
				row.mac = unicastMAC(legacy)
			}
		}
		// A conflicting legacy identity cannot silently override modern evidence.
		sameMAC := !hasModern || !hasLegacy || unicastMAC(legacy) == row.mac
		for _, value := range []string{modern, legacy} {
			if mac := unicastMAC(value); mac != "" && !slices.Contains(row.claimedMACs, mac) {
				row.claimedMACs = append(row.claimedMACs, mac)
			}
		}
		row.addresses, row.valid = parseLXCAddresses(fields)
		if !row.valid {
			return nil
		}
		row.valid = row.valid && sameMAC && interfaceName(name) && row.mac != ""
		rows = append(rows, row)
	}
	return rows
}

func lxcRuntimeMACContradiction(raw json.RawMessage, claims []lxcClaim) bool {
	rows := parseLXCRows(raw)
	for _, claim := range claims {
		count := 0
		different := false
		for _, row := range rows {
			if row.name != claim.name {
				continue
			}
			count++
			if row.valid && row.mac != "" && row.mac != claim.mac {
				different = true
			}
		}
		if count == 1 && different {
			return true
		}
	}
	return false
}

func matchLXCRuntime(raw json.RawMessage, claims []lxcClaim, startedAt, observedAt time.Time) map[int]*LXCRuntimeSample {
	rows := parseLXCRows(raw)
	if rows == nil {
		return nil
	}
	names, macs := map[string]int{}, map[string]int{}
	ips := map[netip.Addr]int{}
	for _, r := range rows {
		names[r.name]++
		for _, mac := range r.claimedMACs {
			macs[mac]++
		}
		for _, p := range r.addresses {
			ips[p.Addr()]++
		}
	}
	out := map[int]*LXCRuntimeSample{}
	for _, claim := range claims {
		for _, r := range rows {
			if !r.valid || r.name != claim.name || r.mac != claim.mac || names[r.name] != 1 || macs[r.mac] != 1 {
				continue
			}
			var addresses []netip.Prefix
			conflict := false
			for _, p := range r.addresses {
				if !p.Addr().IsGlobalUnicast() {
					continue
				}
				if ips[p.Addr()] != 1 {
					conflict = true
					break
				}
				addresses = append(addresses, p)
			}
			if conflict {
				continue
			}
			slices.SortFunc(addresses, func(a, b netip.Prefix) int {
				if c := a.Addr().Compare(b.Addr()); c != 0 {
					return c
				}
				return a.Bits() - b.Bits()
			})
			out[claim.index] = &LXCRuntimeSample{Name: r.name, MAC: r.mac, Addresses: addresses, RequestStartedAt: startedAt, ObservedAt: observedAt}
		}
	}
	return out
}

// observeLXCRuntime never caches prior reads, performs only bounded optional
// GETs, checks exact selected config again and brackets namespace inventory
// with host running status. Keep the base inventory on optional failure.
func (a *Adapter) observeLXCRuntime(ctx context.Context, guests []Guest, plans []lxcRuntimePlan) int {
	if len(plans) == 0 {
		return 0
	}
	macOwners := map[string]int{}
	for _, g := range guests {
		for _, n := range g.NICs {
			if n.MAC != "" {
				macOwners[n.MAC]++
			}
		}
	}
	eligible := 0
	for _, plan := range plans {
		g := &guests[plan.guestIndex]
		claims := slices.DeleteFunc(slices.Clone(plan.claims), func(c lxcClaim) bool { return macOwners[c.mac] != 1 })
		eligible += len(claims)
		if len(claims) == 0 || ctx.Err() != nil {
			continue
		}
		a.readLXCRuntime(ctx, g, plan, claims)
	}
	// Even separately matched endpoints cannot claim the same address in this
	// inventory. Fail closed rather than attribute it to either selected NIC.
	owners := map[netip.Addr]int{}
	for _, g := range guests {
		for _, n := range g.NICs {
			if n.lxcRuntime != nil {
				for _, p := range n.lxcRuntime.Addresses {
					owners[p.Addr()]++
				}
			}
		}
	}
	for i := range guests {
		for j := range guests[i].NICs {
			n := &guests[i].NICs[j]
			if n.lxcRuntime != nil {
				for _, p := range n.lxcRuntime.Addresses {
					if owners[p.Addr()] != 1 {
						n.lxcRuntime = nil
						break
					}
				}
			}
		}
	}
	return eligible
}

// Runtime is not a cumulative metric, but reject malformed epoch evidence
// or a change in the reported init PID while obtaining the namespace read.
func lxcStatusPID(raw json.RawMessage) (uint64, bool) {
	fields := uniqueObject(raw, 256)
	if fields == nil {
		return 0, false
	}
	value, exists := fields["pid"]
	if !exists {
		return 0, true
	}
	pid, ok := parseCounter(value)
	return pid, ok && pid > 0
}
func (a *Adapter) readLXCRuntime(ctx context.Context, g *Guest, plan lxcRuntimePlan, claims []lxcClaim) {
	optional, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	var raw, configRaw, statusRaw json.RawMessage
	if a.get(optional, plan.path+"/interfaces", false, &raw) != nil {
		return
	}
	observed := time.Now()
	if a.get(optional, plan.path+"/config", true, &configRaw) != nil {
		return
	}
	current, template, locked, err := parseConfig(configRaw, a.sourceID, LXC, g.VMID, a.settings.Bridges)
	if err != nil {
		return
	}
	if template || locked || !sameConfiguredNICs(g.NICs, current) {
		withdrawUncertainGuest(g, current)
		return
	}
	verified := eligibleLXCClaims(configRaw, current)
	if a.get(optional, plan.path+"/status/current", false, &statusRaw) != nil {
		return
	}
	var status guestStatus
	if json.Unmarshal(statusRaw, &status) != nil {
		return
	}
	if status.VMID != g.VMID || status.Status != "running" || status.Lock != "" || bool(status.Template) {
		withdrawUncertainGuest(g, g.NICs)
		return
	}
	postPID, validPID := lxcStatusPID(statusRaw)
	if !validPID || optional.Err() != nil {
		return
	}
	if plan.initialPID != postPID {
		withdrawUncertainGuest(g, g.NICs)
		return
	}
	// Confirm the same allowed NIC, name, MAC, and full config fingerprint.
	claims = slices.DeleteFunc(claims, func(c lxcClaim) bool { return !slices.Contains(verified, c) })
	// A recognized, unique live interface with a different valid MAC
	// contradicts its configured logical identity. Malformed or absent
	// namespace evidence is only unavailable, not a positive contradiction.
	if lxcRuntimeMACContradiction(raw, claims) {
		withdrawUncertainGuest(g, g.NICs)
		return
	}
	matches := matchLXCRuntime(raw, claims, plan.startedAt, observed)
	for i := range g.NICs {
		g.NICs[i].lxcRuntime = matches[g.NICs[i].Key.Index]
	}
}
func freshLXCRuntime(n NIC, inventoryAt, now time.Time, maxAge time.Duration) bool {
	s := n.lxcRuntime
	return n.Key.Kind == LXC && !n.AdministrativelyDown && s != nil && s.MAC == n.MAC && maxAge > 0 &&
		!s.RequestStartedAt.IsZero() && !s.ObservedAt.Before(s.RequestStartedAt) && !s.ObservedAt.After(inventoryAt) &&
		!inventoryAt.After(now) && now.Sub(s.RequestStartedAt) <= maxAge
}

// LXCRuntime returns a copy of fresh, scope-bound observed namespace data.
// It deliberately has no persistence or UniFi attachment semantics.
func (i Inventory) LXCRuntime(key NICKey, now time.Time, maxAge time.Duration) (LXCRuntimeSample, bool) {
	if key.SourceID != i.SourceID || key.Kind != LXC {
		return LXCRuntimeSample{}, false
	}
	for _, g := range i.Guests {
		if g.Kind != LXC || g.VMID != key.VMID || g.State != Running {
			continue
		}
		for _, n := range g.NICs {
			if n.Key == key && freshLXCRuntime(n, i.ObservedAt, now, maxAge) {
				result := *n.lxcRuntime
				result.Addresses = slices.Clone(result.Addresses)
				return result, true
			}
		}
	}
	return LXCRuntimeSample{}, false
}

// LXCRuntimeCounts returns count-only diagnostics; no interface, MAC or IP
// identities are printed or written to state by StatFerry.
func (i Inventory) LXCRuntimeCounts(now time.Time, maxAge time.Duration) (matched, addresses int) {
	for _, g := range i.Guests {
		if g.Kind == LXC && g.State == Running {
			for _, n := range g.NICs {
				if freshLXCRuntime(n, i.ObservedAt, now, maxAge) {
					matched++
					addresses += len(n.lxcRuntime.Addresses)
				}
			}
		}
	}
	return
}
