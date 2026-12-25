package routeros

import (
	"context"
	"errors"
	"fmt"
	"maps"
	"net/netip"
	"strings"

	"statferry/internal/config"
)

var errAutoMapping = errors.New("automatic mapping requires an identified RB5009, one active main IPv4 default route with a unique Ethernet underlay and one LAN bridge; configure explicit ports if discovery is ambiguous")

// ErrAutoMappingChanged is a current-poll mapping loss, not a transport error.
var ErrAutoMappingChanged = errors.New("automatic WAN or LAN mapping changed or unavailable")

// AutoMapping records the startup evidence in memory. It never changes the
// controller's virtual WAN assignment or persists a router observation.
type AutoMapping struct {
	wan, bridge, wanFactory string
	bridgeOverride          string
	wanPath                 map[string]bool
	physicalClaims          map[string]string
	switchSlots             [10]string
	switchUplink            string
	switchMembers           [10]bool
}

// Ports returns the conventional gateway slots, not a controller port change.
// A companion owns the physical LAN counters instead of the bridge aggregate.
func (m AutoMapping) Ports(companion bool) []config.Port {
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: m.wan}}
	if !companion {
		ports = append(ports, config.Port{Slot: 1, Role: "lan", CounterSource: m.bridge})
	}
	return ports
}

func (m AutoMapping) Bridge() string { return m.bridge }

// SwitchLayout requires the complete, unique RB5009 physical inventory.
// Flex positions 9 (copper combo) and 10 (SFP) are alternatives, not two links.
func (m AutoMapping) SwitchLayout() ([]config.LANPort, int, error) {
	var ports []config.LANPort
	uplink := m.switchUplinkSlot()
	for i, source := range m.switchSlots {
		if i == 8 {
			continue
		}
		if source == "" || uplink == 0 {
			return nil, 0, errSwitchMapping
		}
		ports = append(ports, config.LANPort{Slot: i + 1, CounterSource: source})
	}
	return ports, uplink, nil
}

var errSwitchMapping = errors.New("switch-only requires all nine unambiguous RB5009 physical ports and a supported uplink")
var errExplicitSwitchMapping = errors.New("switch.uplink requires an identified RB5009 with all nine unambiguous physical ports and a direct, enabled uplink in a confirmed bridge")

func (m AutoMapping) switchUplinkSlot() int {
	if m.switchUplink != "" {
		return physicalSwitchSlot(m.switchUplink)
	}
	return physicalSwitchSlot(m.wanFactory)
}

// SwitchLANPort reports ports eligible for LAN topology observations, not
// whether a port is currently connected. Explicit L2 mode scopes them to the
// verified uplink bridge; the routed variant retains its existing behavior.
func (m AutoMapping) SwitchLANPort(slot int) bool {
	return slot >= 1 && slot <= len(m.switchSlots) && m.switchSlots[slot-1] != "" &&
		slot != m.switchUplinkSlot() && (m.switchUplink == "" || m.switchMembers[slot-1])
}

func physicalSwitchSlot(factory string) int {
	if rb5009CopperPort(factory) {
		return int(factory[5] - '0')
	}
	if factory == "sfp-sfpplus1" {
		return 10
	}
	return 0
}

func switchPhysicalSlots(ports []PhysicalPort, names map[string]int) [10]string {
	var slots [10]string
	counts := make(map[int]int)
	for _, port := range ports {
		slot := physicalSwitchSlot(port.DefaultName)
		if slot == 0 {
			continue
		}
		counts[slot]++
		if !port.IdentityAmbiguous && names[port.Name] == 1 && (port.DefaultName == port.Name || names[port.DefaultName] == 0) {
			slots[slot-1] = port.Name
		}
	}
	for slot, count := range counts {
		if count != 1 {
			slots[slot-1] = ""
		}
	}
	return slots
}

func (c *Collector) DiscoverSwitchMapping(ctx context.Context, bridge, uplink string) (AutoMapping, error) {
	m, err := c.discoverMapping(ctx, bridge, uplink)
	if err != nil {
		return AutoMapping{}, err
	}
	if _, _, err := m.SwitchLayout(); err != nil {
		return AutoMapping{}, err
	}
	return m, nil
}
func (c *Collector) ObserveSwitchMapping(mapping AutoMapping) {
	c.ObserveAutoMapping(mapping)
	c.switchOnly = true
}

