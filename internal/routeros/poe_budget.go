package routeros

import (
	"math"
	"strconv"
	"strings"
)

// poeBudgetWatts is scoped to the indoor RB5009 PoE board. Its legacy
// settings call the DC jack PSU1 and the 2-pin terminal PSU2.
func (s session) poeBudgetWatts() *uint32 {
	if err := writeSentence(s.conn, "/system/health/print", "=.proplist=name,value,type"); err != nil {
		return nil
	}
	voltages := make(map[string]float64, 3)
	err := s.readTelemetryRows(func(row map[string]string) {
		name := row["name"]
		switch name {
		case "jack-voltage", "2pin-voltage", "poe-in-voltage":
			value, parseErr := strconv.ParseFloat(row["value"], 64)
			if _, duplicate := voltages[name]; duplicate || row["type"] != "V" ||
				parseErr != nil || math.IsNaN(value) || math.IsInf(value, 0) || value < 0 {
				value = math.NaN()
			}
			voltages[name] = value
		}
	}, true)
	if err != nil || len(voltages) != 3 {
		return nil
	}
	var active string
	for name, voltage := range voltages {
		if math.IsNaN(voltage) {
			return nil
		}
		if voltage > 0 {
			if active != "" {
				return nil
			}
			active = name
		}
	}
	if active == "" {
		return nil
	}

	field := strings.TrimSuffix(active, "-voltage") + "-poe-out-max-power"
	var legacy string
	switch active {
	case "jack-voltage":
		legacy = "psu1-poe-out-max-power"
	case "2pin-voltage":
		legacy = "psu2-poe-out-max-power"
	}
	projection := "=.proplist=" + field
	if legacy != "" {
		projection += "," + legacy
	}
	if err := writeSentence(s.conn, "/interface/ethernet/poe/settings/print", projection); err != nil {
		return nil
	}
	var settings map[string]string
	var rows int
	err = s.readTelemetryRows(func(row map[string]string) {
		rows++
		settings = row
	}, true)
	if err != nil || rows != 1 {
		return nil
	}

	value, present := settings[field]
	if old, ok := settings[legacy]; ok && legacy != "" {
		if present && strings.TrimSuffix(value, "W") != strings.TrimSuffix(old, "W") {
			return nil
		}
		value = old
	}
	watts, err := strconv.ParseUint(strings.TrimSuffix(value, "W"), 10, 32)
	if err != nil {
		return nil
	}
	result := uint32(watts)
	return &result
}
