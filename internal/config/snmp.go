package config

import (
	"errors"
	"net/netip"
	"strings"
	"unicode"
)

// SNMP configures the explicit interface counter comparison.
type SNMP struct {
	Endpoint     string           `yaml:"endpoint"`
	UsernameFile string           `yaml:"username_file"`
	AuthProtocol string           `yaml:"auth_protocol"`
	AuthFile     string           `yaml:"auth_password_file"`
	PrivacyFile  string           `yaml:"privacy_password_file"`
	Indices      map[string]int32 `yaml:"interface_indices"`
}

func (s SNMP) validate(ports []Port) error {
	if _, err := s.Target(); err != nil {
		return err
	}
	if _, err := s.Authentication(); err != nil {
		return err
	}
	mapped := make(map[string]bool, len(ports))
	for _, port := range ports {
		mapped[port.CounterSource] = true
	}
	if len(s.Indices) == 0 || len(s.Indices) > len(mapped) {
		return errors.New("snmp.interface_indices must select one or more mapped counter sources")
	}
	indices := make(map[int32]bool, len(s.Indices))
	for name, index := range s.Indices {
		if !mapped[name] || index < 1 || indices[index] {
			return errors.New("snmp.interface_indices must map configured counter sources to unique positive ifIndex values")
		}
		indices[index] = true
	}
	_, _, _, err := s.Credentials()
	return err
}

const (
	SNMPAuthSHA256 = "sha256"
	SNMPAuthSHA1   = "sha1"
)

// Authentication defaults to SHA-256. A peer requiring SHA-1 needs an
// explicit configuration choice.
func (s SNMP) Authentication() (string, error) {
	switch s.AuthProtocol {
	case "", SNMPAuthSHA256:
		return SNMPAuthSHA256, nil
	case SNMPAuthSHA1:
		return SNMPAuthSHA1, nil
	default:
		return "", errors.New("snmp.auth_protocol must be sha256 or sha1")
	}
}

// Target returns the configured literal UDP endpoint without resolving DNS.
func (s SNMP) Target() (netip.AddrPort, error) {
	target, err := netip.ParseAddrPort(s.Endpoint)
	addr := target.Addr()
	if err != nil || target.Port() == 0 || addr.Zone() != "" || (!addr.IsGlobalUnicast() && !addr.IsLoopback()) {
		return netip.AddrPort{}, errors.New("snmp.endpoint must be a literal unicast IP address with a numeric UDP port")
	}
	return target, nil
}

// Credentials reads the SNMPv3 USM username and independent passphrases.
func (s SNMP) Credentials() (username, auth, privacy string, err error) {
	username, ok := readSecretFile(s.UsernameFile)
	if !ok || len(username) > 32 || strings.TrimSpace(username) != username || strings.ContainsFunc(username, unicode.IsControl) {
		return "", "", "", errors.New("snmp.username_file must contain an SNMPv3 username of 1 to 32 bytes")
	}
	auth, ok = readSecretFile(s.AuthFile)
	if !ok || len(auth) < 8 {
		return "", "", "", errors.New("snmp.auth_password_file must contain a passphrase of at least 8 bytes")
	}
	privacy, ok = readSecretFile(s.PrivacyFile)
	if !ok || len(privacy) < 8 || privacy == auth {
		return "", "", "", errors.New("snmp.privacy_password_file must contain a distinct passphrase of at least 8 bytes")
	}
	return username, auth, privacy, nil
}
