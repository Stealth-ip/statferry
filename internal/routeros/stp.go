package routeros

import (
	"slices"
	"strings"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

const (
	stpPortsProjection   = "=.proplist=.id,bridge,interface,disabled,invalid"
	stpBridgesProjection = "=.proplist=name,protocol-mode,disabled,invalid"
	stpMonitorProjection = "=.proplist=interface,status,role,learning,forwarding"
)

// ObserveSTPOn selects the same LAN sources as the configured gateway and
// companion. It only reads bridge state and never advertises STP control.
func (c *Collector) ObserveSTPOn(gateway []config.Port) {
	c.stpGateway = slices.Clone(gateway)
}

func (c *Collector) observeSTP(s session, sample *telemetry.Sample, names map[string]int, inventory []PhysicalPort, wan string) {
	lan, mappings := make(map[string]bool), make(map[string]int)
	for _, port := range c.stpGateway {
		mappings[port.CounterSource]++
		if port.Role == "lan" {
			lan[port.CounterSource] = true
		}
	}
	var flex [8]string
	if sample.CompanionLAN != nil {
		flex = *sample.CompanionLAN
	} else if c.companion != nil {
		for _, port := range c.companion.ports {
			flex[port.Slot-1] = port.CounterSource
		}
	}
	for _, name := range flex {
		if name != "" {
			mappings[name]++
			lan[name] = true
		}
	}
	candidates := make(map[string]bool, len(lan))
	for _, iface := range sample.Interfaces {
		if iface.Name != wan && lan[iface.Name] && names[iface.Name] == 1 &&
			mappings[iface.Name] == 1 && iface.LinkState == telemetry.LinkUp {
			candidates[iface.Name] = true
		}
	}
	if len(candidates) == 0 {
		return
	}
	members := s.stpMembers(candidates)
	if len(members) == 0 {
		return
	}
	bridges := s.stpBridges()
	if len(bridges) == 0 {
		return
	}
	if inventory == nil {
		var err error
		inventory, err = s.ethernetInventory("=.proplist=.id,name,default-name,running,disabled")
		if err != nil {
			return
		}
	}
	// Existing mappings may claim a renamed port by its factory alias. Do
	// not publish telemetry where an alias and a current name conflict.
	physical := make(map[string]bool)
	for _, port := range inventory {
		if !port.IdentityAmbiguous && port.LinkState == "up" && candidates[port.Name] &&
			(port.DefaultName == port.Name || names[port.DefaultName] != 0 || mappings[port.DefaultName] == 0) {
			physical[port.Name] = true
		}
	}
	var ids []string
	selected := make(map[string]bool)
	for _, iface := range sample.Interfaces {
		member := members[iface.Name]
		if physical[iface.Name] && bridges[member.bridge] {
			selected[iface.Name] = true
			ids = append(ids, member.id)
		}
	}
	if len(ids) == 0 {
		return
	}
	states := s.stpMonitor(ids, selected)
	for i := range sample.Interfaces {
		iface := &sample.Interfaces[i]
		iface.STP = states[iface.Name]
	}
}

type stpMember struct{ id, bridge string }

func (s session) stpMembers(candidates map[string]bool) map[string]stpMember {
	if writeSentence(s.conn, "/interface/bridge/port/print", stpPortsProjection) != nil {
		return nil
	}
	members := make(map[string]stpMember)
	counts, idCounts := make(map[string]int), make(map[string]int)
	if err := s.readTelemetryRows(func(row map[string]string) {
		id := row[".id"]
		idCounts[strings.ToUpper(id)]++
		name := row["interface"]
		if !candidates[name] {
			return
		}
		counts[name]++
		if len(id) <= 32 && ethernetItemID.MatchString(id) && validInterfaceName(row["bridge"]) &&
			flagUnset(row["disabled"]) && flagUnset(row["invalid"]) {
			members[name] = stpMember{id, row["bridge"]}
		}
	}, true); err != nil {
		return nil
	}
	for name, member := range members {
		if counts[name] != 1 || idCounts[strings.ToUpper(member.id)] != 1 {
			delete(members, name)
		}
	}
	return members
}

func (s session) stpBridges() map[string]bool {
	if writeSentence(s.conn, "/interface/bridge/print", stpBridgesProjection) != nil {
		return nil
	}
	bridges := make(map[string]bool)
	if err := s.readTelemetryRows(func(row map[string]string) {
		name := row["name"]
		if !validInterfaceName(name) {
			return
		}
		_, duplicate := bridges[name]
		mode := row["protocol-mode"]
		bridges[name] = !duplicate && flagUnset(row["disabled"]) && flagUnset(row["invalid"]) &&
			(mode == "stp" || mode == "rstp" || mode == "mstp")
	}, true); err != nil {
		return nil
	}
	return bridges
}

func (s session) stpMonitor(ids []string, selected map[string]bool) map[string]telemetry.STPState {
	if writeSentence(s.conn, "/interface/bridge/port/monitor", "=numbers="+strings.Join(ids, ","), "=once=", stpMonitorProjection) != nil {
		return nil
	}
	states := make(map[string]telemetry.STPState)
	if err := s.readTelemetryRows(func(row map[string]string) {
		name := row["interface"]
		if !selected[name] {
			return
		}
		if _, duplicate := states[name]; duplicate {
			states[name] = telemetry.STPUnknown
			return
		}
		states[name] = parseSTPState(row)
	}, true); err != nil {
		return nil
	}
	return states
}

func parseSTPState(row map[string]string) telemetry.STPState {
	if row["status"] != "in-bridge" {
		return telemetry.STPUnknown
	}
	fwd, learn := row["forwarding"], row["learning"]
	forwarding, learning := flagSet(fwd), flagSet(learn)
	// Require both fields: a missing value is not evidence of false.
	noForwarding, noLearning := fwd == "false" || fwd == "no", learn == "false" || learn == "no"
	if (!forwarding && !noForwarding) || (!learning && !noLearning) {
		return telemetry.STPUnknown
	}
	switch row["role"] {
	case "root-port", "designated-port":
		if forwarding {
			return telemetry.STPForwarding
		}
		if learning {
			return telemetry.STPLearning
		}
	case "alternate-port", "backup-port":
		if noForwarding && noLearning {
			return telemetry.STPDiscarding
		}
	}
	return telemetry.STPUnknown
}