func (c *Collector) ObserveAutoMapping(mapping AutoMapping) {
	c.autoMapping = &mapping
}

// DiscoverAutoMapping reads a bounded, authenticated snapshot before inform
// starts. Discovery is only used for configurations without a gateway map.
func (c *Collector) DiscoverAutoMapping(parent context.Context, bridgeOverride string) (AutoMapping, error) {
	return c.discoverMapping(parent, bridgeOverride, "")
}

func (c *Collector) discoverMapping(parent context.Context, bridgeOverride, uplink string) (AutoMapping, error) {
	mappingErr := errAutoMapping
	if uplink != "" {
		mappingErr = errExplicitSwitchMapping
	}
	ctx, cancel := context.WithTimeout(parent, c.polling.Timeout)
	defer cancel()
	s, closeSession, err := c.openSession(ctx)
	if err != nil {
		return AutoMapping{}, err
	}
	defer closeSession()
	_, board, err := s.readResources(true, true)
	if err != nil || !rb5009(board) {
		return AutoMapping{}, mappingErr
	}
	_, names, err := s.readInterfaces(true)
	if err != nil {
		return AutoMapping{}, mappingErr
	}
	inventory, err := s.discoveryEthernetInventory(ethernetInventoryProjection)
	if err != nil {
		return AutoMapping{}, mappingErr
	}
	var routes []activeRoute
	if uplink == "" {
		routes = s.discoveryRoutes()
	}
	mapping, _, ok := s.resolveMapping(board, names, inventory, routes, bridgeOverride, uplink)
	if !ok || ctx.Err() != nil {
		return AutoMapping{}, mappingErr
	}
	return mapping, nil
}

func (m AutoMapping) same(other AutoMapping) bool {
	return m.wan == other.wan && m.bridge == other.bridge && m.wanFactory == other.wanFactory &&
		maps.Equal(m.wanPath, other.wanPath) && m.switchUplink == other.switchUplink && m.switchMembers == other.switchMembers
}

func (s session) resolveMapping(board string, names map[string]int, ports []PhysicalPort, routes []activeRoute, bridge, uplink string) (AutoMapping, map[string]int, bool) {
	if uplink == "" {
		return s.resolveAutoMapping(board, names, ports, routes, bridge)
	}
	return s.resolveBridgedSwitchMapping(board, names, ports, bridge, uplink)
}

// Resolve an explicit L2 uplink by factory identity, not a configured label
// or a management route. Its membership determines the single monitored
// bridge. Missing, duplicate or logical members cannot establish this map.
func (s session) resolveBridgedSwitchMapping(board string, names map[string]int, ports []PhysicalPort, override, uplink string) (AutoMapping, map[string]int, bool) {
	if !rb5009(board) {
		return AutoMapping{}, nil, false
	}
	m := AutoMapping{bridgeOverride: override, switchUplink: uplink, switchSlots: switchPhysicalSlots(ports, names)}
	if _, _, err := m.SwitchLayout(); err != nil {
		return AutoMapping{}, nil, false
	}
	members, ok := s.discoveryMembership()
	if !ok {
		return AutoMapping{}, nil, false
	}
	uplinkRows := members[m.switchSlots[m.switchUplinkSlot()-1]]
	if len(uplinkRows) != 1 || !uplinkRows[0].enabled {
		return AutoMapping{}, nil, false
	}
	m.bridge = uplinkRows[0].bridge
	if (override != "" && m.bridge != override) || names[m.bridge] != 1 {
		return AutoMapping{}, nil, false
	}
	for _, port := range ports {
		if port.Name == m.bridge {
			return AutoMapping{}, nil, false
		}
	}
	slots := make(map[string]int, len(m.switchSlots))
	for i, name := range m.switchSlots {
		if name != "" {
			slots[name] = i
		}
	}
	counts := make(map[string]int)
	for name, rows := range members {
		for _, row := range rows {
			if row.bridge != m.bridge || !row.enabled {
				continue
			}
			i, physical := slots[name]
			if !physical || len(rows) != 1 {
				return AutoMapping{}, nil, false
			}
			m.switchMembers[i] = true
			counts[name] = 1
		}
	}
	if !s.confirmDiscoveryBridge(m.bridge) {
		return AutoMapping{}, nil, false
	}
	return m, counts, true
}

