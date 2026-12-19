// Package snmp reads a bounded set of IF-MIB interface counters using SNMPv3.
package snmp

import (
	"cmp"
	"context"
	"errors"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"github.com/gosnmp/gosnmp"

	"statferry/internal/config"
)

const (
	ifName        = ".1.3.6.1.2.1.31.1.1.1.1."
	ifHCInOctets  = ".1.3.6.1.2.1.31.1.1.1.6."
	ifHCOutOctets = ".1.3.6.1.2.1.31.1.1.1.10."
)

var (
	errConnect = errors.New("could not open SNMPv3 transport")
	errRead    = errors.New("SNMPv3 interface GET failed")
	errReply   = errors.New("SNMPv3 interface reply did not match the requested counter types or authentication level")
	errName    = errors.New("SNMPv3 ifIndex did not match the configured interface name")
)

// Counters are kept outside the RouterOS telemetry stream used by the bridge.
type Counters struct {
	RXBytes uint64 `json:"rx_bytes"`
	TXBytes uint64 `json:"tx_bytes"`
}

type Observation struct {
	ObservedAt time.Time
	Interfaces map[string]Counters
}

type interfaceQuery struct {
	name string
	oids []string
}

type Collector struct {
	settings config.SNMP
	target   netip.AddrPort
	timeout  time.Duration
	auth     gosnmp.SnmpV3AuthProtocol
	queries  []interfaceQuery
}

func New(settings config.SNMP, timeout time.Duration) (*Collector, error) {
	target, err := settings.Target()
	if err != nil {
		return nil, err
	}
	protocol, err := settings.Authentication()
	if err != nil {
		return nil, err
	}
	auth := gosnmp.SHA256
	if protocol == config.SNMPAuthSHA1 {
		auth = gosnmp.SHA
	}
	if timeout <= 0 || timeout > time.Hour || len(settings.Indices) < 1 || len(settings.Indices) > 7 {
		return nil, errors.New("invalid SNMPv3 comparison bounds")
	}
	queries := make([]interfaceQuery, 0, len(settings.Indices))
	for name, index := range settings.Indices {
		if index < 1 {
			return nil, errors.New("invalid SNMPv3 interface index")
		}
		suffix := strconv.FormatInt(int64(index), 10)
		queries = append(queries, interfaceQuery{name: name, oids: []string{
			ifName + suffix, ifHCInOctets + suffix, ifHCOutOctets + suffix,
		}})
	}
	slices.SortFunc(queries, func(a, b interfaceQuery) int {
		return cmp.Compare(a.name, b.name)
	})
	return &Collector{settings: settings, target: target, timeout: timeout, auth: auth, queries: queries}, nil
}

// Poll uses one SNMPv3 session and one indexed GET per configured interface.
// It returns a complete, source-specific observation or an error.
func (c *Collector) Poll(ctx context.Context) (Observation, error) {
	ctx, cancel := context.WithTimeout(ctx, c.timeout)
	defer cancel()
	username, auth, privacy, err := c.settings.Credentials()
	if err != nil {
		return Observation{}, err
	}
	client := &gosnmp.GoSNMP{
		Target: c.target.Addr().String(), Port: c.target.Port(), Transport: "udp",
		Context: ctx, Timeout: c.timeout, MaxOids: 3,
		Version: gosnmp.Version3, MsgFlags: gosnmp.AuthPriv, SecurityModel: gosnmp.UserSecurityModel,
		SecurityParameters: &gosnmp.UsmSecurityParameters{
			UserName: username, AuthenticationProtocol: c.auth, AuthenticationPassphrase: auth,
			PrivacyProtocol: gosnmp.AES, PrivacyPassphrase: privacy,
		},
	}
	defer client.Close()
	if err := client.Connect(); err != nil {
		return Observation{}, pollError(ctx, errConnect)
	}
	conn := client.Conn
	stop := context.AfterFunc(ctx, func() { _ = conn.Close() })
	defer stop()

	values := make(map[string]Counters, len(c.queries))
	for _, query := range c.queries {
		packet, err := client.Get(query.oids)
		if err != nil {
			return Observation{}, pollError(ctx, errRead)
		}
		value, err := parseReply(packet, query)
		if err != nil {
			return Observation{}, err
		}
		values[query.name] = value
	}
	if err := ctx.Err(); err != nil {
		return Observation{}, err
	}
	return Observation{ObservedAt: time.Now(), Interfaces: values}, nil
}

func parseReply(packet *gosnmp.SnmpPacket, query interfaceQuery) (Counters, error) {
	if packet == nil || packet.Version != gosnmp.Version3 || packet.SecurityModel != gosnmp.UserSecurityModel ||
		packet.MsgFlags&gosnmp.AuthPriv != gosnmp.AuthPriv || packet.PDUType != gosnmp.GetResponse ||
		packet.Error != gosnmp.NoError || packet.ErrorIndex != 0 || len(packet.Variables) != 3 {
		return Counters{}, errReply
	}
	name, rx, tx := packet.Variables[0], packet.Variables[1], packet.Variables[2]
	interfaceName, nameOK := name.Value.([]byte)
	rxBytes, rxOK := rx.Value.(uint64)
	txBytes, txOK := tx.Value.(uint64)
	if name.Name != query.oids[0] || name.Type != gosnmp.OctetString || !nameOK ||
		rx.Name != query.oids[1] || rx.Type != gosnmp.Counter64 || !rxOK ||
		tx.Name != query.oids[2] || tx.Type != gosnmp.Counter64 || !txOK {
		return Counters{}, errReply
	}
	if string(interfaceName) != query.name {
		return Counters{}, errName
	}
	return Counters{RXBytes: rxBytes, TXBytes: txBytes}, nil
}

func pollError(ctx context.Context, fallback error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	return fallback
}
