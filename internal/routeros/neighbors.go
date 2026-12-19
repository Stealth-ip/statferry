package routeros

import (
	"context"
	"errors"
	"strings"
	"time"

	"statferry/internal/telemetry"
)

// PollTopology explicitly collects the DHCP, ARP, and LLDP observations in
// one bounded API-SSL session. A rejected query leaves the other sources
// usable. Transport failures preserve only the queries already completed.
func (c *Collector) PollTopology(ctx context.Context) (telemetry.TopologyObservations, error) {
	ctx, cancel := context.WithTimeout(ctx, c.polling.Timeout)
	defer cancel()
	s, closeSession, err := c.openSession(ctx)
	if err != nil {
		return telemetry.TopologyObservations{}, err
	}
	defer closeSession()

	clients, clientErr := s.clients()
	result := telemetry.TopologyObservations{ClientObservations: clients}
	if clientErr != nil && !errors.Is(clientErr, errReject) {
		return result, pollError(ctx, clientErr, errReply)
	}
	result.LLDP, err = s.neighbors()
	if err != nil && !errors.Is(err, errReject) {
		return result, pollError(ctx, err, errReply)
	}
	if err != nil || clientErr != nil {
		return result, errReject
	}
	return result, nil
}

func (s session) neighbors() ([]telemetry.NeighborObservation, error) {
	observedAt := time.Now()
	if err := writeSentence(s.conn, "/ip/neighbor/print", "=.proplist=interface,mac-address,age,discovered-by"); err != nil {
		return nil, err
	}
	rows := make([]telemetry.NeighborObservation, 0)
	seen := make(map[telemetry.NeighborObservation]struct{})
	var hasRows, hasProtocols bool
	err := s.readRows(func(fields map[string]string) {
		hasRows = true
		hasProtocols = hasProtocols || fields["discovered-by"] != ""
		row, ok := neighborObservation(fields, observedAt)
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
	if hasRows && !hasProtocols {
		return nil, errReply
	}
	return rows, nil
}

func neighborObservation(fields map[string]string, observedAt time.Time) (telemetry.NeighborObservation, bool) {
	protocols := fields["discovered-by"]
	hasLLDP := false
	for protocol := range strings.SplitSeq(protocols, ",") {
		if strings.TrimSpace(protocol) == "lldp" {
			hasLLDP = true
			break
		}
	}
	mac, ok := clientMAC(fields["mac-address"])
	if !hasLLDP || !ok {
		return telemetry.NeighborObservation{}, false
	}
	age, ageKnown := parseRouterDuration(fields["age"])
	return telemetry.NeighborObservation{
		ObservedAt: observedAt, Interface: clientScope(fields["interface"]), MAC: mac,
		DiscoveryAge: age, DiscoveryAgeKnown: ageKnown, LLDPOnly: strings.TrimSpace(protocols) == "lldp",
	}, true
}
