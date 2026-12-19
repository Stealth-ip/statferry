package routeros

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"unicode"

	"statferry/internal/telemetry"
)

var sfpDecimal = regexp.MustCompile(`^[+-]?[0-9]+(\.[0-9]+)?$`)

func sfpObservation(fields map[string]string) *telemetry.SFPObservation {
	switch strings.ToLower(strings.TrimSpace(fields["sfp-module-present"])) {
	case "", "yes", "true":
	default:
		return nil
	}
	vendor := strings.TrimSpace(fields["sfp-vendor-name"])
	if len(vendor) > 64 || strings.IndexFunc(vendor, func(r rune) bool { return !unicode.IsPrint(r) }) >= 0 {
		vendor = ""
	}
	result := telemetry.SFPObservation{
		RXPowerDBm:   sfpNumber(fields["sfp-rx-power"], "dBm"),
		TXPowerDBm:   sfpNumber(fields["sfp-tx-power"], "dBm"),
		TemperatureC: sfpNumber(fields["sfp-temperature"], "C"),
		Vendor:       vendor,
	}
	if result == (telemetry.SFPObservation{}) {
		return nil
	}
	return &result
}

func sfpNumber(raw, unit string) *float64 {
	value, hasUnit := strings.CutSuffix(strings.TrimSpace(raw), unit)
	if hasUnit && unit == "C" {
		value = strings.TrimSuffix(value, "°")
	}
	value = strings.TrimSpace(value)
	if !sfpDecimal.MatchString(value) {
		return nil
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || math.IsNaN(n) || math.IsInf(n, 0) {
		return nil
	}
	return &n
}
