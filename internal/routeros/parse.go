package routeros

import (
	"math"
	"regexp"
	"strconv"
	"strings"
	"time"
	"unicode"

	"statferry/internal/telemetry"
)

var (
	uptimeUnits = regexp.MustCompile(`^(?:([0-9]+)w)?(?:([0-9]+)d)?(?:([0-9]+)h)?(?:([0-9]+)m)?(?:([0-9]+)s)?$`)
	uptimeClock = regexp.MustCompile(`^(?:([0-9]+)w)?(?:([0-9]+)d)?([0-9]+):([0-5][0-9]):([0-5][0-9])$`)
)

func parseResources(fields map[string]string) *telemetry.Resources {
	cpu, cpuErr := strconv.ParseUint(fields["cpu-load"], 10, 8)
	total, totalErr := strconv.ParseUint(fields["total-memory"], 10, 64)
	free, freeErr := strconv.ParseUint(fields["free-memory"], 10, 64)
	uptime, ok := parseRouterDuration(fields["uptime"])
	if cpuErr != nil || cpu > 100 || totalErr != nil || freeErr != nil || free > total || !ok {
		return nil
	}
	return &telemetry.Resources{
		CPUPercent: float64(cpu), MemoryTotalBytes: total, MemoryFreeBytes: free, Uptime: uptime,
	}
}

func parseInterface(fields map[string]string) (telemetry.Interface, bool) {
	name := fields["name"]
	rx, rxErr := strconv.ParseUint(fields["rx-byte"], 10, 64)
	tx, txErr := strconv.ParseUint(fields["tx-byte"], 10, 64)
	if !validInterfaceName(name) || rxErr != nil || txErr != nil {
		return telemetry.Interface{}, false
	}
	return telemetry.Interface{
		Name: name, RXBytes: rx, TXBytes: tx, LinkState: parseLinkState(fields),
		RXPackets: parseOptionalCounter(fields["rx-packet"]),
		TXPackets: parseOptionalCounter(fields["tx-packet"]),
		RXErrors:  parseOptionalCounter(fields["rx-error"]),
		TXErrors:  parseOptionalCounter(fields["tx-error"]),
		RXDropped: parseOptionalCounter(fields["rx-drop"]),
		TXDropped: parseOptionalCounter(fields["tx-drop"]),
	}, true
}

func parseOptionalCounter(value string) *uint64 {
	n, err := strconv.ParseUint(value, 10, 64)
	if err != nil {
		return nil
	}
	return &n
}

func validInterfaceName(name string) bool {
	return name != "" && strings.TrimSpace(name) == name && !strings.ContainsFunc(name, unicode.IsControl)
}

func parseLinkState(fields map[string]string) telemetry.LinkState {
	switch {
	case flagSet(fields["disabled"]):
		return telemetry.LinkDisabled
	case flagSet(fields["running"]):
		return telemetry.LinkUp
	case fields["running"] == "false" || fields["running"] == "no":
		return telemetry.LinkDown
	default:
		return telemetry.LinkUnknown
	}
}

func parseRouterDuration(value string) (time.Duration, bool) {
	if value == "" {
		return 0, false
	}
	groups := uptimeUnits.FindStringSubmatch(value)
	if groups == nil {
		groups = uptimeClock.FindStringSubmatch(value)
	}
	if groups == nil {
		return 0, false
	}
	var uptime time.Duration
	factors := [...]time.Duration{7 * 24 * time.Hour, 24 * time.Hour, time.Hour, time.Minute, time.Second}
	for i, number := range groups[1:] {
		if number == "" {
			continue
		}
		value, err := strconv.ParseInt(number, 10, 64)
		if err != nil || value < 0 || value > int64((math.MaxInt64-uptime)/factors[i]) {
			return 0, false
		}
		uptime += time.Duration(value) * factors[i]
	}
	return uptime, true
}
