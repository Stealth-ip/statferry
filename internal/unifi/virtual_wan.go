package unifi

import (
	"encoding/json"
	"strings"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

// Network 11 places WAN remapping in the gateway's usg_caps mask.
const wanReassignmentCapability = 1 << 21

// The Gateway Fiber presents its dedicated SFP WAN as eth6.
const gatewaySFPWANSlot = 7

// ConfigureVirtualWAN prepares the eligible layout for a measured gateway.
// The inform exchange decides whether its current WAN observation can offer
// reassignment. Call before Run.
func (c *Client) ConfigureVirtualWAN(reserveUplink bool) {
	if c.snapshot == nil || c.state.Current().Model != identity.Model {
		return
	}
	c.reserveUplink = reserveUplink
	var wan config.Port
	var hasLAN bool
	for _, port := range c.ports {
		if port.Role == "wan" {
			if wan.Slot != 0 {
				return
			}
			wan = port
		} else {
			hasLAN = true
		}
	}
	storedSlot := c.state.Current().Session.VirtualWANSlot
	if !c.validVirtualWANSlot(wan.Slot) || storedSlot != 0 && !c.validVirtualWANSlot(storedSlot) {
		return
	}
	c.virtualWANPort = wan
	if !hasLAN {
		// A gateway with a companion needs an idle Ethernet LAN row for
		// Network's Internet Settings form.
		for slot := 1; ; slot++ {
			if slot != wan.Slot && slot != storedSlot {
				c.virtualWANLAN = config.Port{Slot: slot, Role: "lan"}
				break
			}
		}
	}
}

func (c *Client) canReassignWAN(record identity.Record, measured telemetry.Snapshot) bool {
	if c.virtualWANPort.Slot == 0 || !record.Session.Adopted || record.Session.Mode != identity.GCM ||
		measured.Freshness != telemetry.Fresh || !c.validVirtualWANSlot(gatewaySFPWANSlot) {
		return false
	}
	wan, ok := measured.Interface(c.virtualWANPort.CounterSource)
	return ok && wan.WANMedia == telemetry.PortMediaSFPPlus && wan.LinkState == telemetry.LinkUp
}

func (c *Client) virtualWANLayout(slot int) []config.Port {
	ports := make([]config.Port, 0, len(c.ports)+1)
	for _, port := range c.ports {
		if port.Role == "wan" {
			port.Slot = slot
		}
		ports = append(ports, port)
	}
	if c.virtualWANLAN.Slot != 0 {
		ports = append(ports, c.virtualWANLAN)
	}
	return ports
}

func (c *Client) validVirtualWANSlot(slot int) bool {
	if slot < 1 || slot > 7 || slot == c.virtualWANLAN.Slot || c.reserveUplink && slot == gatewayUplinkSlot {
		return false
	}
	for _, port := range c.ports {
		if port.Slot == slot && port.Role != "wan" {
			return false
		}
	}
	return true
}

// parseVirtualWAN reads only the primary physical Ethernet assignment in the
// captured Network 11 UDAPI configuration. All remaining settings are ignored.
func parseVirtualWAN(raw string) (int, bool) {
	var cfg struct {
		UDAPI struct {
			Interfaces []struct {
				Identification struct {
					ID   string `json:"id"`
					Type string `json:"type"`
				} `json:"identification"`
				Status struct {
					Comment string `json:"comment"`
					Enabled bool   `json:"enabled"`
				} `json:"status"`
			} `json:"interfaces"`
		} `json:"udapi"`
	}
	if err := json.Unmarshal([]byte(raw), &cfg); err != nil {
		return 0, false
	}
	var slot int
	seen := make(map[string]bool)
	for _, iface := range cfg.UDAPI.Interfaces {
		id := iface.Identification.ID
		if id == "" || seen[id] {
			return 0, false
		}
		seen[id] = true
		role := strings.ToUpper(iface.Status.Comment)
		if role != "WAN" {
			if iface.Status.Enabled && strings.HasPrefix(role, "WAN") {
				return 0, false
			}
			continue
		}
		if slot != 0 || !iface.Status.Enabled || iface.Identification.Type != "ethernet" ||
			len(id) != 4 || !strings.HasPrefix(id, "eth") || id[3] < '0' || id[3] > '6' {
			return 0, false
		}
		slot = int(id[3]-'0') + 1
	}
	return slot, slot != 0
}
