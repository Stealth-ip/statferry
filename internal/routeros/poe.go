package routeros

import (
	"math"
	"slices"
	"strconv"
	"strings"

	"statferry/internal/telemetry"
)

// PoEObservation is present when RouterOS identifies a port in its PoE-Out
// inventory. Missing live measurements remain unknown.
type PoEObservation = telemetry.PoEObservation

func (s session) observeMappedPoE(interfaces []telemetry.Interface, sources []string, standardPoE bool, ports []PhysicalPort) {
	if ports == nil {
		var err error
		ports, err = s.ethernetPorts()
		if err != nil {
			return
		}
	}
	ports = slices.DeleteFunc(slices.Clone(ports), func(port PhysicalPort) bool {
		return port.DefaultName == "" || !slices.Contains(sources, port.Name)
	})
	s.observePoE(ports)
	for _, port := range ports {
		if port.PoE == nil {
			continue
		}
		port.PoE.StandardPoE = standardPoE
		for i := range interfaces {
			if interfaces[i].Name == port.Name {
				interfaces[i].PoE = port.PoE
			}
		}
	}
}

func (s session) observePoE(ports []PhysicalPort) {
	if err := writeSentence(s.conn, "/interface/ethernet/poe/print", "=.proplist=.id,name,poe-out"); err != nil {
		return
	}
	type inventoryRow struct {
		id             string
		configuredMode string
	}
	inventory := make(map[string]inventoryRow)
	itemCounts := make(map[string]int)
	if err := s.readRows(func(row map[string]string) {
		name := row["name"]
		id := row[".id"]
		validID := ethernetItemID.MatchString(id)
		if validID {
			itemCounts[strings.ToUpper(id)]++
		}
		if _, duplicate := inventory[name]; duplicate || !validID {
			id = ""
		}
		inventory[name] = inventoryRow{id: id, configuredMode: row["poe-out"]}
	}); err != nil {
		return
	}
	var ids []string
	selected := make(map[string]*PoEObservation)
	for i := range ports {
		port := &ports[i]
		entry := inventory[port.Name]
		if entry.id != "" && itemCounts[strings.ToUpper(entry.id)] == 1 && !port.IdentityAmbiguous {
			port.PoE = &PoEObservation{ConfiguredMode: entry.configuredMode}
			selected[port.Name] = port.PoE
			ids = append(ids, entry.id)
		}
	}
	if len(ids) == 0 {
		return
	}
	if err := writeSentence(s.conn, "/interface/ethernet/poe/monitor", "=numbers="+strings.Join(ids, ","), "=once=", "=.proplist=name,poe-out-status,poe-out-power"); err != nil {
		return
	}
	readings := make(map[string]PoEObservation)
	if err := s.readRows(func(row map[string]string) {
		name := row["name"]
		if selected[name] == nil {
			return
		}
		if _, duplicate := readings[name]; duplicate {
			readings[name] = PoEObservation{}
			return
		}
		readings[name] = normalizePoE(row["poe-out-status"], row["poe-out-power"])
	}); err != nil {
		return
	}
	for name, observation := range readings {
		selected[name].Delivering = observation.Delivering
		selected[name].Watts = observation.Watts
	}
}

func normalizePoE(status, power string) PoEObservation {
	var observation PoEObservation
	switch status {
	case "powered-on":
		delivering := true
		observation.Delivering = &delivering
	case "off", "waiting-for-load", "short-circuit", "overload":
		delivering := false
		observation.Delivering = &delivering
	}
	// The API can return bare watts; RouterOS also displays them with a W suffix.
	watts, err := strconv.ParseFloat(strings.TrimSuffix(power, "W"), 64)
	if err == nil && watts >= 0 && !math.IsInf(watts, 0) {
		observation.Watts = &watts
	}
	return observation
}
