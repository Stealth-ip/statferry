package config

import (
	"errors"
	"net/netip"
)

// IPFIX enables reception from one operator-configured IPv4 exporter.
type IPFIX struct {
	Listen           string         `yaml:"listen"`
	Exporter         string         `yaml:"exporter"`
	InterfaceIndices map[int]uint32 `yaml:"interface_indices"`
}

func (i IPFIX) validate(ports []Port) error {
	if _, _, err := i.Endpoints(); err != nil {
		return err
	}
	slots := make(map[int]bool, len(ports))
	for _, port := range ports {
		slots[port.Slot] = true
	}
	if len(i.InterfaceIndices) < 2 || len(i.InterfaceIndices) > len(slots) {
		return errors.New("ipfix.interface_indices must select at least two configured slots")
	}
	indices := make(map[uint32]bool, len(i.InterfaceIndices))
	for slot, index := range i.InterfaceIndices {
		if !slots[slot] || index == 0 || indices[index] {
			return errors.New("ipfix.interface_indices must map configured slots to unique positive interface indices")
		}
		indices[index] = true
	}
	return nil
}

// Endpoints returns the literal listener address and accepted packet source.
func (i IPFIX) Endpoints() (netip.AddrPort, netip.Addr, error) {
	listen, err := netip.ParseAddrPort(i.Listen)
	addr := listen.Addr()
	if err != nil || !addr.Is4() || listen.Port() < 1024 ||
		!(addr.IsUnspecified() || addr.IsGlobalUnicast() || addr.IsLoopback()) {
		return netip.AddrPort{}, netip.Addr{}, errors.New("ipfix.listen must be a literal IPv4 listener with a UDP port from 1024 to 65535")
	}
	exporter, err := netip.ParseAddr(i.Exporter)
	if err != nil || !exporter.Is4() || !(exporter.IsGlobalUnicast() || exporter.IsLoopback()) {
		return netip.AddrPort{}, netip.Addr{}, errors.New("ipfix.exporter must be a literal unicast IPv4 address")
	}
	return listen, exporter, nil
}
