package routeros

import (
	"math"
	"regexp"
	"strconv"
)

type systemHealthObservation struct {
	temperatureC *float64
	voltages     map[string]float64
}

var (
	boardTemperatureName = regexp.MustCompile(`^board-temperature([1-9][0-9]{0,2})?$`)
	healthDecimal        = regexp.MustCompile(`^[+-]?[0-9]+(\.[0-9]+)?$`)
)

// systemHealth reads the fixed projection shared by device temperature and the
// indoor RB5009 PoE budget. A rejected/malformed response is not a reading.
func (s session) systemHealth() systemHealthObservation {
	if err := writeSentence(s.conn, "/system/health/print", "=.proplist=name,value,type"); err != nil {
		return systemHealthObservation{}
	}
	voltages := make(map[string]float64, 3)
	var board, cpu temperatureSensor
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
		case "cpu-temperature":
			cpu.observe(row["value"], row["type"])
		default:
			if boardTemperatureName.MatchString(name) {
				board.observe(row["value"], row["type"])
			}
		}
	}, true)
	if err != nil {
		return systemHealthObservation{}
	}
	// Prefer a single explicit board sensor. An invalid or ambiguous board
	// reading must not be mistaken for a board without such a sensor.
	if board.present {
		return systemHealthObservation{temperatureC: board.celsius, voltages: voltages}
	}
	return systemHealthObservation{temperatureC: cpu.celsius, voltages: voltages}
}

type temperatureSensor struct {
	celsius *float64
	present bool
}

func (s *temperatureSensor) observe(value, unit string) {
	duplicate := s.present
	s.present, s.celsius = true, nil
	if duplicate || unit != "C" || !healthDecimal.MatchString(value) {
		return
	}
	reading, err := strconv.ParseFloat(value, 64)
	// This is a numeric sanity bound, not an operating or alarm threshold.
	if err == nil && reading >= -100 && reading <= 200 {
		s.celsius = &reading
	}
}
