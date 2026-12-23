package routeros

import (
	"net/netip"
	"strconv"
	"strings"

	"statferry/internal/config"
)

func rb5009(board string) bool {
	switch board {
	case "RB5009UG+S+", "RB5009UG+S+IN", "RB5009UPr+S+", "RB5009UPr+S+IN":
		return true
	}
	return false
}

// ObserveCompanionLAN enables per-poll slot resolution on identified RB5009 boards.
func (c *Collector) ObserveCompanionLAN(ports []config.LANPort, gateway []config.Port) {
	c.companion = &companionLAN{ports: ports, gateway: gateway}
}

type companionLAN struct {
	ports   []config.LANPort
	gateway []config.Port
}

type companionResolution struct {
	slots       [8]string
	wanResolved bool
	members     map[string]int
}

func (c companionLAN) resolve(s session, ports []PhysicalPort, names map[string]int, routes []activeRoute, bridge string) companionResolution {
	return c.resolveWithMembers(s, ports, names, routes, bridge, nil, nil)
}

func (c companionLAN) resolveWithMembers(s session, ports []PhysicalPort, names map[string]int, routes []activeRoute, bridge string, members map[string]int, autoWAN map[string]bool) companionResolution {
	var result companionResolution
	slots := &result.slots
	var reserved [8]bool
	byName := make(map[string]PhysicalPort, len(ports))
	byDefault := make(map[string]PhysicalPort, len(ports))
	for _, port := range ports {
		byName[port.Name] = port
		byDefault[port.DefaultName] = port
	}
	resolve := func(source string) string {
		// Preserve exact names, including non-Ethernet interfaces and rows whose
		// counters are unavailable. Only a missing exact name can use an alias.
		if names[source] == 0 {
			if port, found := byDefault[source]; found && !port.IdentityAmbiguous && names[port.Name] == 1 {
				return port.Name
			}
		}
		return source
	}
	claimed := make(map[string]bool)
	var wanCandidates []string
	for _, port := range c.gateway {
		source := resolve(port.CounterSource)
		claimed[source] = true
		if port.Role == "wan" {
			wanCandidates = append(wanCandidates, source)
		}
	}
	explicitSources := make(map[string]int, len(c.ports))
	for _, port := range c.ports {
		explicitSources[resolve(port.CounterSource)]++
	}
	for _, port := range c.ports {
		i, source := port.Slot-1, resolve(port.CounterSource)
		// Never let conflicting explicit mappings publish the same source
		// or silently repurpose the reserved slots via automatic mapping.
		reserved[i] = true
		if !claimed[source] && explicitSources[source] == 1 {
			slots[i] = source
		}
	}
	for source := range explicitSources {
		claimed[source] = true
	}
	var defaults int
	for _, route := range routes {
		if route.prefix.Bits() == 0 {
			defaults++
			wanCandidates = append(wanCandidates, routeInterface(route.immediateGateway))
		}
	}
	wan, resolved := autoWAN, autoWAN != nil
	if autoWAN == nil {
		wan, resolved = s.wanUnderlays(wanCandidates, byName, names)
	}
	for i, source := range slots {
		if wan[source] {
			slots[i] = ""
		}
	}
	if defaults != 1 || !resolved {
		return result
	}
	result.wanResolved = true
	var candidates [8]string
	for i := range candidates {
		name := "ether" + strconv.Itoa(i+1)
		port, found := byDefault[name]
		if !found || reserved[i] || port.IdentityAmbiguous || names[port.Name] != 1 ||
			claimed[port.Name] || wan[port.Name] || (port.Name != name && names[name] != 0) {
			continue
		}
		candidates[i] = port.Name
	}
	if candidates == ([8]string{}) {
		return result
	}
	result.members = members
	if result.members == nil {
		result.members = s.bridgeMembers(bridge)
	}
	if result.members == nil {
		// Distinguish an attempted read from an unnecessary one.
		result.members = map[string]int{}
	}
	for i, source := range candidates {
		if result.members[source] == 1 {
			slots[i] = source
		}
	}
	return result
}

func routeInterface(gateway string) string {
	if strings.Contains(gateway, ",") {
		return ""
	}
	if hop, iface, found := strings.Cut(gateway, "%"); found {
		if addr, err := netip.ParseAddr(hop); err == nil && addr.Is4() &&
			validInterfaceName(iface) && !strings.Contains(iface, "%") {
			return iface
		}
		return ""
	}
	// PPPoE routes can report the interface directly.
	return gateway
}

func (s session) wanUnderlays(candidates []string, physical map[string]PhysicalPort, names map[string]int) (map[string]bool, bool) {
	return s.wanUnderlaysWithParents(candidates, physical, names, s.wanParents)
}

func (s session) wanUnderlaysWithParents(candidates []string, physical map[string]PhysicalPort, names map[string]int, readParents func() map[string]string) (map[string]bool, bool) {
	wan := make(map[string]bool)
	resolved := true
	var parents map[string]string
	for _, source := range candidates {
		seen := make(map[string]bool)
		for {
			if !validInterfaceName(source) || strings.ContainsAny(source, ",%") || names[source] != 1 || seen[source] {
				resolved = false
				break
			}
			seen[source], wan[source] = true, true
			if port, ok := physical[source]; ok {
				resolved = resolved && !port.IdentityAmbiguous
				break
			}
			if parents == nil {
				parents = readParents()
			}
			source = parents[source]
		}
	}
	return wan, resolved
}

func (s session) wanParents() map[string]string {
	parents := make(map[string]string)
	for _, query := range []string{"/interface/vlan/print", "/interface/pppoe-client/print"} {
		if writeSentence(s.conn, query, "=.proplist=name,interface") != nil {
			break
		}
		if err := s.readRows(func(row map[string]string) {
			name, parent := row["name"], row["interface"]
			if _, duplicate := parents[name]; duplicate {
				parent = ""
			}
			parents[name] = parent
		}); err != nil {
			// Either table could contain another claim to an interface name.
			return map[string]string{}
		}
	}
	return parents
}

func (s session) bridgeMembers(bridge string) map[string]int {
	if writeSentence(s.conn, "/interface/bridge/port/print", "=.proplist=bridge,interface,disabled,invalid") != nil {
		return nil
	}
	members := make(map[string]int)
	if err := s.readTelemetryRows(func(row map[string]string) {
		name := row["interface"]
		if !validInterfaceName(row["bridge"]) || (bridge != "" && row["bridge"] != bridge) ||
			!flagUnset(row["disabled"]) || !flagUnset(row["invalid"]) {
			// Conflicting membership also makes a later eligible row ambiguous.
			members[name] += 2
			return
		}
		members[name]++
	}, true); err != nil {
		return nil
	}
	return members
}
