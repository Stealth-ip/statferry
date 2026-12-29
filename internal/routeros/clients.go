package routeros

import (
	"context"
	"errors"
	"net"
	"net/netip"
	"strings"
	"time"
	"unicode"

	"statferry/internal/telemetry"
)

// PollClients explicitly reads DHCP leases and IPv4 ARP. The ordinary gateway
// poll does not collect client addresses. An unusable source does not discard
// completed observations from the other source.
func (c *Collector) PollClients(ctx context.Context) (telemetry.ClientObservations, error) {
	ctx, cancel := context.WithTimeout(ctx, c.polling.Timeout)
	defer cancel()
	s, closeSession, err := c.openSession(ctx)
	if err != nil {
		return telemetry.ClientObservations{}, err
	}
	defer closeSession()

	result, err := s.clients()
	if err != nil && !errors.Is(err, errReject) {
		err = pollError(ctx, err, errReply)
	}
	return result, err
}

func (s session) clients() (telemetry.ClientObservations, error) {
	dhcp, dhcpErr := s.dhcpLeases()
	if dhcpErr != nil && !errors.Is(dhcpErr, errReject) {
		return telemetry.ClientObservations{}, dhcpErr
	}
	arp, arpErr := s.arpEntries()
	result := telemetry.ClientObservations{DHCP: dhcp, ARP: arp}
	if errors.Is(arpErr, errReject) || arpErr == nil && dhcpErr != nil {
		return result, errReject
	}
	return result, arpErr
}

func (s session) dhcpLeases() ([]telemetry.ClientObservation, error) {
	if err := writeSentence(s.conn, "/ip/dhcp-server/lease/print",
		"=.proplist=address,mac-address,server,status,last-seen,expires-after,active-address,active-mac-address,active-server,disabled,block-access"); err != nil {
		return nil, err
	}
	return s.readClientRows(dhcpObservation)
}

func (s session) arpEntries() ([]telemetry.ClientObservation, error) {
	if err := writeSentence(s.conn, "/ip/arp/print",
		"=.proplist=address,mac-address,interface,vrf,status,complete,disabled,invalid,published"); err != nil {
		return nil, err
	}
	return s.readClientRows(arpObservation)
}

func (s session) readClientRows(parse func(map[string]string, time.Time) (telemetry.ClientObservation, bool)) ([]telemetry.ClientObservation, error) {
	rows := make([]telemetry.ClientObservation, 0)
	seen := make(map[telemetry.ClientObservation]struct{})
	observedAt := time.Now()
	err := s.readRows(func(fields map[string]string) {
		row, ok := parse(fields, observedAt)
		if !ok {
			return
		}
		if _, duplicate := seen[row]; !duplicate {
			seen[row] = struct{}{}
			rows = append(rows, row)
		}
	})
	if err != nil {
		return nil, err
	}
	return rows, nil
}

func dhcpObservation(fields map[string]string, observedAt time.Time) (telemetry.ClientObservation, bool) {
	if fields["status"] != "bound" || flagSet(fields["disabled"]) || flagSet(fields["block-access"]) {
		return telemetry.ClientObservation{}, false
	}
	address, mac := fields["active-address"], fields["active-mac-address"]
	if address == "" && mac == "" {
		address, mac = fields["address"], fields["mac-address"]
	}
	ip, canonicalMAC, ok := clientBinding(address, mac)
	if !ok {
		return telemetry.ClientObservation{}, false
	}
	server := fields["active-server"]
	if server == "" {
		server = fields["server"]
	}
	row := telemetry.ClientObservation{
		Source: telemetry.ClientSourceDHCP, ObservedAt: observedAt,
		IP: ip, MAC: canonicalMAC, State: telemetry.ClientCurrent, DHCPServer: clientScope(server),
	}
	row.LastSeenAge, row.LastSeenKnown = parseRouterDuration(fields["last-seen"])
	if remaining, known := parseRouterDuration(fields["expires-after"]); known {
		row.LeaseExpiresAt = observedAt.Add(remaining)
		if remaining == 0 {
			row.State = telemetry.ClientStale
		}
	}
	return row, true
}

func arpObservation(fields map[string]string, observedAt time.Time) (telemetry.ClientObservation, bool) {
	if flagSet(fields["disabled"]) || flagSet(fields["invalid"]) || flagSet(fields["published"]) {
		return telemetry.ClientObservation{}, false
	}
	if complete := fields["complete"]; complete != "" && !flagSet(complete) {
		return telemetry.ClientObservation{}, false
	}
	var state telemetry.ClientState
	switch fields["status"] {
	case "reachable":
		state = telemetry.ClientCurrent
	case "stale":
		state = telemetry.ClientStale
	case "delay", "probe":
		state = telemetry.ClientUnconfirmed
	case "permanent":
		state = telemetry.ClientUnconfirmed
		// Require complete, explicit flags; a partly described static
		// neighbor is not authoritative evidence of an assignment.
		if explicitFlag(fields["complete"], true) &&
			explicitFlag(fields["disabled"], false) &&
			explicitFlag(fields["invalid"], false) &&
			explicitFlag(fields["published"], false) {
			state = telemetry.ClientConfiguredBinding
		}
	default:
		return telemetry.ClientObservation{}, false
	}
	ip, mac, ok := clientBinding(fields["address"], fields["mac-address"])
	if !ok {
		return telemetry.ClientObservation{}, false
	}
	return telemetry.ClientObservation{
		Source: telemetry.ClientSourceARP, ObservedAt: observedAt, IP: ip, MAC: mac, State: state,
		Interface: clientScope(fields["interface"]), VRF: clientScope(fields["vrf"]),
	}, true
}

func clientBinding(address, hardware string) (netip.Addr, string, bool) {
	ip, err := netip.ParseAddr(address)
	if err != nil || !ip.Is4() || ip.IsUnspecified() || ip.IsMulticast() || ip.As4() == [4]byte{255, 255, 255, 255} {
		return netip.Addr{}, "", false
	}
	mac, ok := clientMAC(hardware)
	if !ok {
		return netip.Addr{}, "", false
	}
	return ip, mac, true
}

func clientMAC(value string) (string, bool) {
	mac, err := net.ParseMAC(value)
	if err != nil || len(mac) != 6 || mac[0]&1 != 0 || [6]byte(mac) == [6]byte{} {
		return "", false
	}
	return mac.String(), true
}

func flagSet(value string) bool {
	return value == "true" || value == "yes"
}

func clientScope(value string) string {
	if strings.TrimSpace(value) != value || strings.ContainsFunc(value, unicode.IsControl) {
		return ""
	}
	return value
}