// The active route table must be a complete, well-formed response; unlike
// optional SLA observations, an omitted malformed default could change roles.
func (s session) discoveryRoutes() []activeRoute {
	if writeSentence(s.conn, "/ip/route/print", "?active=true", "?routing-table=main",
		"=.proplist=dst-address,active,routing-table,immediate-gw") != nil {
		return nil
	}
	routes := make([]activeRoute, 0)
	valid := true
	if err := s.readTelemetryRows(func(row map[string]string) {
		prefix, err := netip.ParsePrefix(row["dst-address"])
		if err != nil || !prefix.Addr().Is4() || row["active"] != "true" || row["routing-table"] != "main" {
			valid = false
			return
		}
		routes = append(routes, activeRoute{prefix, row["immediate-gw"]})
	}, true); err != nil || !valid {
		return nil
	}
	return routes
}

func rb5009CopperPort(name string) bool {
	return len(name) == len("ether1") && strings.HasPrefix(name, "ether") &&
		name[5] >= '1' && name[5] <= '8'
}

func (s session) resolveAutoMapping(board string, names map[string]int, ports []PhysicalPort, routes []activeRoute, override string) (AutoMapping, map[string]int, bool) {
	var mapping AutoMapping
	var defaults int
	for _, route := range routes {
		if route.prefix.Bits() == 0 {
			defaults++
			mapping.wan = routeInterface(route.immediateGateway)
		}
	}
	if !rb5009(board) || defaults != 1 || names[mapping.wan] != 1 {
		return AutoMapping{}, nil, false
	}
	physical := make(map[string]PhysicalPort, len(ports))
	mapping.physicalClaims = make(map[string]string)
	mapping.switchSlots = switchPhysicalSlots(ports, names)
	for _, port := range ports {
		physical[port.Name] = port
		if !port.IdentityAmbiguous && names[port.Name] == 1 &&
			(rb5009CopperPort(port.DefaultName) || port.DefaultName == "sfp-sfpplus1") {
			mapping.physicalClaims[port.Name] = port.Name
			if names[port.DefaultName] == 0 {
				mapping.physicalClaims[port.DefaultName] = port.Name
			}
		}
	}
	// The existing underlay resolver follows only VLAN/PPPoE edges. It
	// rejects cycles, ambiguous inventory, or unsupported interface types.
	wanPath, resolved := s.wanUnderlaysWithParents([]string{mapping.wan}, physical, names, s.discoveryParents)
	if !resolved {
		return AutoMapping{}, nil, false
	}
	for name := range wanPath {
		if port, ok := physical[name]; ok {
			if mapping.wanFactory != "" || port.IdentityAmbiguous ||
				(!rb5009CopperPort(port.DefaultName) && port.DefaultName != "sfp-sfpplus1") {
				return AutoMapping{}, nil, false
			}
			mapping.wanFactory = port.DefaultName

		}
	}
	if mapping.wanFactory == "" {
		return AutoMapping{}, nil, false
	}
	mapping.wanPath = wanPath
	mapping.bridgeOverride = override

	members, ok := s.discoveryMembership()
	if !ok {
		return AutoMapping{}, nil, false
	}
	// Do not infer Internet/LAN roles if the WAN underlay is bridged. Even
	// a contradictory disabled/invalid row is not proof of non-overlap.
	for name := range wanPath {
		if len(members[name]) != 0 {
			return AutoMapping{}, nil, false
		}
	}
	bridges := make(map[string]bool)
	copperMembers := make(map[string]bool)
	for name, rows := range members {
		port, ok := physical[name]
		if !ok {
			continue
		}
		if port.IdentityAmbiguous || names[name] != 1 || port.DefaultName == "" {
			return AutoMapping{}, nil, false
		}
		if !rb5009CopperPort(port.DefaultName) && port.DefaultName != "sfp-sfpplus1" {
			continue
		}
		// If a physical LAN port claims multiple memberships, discovery
		// cannot distinguish the intended LAN bridge.
		if len(rows) != 1 {
			return AutoMapping{}, nil, false
		}
		row := rows[0]
		if row.enabled {
			bridges[row.bridge] = true
			copperMembers[row.bridge] = copperMembers[row.bridge] || rb5009CopperPort(port.DefaultName)
		}
	}
	if override != "" {
		if !bridges[override] {
			return AutoMapping{}, nil, false
		}
		mapping.bridge = override
	} else {
		if len(bridges) != 1 {
			return AutoMapping{}, nil, false
		}
		for bridge := range bridges {
			mapping.bridge = bridge
		}
	}
	if _, physicalBridge := physical[mapping.bridge]; physicalBridge || !copperMembers[mapping.bridge] || names[mapping.bridge] != 1 || wanPath[mapping.bridge] || !s.confirmDiscoveryBridge(mapping.bridge) {
		return AutoMapping{}, nil, false
	}
	counts := make(map[string]int)
	for name, rows := range members {
		for _, row := range rows {
			if row.enabled && row.bridge == mapping.bridge {
				// A bonded or logical bridge member could account for the same
				// physical underlay as the WAN without an obvious name match.
				// This conservative auto profile requires direct physical LAN
				// membership; mixed bridge topologies use explicit mapping.
				if mapping.physicalClaims[name] != name {
					return AutoMapping{}, nil, false
				}
				counts[name]++
			} else {
				counts[name] += 2
			}
		}
	}
	return mapping, counts, true
}

