package config

import (
	"errors"
	"net/netip"
	"strings"
	"unicode"
)

// WANMonitor accepts legacy YAML fields. Discovery uses the mapped WAN.
type WANMonitor struct {
	Comment string     `yaml:"comment"`
	Target  netip.Addr `yaml:"target"` // Legacy field accepted for existing profiles.
}

func (m WANMonitor) validate() error {
	if m.Comment == "" || len(m.Comment) > 128 || strings.TrimSpace(m.Comment) != m.Comment || strings.ContainsFunc(m.Comment, unicode.IsControl) {
		return errors.New("wan_monitor.comment must be a nonempty Netwatch comment up to 128 bytes")
	}
	if m.Target.IsValid() && (!m.Target.Is4() || m.Target.IsUnspecified() || m.Target.IsMulticast() || m.Target.IsLoopback() || m.Target == netip.AddrFrom4([4]byte{255, 255, 255, 255})) {
		return errors.New("wan_monitor.target must be a unicast IPv4 address")
	}
	return nil
}

// UsableWANMonitorTarget accepts IPv4 hosts eligible for WAN route validation.
func UsableWANMonitorTarget(addr netip.Addr) bool {
	return addr.IsGlobalUnicast() && addr.Is4()
}
