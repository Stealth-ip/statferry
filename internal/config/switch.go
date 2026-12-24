package config

import (
	"errors"

	"statferry/internal/identity"
)

// SwitchSettings is optional in standalone Flex mode. Physical ports are
// discovered from RB5009 factory identities, not supplied virtual port numbers.
type SwitchSettings struct {
	MAC          string        `yaml:"mac"`
	WiredClients *WiredClients `yaml:"wired_clients"`
}

func (s SwitchSettings) validate() error {
	if s.MAC != "" && !identity.ValidCompanionMAC(s.MAC) {
		return errors.New("switch.mac must be a canonical nonzero unicast MAC address")
	}
	if s.WiredClients != nil {
		return s.WiredClients.validate(true)
	}
	return nil
}
