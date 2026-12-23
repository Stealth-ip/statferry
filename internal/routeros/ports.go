package routeros

import (
	"cmp"
	"context"
	"errors"
	"slices"
	"strings"
	"time"

	"statferry/internal/telemetry"
)

// PortInventory holds one independent read of RouterOS Ethernet ports.
type PortInventory struct {
	ObservedAt time.Time      `json:"observed_at"`
	Ports      []PhysicalPort `json:"ports"`
}

const ethernetInventoryProjection = "=.proplist=.id,name,default-name,running,disabled"
const companionPortProjection = ethernetInventoryProjection + ",loop-protect-status"

type PhysicalPort struct {
	PoE               *PoEObservation `json:"poe,omitempty"`
	id                string
	loopProtected     bool
	Name              string  `json:"name"`
	DefaultName       string  `json:"default_name,omitempty"`
	IdentityAmbiguous bool    `json:"identity_ambiguous,omitempty"`
	LinkState         string  `json:"link_state"`
	CounterStatus     string  `json:"counter_status"`
	RXBytes           *uint64 `json:"rx_bytes"`
	TXBytes           *uint64 `json:"tx_bytes"`
}

type portCounterRow struct {
	stats     telemetry.Interface
	valid     bool
	duplicate bool
}

// InspectPorts joins Ethernet inventory and interface accounting observations
// by exact current name in one bounded API-SSL session.
func (c *Collector) InspectPorts(ctx context.Context) (PortInventory, error) {
	ctx, cancel := context.WithTimeout(ctx, c.polling.Timeout)
	defer cancel()
	s, closeSession, err := c.openSession(ctx)
	if err != nil {
		return PortInventory{}, err
	}
	defer closeSession()

	ports, err := s.ethernetPorts()
	if err != nil {
		return PortInventory{}, inspectionError(ctx, err)
	}
	report := PortInventory{ObservedAt: time.Now().UTC(), Ports: ports}
	if len(ports) == 0 {
		return report, nil
	}
	rows := make(map[string]portCounterRow, len(ports))
	err = s.readInterfaceRows(func(fields map[string]string) {
		name := fields["name"]
		if !validInterfaceName(name) {
			return
		}
		if _, exists := rows[name]; exists {
			rows[name] = portCounterRow{duplicate: true}
			return
		}
		stats, valid := parseInterface(fields)
		rows[name] = portCounterRow{stats: stats, valid: valid}
	})
	for i := range ports {
		port := &ports[i]
		row := rows[port.Name]
		switch {
		case port.IdentityAmbiguous || err == nil && row.duplicate:
			port.CounterStatus = "ambiguous"
		case err != nil:
			port.CounterStatus = "unavailable"
		case !row.valid:
			port.CounterStatus = "missing"
		default:
			port.CounterStatus = "available"
			port.RXBytes, port.TXBytes = &row.stats.RXBytes, &row.stats.TXBytes
		}
	}
	if err == nil && c.router.PoEInventory {
		s.observePoE(ports)
	}
	return report, inspectionError(ctx, err)
}

func (s session) ethernetPorts() ([]PhysicalPort, error) {
	return s.ethernetInventory("=.proplist=name,default-name,running,disabled")
}

func (s session) ethernetInventory(projection string) ([]PhysicalPort, error) {
	return s.readEthernetInventory(projection, projection == companionPortProjection)
}

func (s session) discoveryEthernetInventory(projection string) ([]PhysicalPort, error) {
	return s.readEthernetInventory(projection, true)
}

func (s session) readEthernetInventory(projection string, rejectMalformed bool) ([]PhysicalPort, error) {
	if err := writeSentence(s.conn, "/interface/ethernet/print", projection); err != nil {
		return nil, err
	}
	ports := make([]PhysicalPort, 0)
	names, defaults, ids := make(map[string]int), make(map[string]int), make(map[string]int)
	err := s.readTelemetryRows(func(fields map[string]string) {
		name, defaultName := fields["name"], fields["default-name"]
		id := strings.ToUpper(fields[".id"])
		if id != "" {
			ids[id]++
		}
		if validInterfaceName(defaultName) {
			defaults[defaultName]++
		} else {
			defaultName = ""
		}
		if !validInterfaceName(name) {
			return
		}
		names[name]++
		ports = append(ports, PhysicalPort{
			id: fields[".id"], Name: name, DefaultName: defaultName, LinkState: linkLabel(parseLinkState(fields)),
			loopProtected: projection == companionPortProjection && parseLoopProtection(fields),
		})
	}, rejectMalformed)
	if err != nil {
		return nil, err
	}
	for i := range ports {
		port := &ports[i]
		if names[port.Name] > 1 || defaults[port.DefaultName] > 1 || ids[strings.ToUpper(port.id)] > 1 {
			port.IdentityAmbiguous = true
			port.LinkState = "unknown"
		}
	}
	slices.SortFunc(ports, func(a, b PhysicalPort) int {
		return cmp.Or(cmp.Compare(a.Name, b.Name), cmp.Compare(a.DefaultName, b.DefaultName))
	})
	return ports, nil
}

func linkLabel(state telemetry.LinkState) string {
	switch state {
	case telemetry.LinkUp:
		return "up"
	case telemetry.LinkDown:
		return "down"
	case telemetry.LinkDisabled:
		return "disabled"
	default:
		return "unknown"
	}
}

func inspectionError(ctx context.Context, err error) error {
	if err == nil || errors.Is(err, errReject) {
		return err
	}
	return pollError(ctx, err, errReply)
}
