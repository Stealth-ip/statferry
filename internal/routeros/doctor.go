package routeros

import (
	"context"
	"errors"
	"fmt"
	"slices"
	"time"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

// DoctorCheck contains only fixed labels or numeric counts. No device supplied
// strings, addresses, interface names, or authentication errors are exposed.
type DoctorCheck struct {
	Status  string
	Message string
}

func doctorResult(ok, required bool, pass, fail string) DoctorCheck {
	if ok {
		return DoctorCheck{"PASS", pass}
	}
	if required {
		return DoctorCheck{"FAIL", fail}
	}
	return DoctorCheck{"WARN", fail}
}

// Diagnose checks the actual read-only API-SSL transport and accounting
// sources in one bounded session. It never sends an inform or opens identity
// state, and never tries a write to infer account permissions.
func (c *Collector) Diagnose(parent context.Context, settings config.Config) []DoctorCheck {
	ctx, cancel := context.WithTimeout(parent, min(c.polling.Timeout, 10*time.Second))
	defer cancel()
	conn, stop, err := c.openConnection(ctx)
	if err != nil {
		if errors.Is(err, errLogin) {
			return []DoctorCheck{{"PASS", "RouterOS API-SSL certificate and hostname verified"}, {"FAIL", "RouterOS API login rejected or unavailable"}}
		}
		return []DoctorCheck{{"FAIL", "RouterOS API-SSL connection, TLS, or login could not be completed (check reachability, CA, credentials and timeout)"}}
	}
	defer stop()
	defer conn.conn.Close()
	s := conn.session
	checks := []DoctorCheck{
		{"PASS", "RouterOS API-SSL certificate and hostname verified"},
		{"PASS", "RouterOS API login accepted"},
	}
	add := func(ok, required bool, pass, fail string) {
		checks = append(checks, doctorResult(ok, required, pass, fail))
	}
	available := func() bool { return !conn.failed && ctx.Err() == nil }
	resources, board, resourceErr := s.readResources(true, true)
	add(resourceErr == nil && resources != nil, false, "System resource read returned CPU, memory and uptime", "System resource readings unavailable or incomplete")
	if !available() {
		return append(checks, DoctorCheck{"FAIL", "RouterOS session ended before required interface reads"})
	}
	interfaces, names, err := s.readInterfaces(true)
	add(err == nil && len(interfaces) > 0, true,
		fmt.Sprintf("Interface accounting read returned %d unique counter sources", len(interfaces)),
		"Required interface accounting read rejected, empty or malformed")
	if err != nil || len(interfaces) == 0 {
		return checks
	}
	if !available() {
		return append(checks, DoctorCheck{"FAIL", "RouterOS session ended before required mapping validation"})
	}
	inventory, err := s.discoveryEthernetInventory(ethernetInventoryProjection)
	physicalCount, upCount := 0, 0
	if err == nil {
		for _, port := range inventory {
			if !port.IdentityAmbiguous && names[port.Name] == 1 && port.DefaultName != "" {
				physicalCount++
				if port.LinkState == "up" {
					upCount++
				}
			}
		}
	}
	add(err == nil && physicalCount > 0, len(settings.Ports) == 0,
		fmt.Sprintf("Ethernet inventory: %d unambiguous ports, %d link up", physicalCount, upCount),
		"Ethernet inventory unavailable or no unambiguous physical ports")
	if !available() && len(settings.Ports) == 0 {
		return append(checks, DoctorCheck{"FAIL", "RouterOS session ended before required automatic mapping validation"})
	}

	uplink := ""
	if settings.Mode == config.ModeSwitchOnly && settings.Switch != nil {
		uplink = settings.Switch.Uplink
	}
	var routes []activeRoute
	if uplink == "" {
		if available() {
			routes = s.discoveryRoutes()
		}
		add(routes != nil, len(settings.Ports) == 0, "Active IPv4 main route table read accepted", "Active IPv4 main routes unavailable or malformed")
	}

	gateway := settings.Ports
	companionSlots := [8]string{}
	var switchSlots []config.LANPort
	var switchSFP string
	var wiredDoctor *config.WiredClients
	var wiredPorts map[string]bool
	if len(gateway) == 0 {
		bridge := ""
		if settings.Companion != nil && settings.Companion.WiredClients != nil {
			bridge = settings.Companion.WiredClients.Bridge
		} else if settings.Mode == config.ModeSwitchOnly && settings.Switch != nil && settings.Switch.WiredClients != nil {
			bridge = settings.Switch.WiredClients.Bridge
		}
		mapping, members, ok := s.resolveMapping(board, names, inventory, routes, bridge, uplink)
		if ok && settings.Companion != nil {
			ok = mapping.ValidateCompanion(settings.Companion.Ports) == nil
		}
		ok = ok && available()
		if uplink != "" {
			add(ok, true, "Explicit RB5009 switch uplink and LAN bridge resolved (no route discovery)", errExplicitSwitchMapping.Error())
		} else {
			add(ok, true, "Automatic RB5009 WAN and LAN bridge mapping resolved", "Automatic mapping unresolved: verify a single supported WAN path and LAN bridge, or use explicit ports")
		}
		if !ok {
			return checks
		}
		if settings.Mode == config.ModeSwitchOnly {
			var layoutErr error
			switchSlots, _, layoutErr = mapping.SwitchLayout()
			add(layoutErr == nil, true, "Standalone Flex physical layout resolved (8 copper, 1 SFP)", "Standalone Flex physical inventory incomplete or ambiguous")
			if layoutErr != nil {
				return checks
			}
			for _, port := range switchSlots {
				if port.Slot == 10 {
					switchSFP = port.CounterSource
				}
			}
			if c.bridgeClientEvidenceOnly && settings.Switch != nil && settings.Switch.WiredClients != nil {
				copy := *settings.Switch.WiredClients
				copy.Bridge = mapping.Bridge()
				wiredDoctor = &copy
				wiredPorts = map[string]bool{}
				for _, port := range switchSlots {
					if mapping.SwitchLANPort(port.Slot) && members[port.CounterSource] == 1 {
						wiredPorts[port.CounterSource] = true
					}
				}
			}
		} else {
			gateway = mapping.Ports(settings.Companion != nil)
		}
		if settings.Companion != nil {
			mapper := companionLAN{ports: settings.Companion.Ports, gateway: gateway}
			companionSlots = mapper.resolveWithMembers(s, inventory, names, routes, mapping.bridge, members, mapping.wanPath).slots
			if c.bridgeClientEvidenceOnly && settings.Companion.WiredClients != nil {
				copy := *settings.Companion.WiredClients
				copy.Bridge = mapping.Bridge()
				wiredDoctor = &copy
				wiredPorts = map[string]bool{}
				for _, name := range companionSlots {
					if name != "" && members[name] == 1 {
						wiredPorts[name] = true
					}
				}
			}
		}
	} else {
		checks = append(checks, DoctorCheck{"PASS", "Explicit gateway port mapping selected"})
		if settings.Companion != nil {
			if rb5009(board) && len(inventory) > 0 && available() {
				bridge := ""
				if settings.Companion.WiredClients != nil {
					bridge = settings.Companion.WiredClients.Bridge
				}
				mapper := companionLAN{ports: settings.Companion.Ports, gateway: gateway}
				companionSlots = mapper.resolve(s, inventory, names, routes, bridge).slots
			} else {
				for _, port := range settings.Companion.Ports {
					companionSlots[port.Slot-1] = port.CounterSource
				}
				checks = append(checks, DoctorCheck{"WARN", "Automatic Flex physical mapping not established; checking configured counter sources only"})
			}
		}
	}

	// Report the same exact source availability the gateway and Flex payloads
	// rely on. Unknown or duplicate sources are not counted as mapped.
	byName := make(map[string]telemetry.Interface, len(interfaces))
	for _, iface := range interfaces {
		byName[iface.Name] = iface
	}
	claims := make(map[string]int)
	for _, port := range switchSlots {
		claims[port.CounterSource]++
	}
	for _, port := range gateway {
		claims[port.CounterSource]++
	}
	for _, source := range companionSlots {
		if source != "" {
			claims[source]++
		}
	}
	hasCounter := func(source string) bool {
		_, ok := byName[source]
		return ok && names[source] == 1 && claims[source] == 1
	}
	counts := map[string]int{}
	expected := map[string]int{}
	var mappedSources []string
	if len(switchSlots) > 0 {
		for _, port := range switchSlots {
			if hasCounter(port.CounterSource) {
				mappedSources = append(mappedSources, port.CounterSource)
			} else {
				checks = append(checks, DoctorCheck{"FAIL", fmt.Sprintf("Standalone Flex slot %d counter source unavailable or ambiguous", port.Slot)})
			}
		}
		msg := fmt.Sprintf("Standalone Flex counters: %d/%d mapped sources available", len(mappedSources), len(switchSlots))
		add(len(mappedSources) == len(switchSlots), true, msg, msg+" (missing or ambiguous source)")
	}

	for _, port := range gateway {
		expected[port.Role]++
		if hasCounter(port.CounterSource) {
			counts[port.Role]++
			mappedSources = append(mappedSources, port.CounterSource)
		} else {
			checks = append(checks, DoctorCheck{"FAIL", fmt.Sprintf("Gateway virtual slot %d counter source unavailable or ambiguous", port.Slot)})
		}
	}
	for _, role := range []string{"wan", "lan"} {
		if expected[role] != 0 {
			msg := fmt.Sprintf("Gateway %s counters: %d/%d mapped sources available", role, counts[role], expected[role])
			add(counts[role] == expected[role], true, msg, msg+" (missing or ambiguous source)")
		}
	}
	if settings.Companion != nil {
		mapped, usable := 0, 0
		var usableSlots []int
		for i, source := range companionSlots {
			if source != "" {
				mapped++
				if hasCounter(source) {
					usable++
					usableSlots = append(usableSlots, i+1)
					mappedSources = append(mappedSources, source)
				}
			}
		}
		overridesOK := true
		for _, port := range settings.Companion.Ports {
			overridesOK = overridesOK && hasCounter(companionSlots[port.Slot-1])
		}
		msg := fmt.Sprintf("Flex LAN counters: %d/%d resolved slots available (slots %v)", usable, mapped, usableSlots)
		add(mapped > 0 && usable == mapped && overridesOK, true, msg, msg+" (no usable map or missing configured source)")
	}
	if !available() {
		return append(checks, DoctorCheck{"WARN", "Optional sensor diagnostics interrupted by RouterOS timeout or transport loss"})
	}

	if wiredDoctor != nil && available() {
		rows := s.wiredClients(*wiredDoctor, inventory, map[string]bool{}, map[string]bool{})
		count := 0
		for _, row := range rows {
			if wiredPorts[row.Interface] {
				count++
			}
		}
		add(rows != nil && available(), false, fmt.Sprintf("Wired client forwarding read: %d eligible downstream candidates", count), "Optional wired client forwarding evidence unavailable")
	}
	// Current sensor readings are diagnostic evidence only. Probe configured
	// or resolved sources without enabling any feature or changing settings.
	if len(inventory) != 0 {
		source := directWANSource(routes)
		if !slices.ContainsFunc(gateway, func(port config.Port) bool { return port.Role == "wan" && port.CounterSource == source }) {
			source = ""
		}
		if switchSFP != "" {
			source = switchSFP
		}
		s.observePhysicalLinks(interfaces, mappedSources, source, settings.ReportWANMedia, inventory)
		speeds, optics := 0, 0
		if available() {
			for _, iface := range interfaces {
				if iface.LinkSpeedMbps != 0 {
					speeds++
				}
				if sfp := iface.SFP; sfp != nil && (sfp.RXPowerDBm != nil || sfp.TXPowerDBm != nil || sfp.TemperatureC != nil) {
					optics++
				}
			}
		}
		add(speeds > 0, false, fmt.Sprintf("Negotiated link speed observed on %d mapped ports", speeds), "No negotiated link speeds observed (unsupported, unavailable, or links down)")
		add(optics > 0, false, fmt.Sprintf("SFP optical or module-temperature reading observed on %d mapped sources", optics), "No SFP optical or module-temperature reading observed")
		if available() {
			s.observePoE(inventory)
			poePorts, power := 0, 0
			for _, port := range inventory {
				if port.PoE != nil {
					poePorts++
					if port.PoE.Watts != nil {
						power++
					}
				}
			}
			add(poePorts > 0 && available(), false, fmt.Sprintf("PoE inventory observed on %d ports; power reading on %d", poePorts, power), "PoE inventory unavailable or no supported PoE ports reported")
		}
	}
	if available() {
		health := s.systemHealth()
		add(health.temperatureC != nil && available(), false, "Device board/CPU temperature sensor returned a valid value", "Device board/CPU temperature reading unavailable")
		if settings.RouterOS.PoECapabilityProfile == config.PoEProfileRB5009UPr48V {
			var budget *uint32
			if board == "RB5009UPr+S+" || board == "RB5009UPr+S+IN" {
				budget = s.poeBudgetWatts(health.voltages)
			}
			add(budget != nil && available(), false, "Active-input PoE budget reading observed", "Active-input PoE budget unavailable or ambiguous")
		}
	}
	if !available() {
		checks = append(checks, DoctorCheck{"WARN", "Optional sensor diagnostics interrupted by RouterOS timeout or transport loss"})
	}
	return checks
}
