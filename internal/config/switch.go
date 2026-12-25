package config

import (
	"errors"

	"statferry/internal/identity"
)

// SwitchSettings is optional in standalone Flex mode. Physical ports are
// discovered from RB5009 factory identities, not supplied virtual port numbers.
type SwitchSettings struct {
	MAC          string        `yaml:"mac"`
	Uplink       string        `yaml:"uplink"`
	WiredClients *WiredClients `yaml:"wired_clients"`
}

func (s SwitchSettings) validate() error {
	if s.MAC != "" && !identity.ValidCompanionMAC(s.MAC) {
		return errors.New("switch.mac must be a canonical nonzero unicast MAC address")
	}
	switch s.Uplink {
	case "", "ether1", "ether2", "ether3", "ether4", "ether5", "ether6", "ether7", "ether8", "sfp-sfpplus1":
	default:
		return errors.New("switch.uplink must be an RB5009 factory port name (ether1–ether8 or sfp-sfpplus1)")
	}
	if s.WiredClients != nil {
		return s.WiredClients.validate(true)
	}
	return nil
}