type bridgeMembership struct {
	bridge  string
	enabled bool
}

func (s session) discoveryMembership() (map[string][]bridgeMembership, bool) {
	if writeSentence(s.conn, "/interface/bridge/port/print", "=.proplist=bridge,interface,disabled,invalid") != nil {
		return nil, false
	}
	members := make(map[string][]bridgeMembership)
	valid := true
	if err := s.readTelemetryRows(func(row map[string]string) {
		name, bridge := row["interface"], row["bridge"]
		if !validInterfaceName(name) || !validInterfaceName(bridge) {
			valid = false
			return
		}
		members[name] = append(members[name], bridgeMembership{bridge, flagUnset(row["disabled"]) && flagUnset(row["invalid"])})
	}, true); err != nil || !valid {
		return nil, false
	}
	return members, true
}

func (s session) confirmDiscoveryBridge(selected string) bool {
	if writeSentence(s.conn, "/interface/bridge/print", "=.proplist=name,disabled,invalid") != nil {
		return false
	}
	count, valid := 0, false
	if err := s.readTelemetryRows(func(row map[string]string) {
		if row["name"] == selected {
			count++
			valid = flagUnset(row["disabled"]) && flagUnset(row["invalid"])
		}
	}, true); err != nil {
		return false
	}
	return count == 1 && valid
}

// ValidateCompanion rejects unresolved, overlapping, or logical sources when
// using an auto-discovered gateway layout. Explicit gateway mapping retains
// its previous semantics. Current names precede absent-name factory aliases.
func (m AutoMapping) ValidateCompanion(ports []config.LANPort) error {
	claimed := make(map[string]bool)
	for _, port := range ports {
		physical := m.physicalClaims[port.CounterSource]
		if physical == "" || m.wanPath[physical] || claimed[physical] {
			return fmt.Errorf("companion.ports slot %d must select a unique physical LAN source outside the automatically detected WAN; configure explicit ports instead", port.Slot)
		}
		claimed[physical] = true
	}
	return nil
}

// Discovery excludes disabled, invalid, or contradictory logical parent rows.
// This explicit projection is only used in auto mode.
func (s session) discoveryParents() map[string]string {
	parents := make(map[string]string)
	for _, query := range []string{"/interface/vlan/print", "/interface/pppoe-client/print"} {
		if writeSentence(s.conn, query, "=.proplist=name,interface,disabled,invalid") != nil {
			return nil
		}
		valid := true
		if err := s.readTelemetryRows(func(row map[string]string) {
			name, parent := row["name"], row["interface"]
			if !validInterfaceName(name) || !validInterfaceName(parent) {
				valid = false
				return
			}
			if _, duplicate := parents[name]; duplicate || !flagUnset(row["disabled"]) || !flagUnset(row["invalid"]) {
				parent = ""
			}
			parents[name] = parent
		}, true); err != nil || !valid {
			return nil
		}
	}
	return parents
}
