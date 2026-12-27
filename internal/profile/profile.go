// Package profile describes the built-in UniFi identities and port layouts.
// Profiles know nothing about a telemetry source or its configuration.
package profile

import "strconv"

const (
	GatewayFiber = "UXGA6AA"
	Flex25G8PoE  = "USWED37"
	Switch48G2   = "USL48"
)

// Role describes a port's capacity in the profile, not observed connectivity.
type Role uint8

const (
	Access Role = iota
	Uplink
	AlternateCombo
	Unassigned
)

type Port struct {
	Slot      int
	Interface string
	Label     string
	Media     string
	Role      Role
	PoECaps   int
}

// Model is a copy of immutable built-in metadata. Port indices are 1-based
// and use the controller's fixed numbering, including unassigned positions.
type Model struct {
	Code          string
	Display       string
	Firmware      string
	PortCount     int
	LogicalUplink int
	CopperWAN     int
	SFPWAN        int
}

func Lookup(code string) (Model, bool) {
	switch code {
	case GatewayFiber:
		// https://fw-update.ui.com/api/firmware/275a0f21-a5de-4d39-84af-275247e78f5c
		return Model{Code: code, Display: "Gateway Fiber", Firmware: "6.0.19.36570",
			PortCount: 7, LogicalUplink: 6, CopperWAN: 5, SFPWAN: 7}, true
	case Flex25G8PoE:
		// https://fw-update.ui.com/api/firmware/2f8a0581-b036-4197-8b2e-8673a57ee54b
		return Model{Code: code, Display: "Switch Flex 2.5G 8 PoE", Firmware: "7.4.12.1073",
			PortCount: 10, LogicalUplink: 10}, true
	case Switch48G2:
		// Virtual USW-24/48 firmware metadata, not installed firmware.
		// Official USMULTUSW16POE release 7.6.11.17272 (2026-11-23):
		// https://community.ui.com/releases/8d0d0873-3fc3-4341-bda3-ee52167b5a83
		return Model{Code: code, Display: "Switch 48", Firmware: "7.6.11.17272",
			PortCount: 52, LogicalUplink: 48}, true
	default:
		return Model{}, false
	}
}

func (m Model) Port(slot int) (Port, bool) {
	if slot < 1 || slot > m.PortCount {
		return Port{}, false
	}
	port := Port{Slot: slot, Interface: "eth" + strconv.Itoa(slot-1), Label: "Port " + strconv.Itoa(slot)}
	switch m.Code {
	case GatewayFiber:
		// Port 6 is reserved only for a configured logical peer; legacy
		// explicit WAN/LAN layouts can otherwise use that slot.
		switch slot {
		case m.CopperWAN:
			port.Media = "GE"
		case m.LogicalUplink, m.SFPWAN:
			port.Media = "SFP+"
		}
	case Flex25G8PoE:
		switch slot {
		case 9:
			port.Media, port.Role = "10GbE", AlternateCombo
		case m.LogicalUplink:
			port.Media, port.Role = "SFP+", Uplink
		default:
			port.Media, port.PoECaps = "2.5GbE", 7
		}
	case Switch48G2:
		switch {
		case slot > m.LogicalUplink:
			port.Media, port.Role = "SFP", Unassigned
		case slot == m.LogicalUplink:
			port.Media, port.Role = "GE", Uplink
		default:
			port.Media = "GE"
		}
	default:
		return Port{}, false
	}
	return port, true
}
