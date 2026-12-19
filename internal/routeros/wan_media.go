package routeros

import (
	"net/netip"
	"regexp"
	"strings"

	"statferry/internal/telemetry"
)

var (
	copperPortName = regexp.MustCompile(`^ether[1-9][0-9]*$`)
	sfpPortName    = regexp.MustCompile(`^sfp(-sfpplus)?[1-9][0-9]*$`)
)

// ObserveWANLinkOn registers an existing WAN counter mapping for automatic SFP
// observation. reportMedia preserves opt-in copper and unresolved reporting.
func (c *Collector) ObserveWANLinkOn(source string, reportMedia bool) {
	c.wanSources = append(c.wanSources, source)
	c.reportWANMedia = reportMedia
}

func directWANSource(routes []activeRoute) string {
	var source string
	var foundDefault bool
	for _, route := range routes {
		if route.prefix.Bits() != 0 {
			continue
		}
		if foundDefault {
			return ""
		}
		foundDefault = true
		hop, iface, found := strings.Cut(route.immediateGateway, "%")
		addr, err := netip.ParseAddr(hop)
		if found && err == nil && addr.Is4() && validInterfaceName(iface) && !strings.ContainsAny(iface, ",%") {
			source = iface
		}
	}
	return source
}

func (p PhysicalPort) wanMedia() telemetry.PortMedia {
	switch {
	case sfpPortName.MatchString(p.DefaultName):
		return telemetry.PortMediaSFPPlus
	case copperPortName.MatchString(p.DefaultName):
		return telemetry.PortMediaEthernet
	default:
		return telemetry.PortMediaUnknown
	}
}
