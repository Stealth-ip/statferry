package snmp

import (
	"context"
	"errors"
	"math"
	"net"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/gosnmp/gosnmp"

	"statferry/internal/config"
)

func TestIndexedCounterReply(t *testing.T) {
	collector, err := New(config.SNMP{
		Endpoint: "192.0.2.10:161",
		Indices:  map[string]int32{"test-interface": 25},
	}, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	query := collector.queries[0]
	if !slices.Equal(query.oids, []string{".1.3.6.1.2.1.31.1.1.1.1.25", ".1.3.6.1.2.1.31.1.1.1.6.25", ".1.3.6.1.2.1.31.1.1.1.10.25"}) {
		t.Fatalf("unexpected IF-MIB GET OIDs %v", query.oids)
	}
	fixture := func() *gosnmp.SnmpPacket {
		return &gosnmp.SnmpPacket{
			Version: gosnmp.Version3, SecurityModel: gosnmp.UserSecurityModel,
			MsgFlags: gosnmp.AuthPriv, PDUType: gosnmp.GetResponse,
			Variables: []gosnmp.SnmpPDU{
				{Name: query.oids[0], Type: gosnmp.OctetString, Value: []byte(query.name)},
				{Name: query.oids[1], Type: gosnmp.Counter64, Value: uint64(math.MaxUint64)},
				{Name: query.oids[2], Type: gosnmp.Counter64, Value: uint64(1 << 50)},
			},
		}
	}
	if result, err := parseReply(fixture(), query); err != nil || result.RXBytes != math.MaxUint64 || result.TXBytes != 1<<50 {
		t.Fatalf("counters %v, error %v", result, err)
	}
	for _, test := range []struct {
		name   string
		change func(*gosnmp.SnmpPacket)
		want   error
	}{
		{"ifIndex reused", func(p *gosnmp.SnmpPacket) { p.Variables[0].Value = []byte("different-interface") }, errName},
		{"reordered OID", func(p *gosnmp.SnmpPacket) { p.Variables[1].Name = query.oids[2] }, errReply},
		{"missing high-capacity counter", func(p *gosnmp.SnmpPacket) { p.Variables[1].Type = gosnmp.NoSuchInstance }, errReply},
		{"32-bit fallback", func(p *gosnmp.SnmpPacket) { p.Variables[2].Type = gosnmp.Counter32 }, errReply},
		{"v2c reply", func(p *gosnmp.SnmpPacket) { p.Version = gosnmp.Version2c }, errReply},
		{"unencrypted reply", func(p *gosnmp.SnmpPacket) { p.MsgFlags = gosnmp.AuthNoPriv }, errReply},
		{"discovery report", func(p *gosnmp.SnmpPacket) { p.PDUType = gosnmp.Report }, errReply},
		{"partial reply", func(p *gosnmp.SnmpPacket) { p.Variables = p.Variables[:2] }, errReply},
	} {
		t.Run(test.name, func(t *testing.T) {
			packet := fixture()
			test.change(packet)
			if result, err := parseReply(packet, query); result != (Counters{}) || !errors.Is(err, test.want) {
				t.Fatalf("rejected result %v, error %v", result, err)
			}
		})
	}
}

func TestPollCancelsAnOutstandingDatagram(t *testing.T) {
	socket, err := net.ListenPacket("udp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	defer socket.Close()
	dir := t.TempDir()
	secret := func(name, value string) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, []byte(value+"\n"), 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	collector, err := New(config.SNMP{
		Endpoint: socket.LocalAddr().String(), UsernameFile: secret("user", "fixture-user"),
		AuthFile: secret("auth", "fixture-authentication"), PrivacyFile: secret("privacy", "fixture-privacy"),
		Indices: map[string]int32{"test-interface": 1},
	}, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	result := make(chan error, 1)
	go func() {
		_, err := collector.Poll(ctx)
		result <- err
	}()
	if err := socket.SetReadDeadline(time.Now().Add(2 * time.Second)); err != nil {
		t.Fatal(err)
	}
	var data [2048]byte
	n, _, err := socket.ReadFrom(data[:])
	if err != nil {
		t.Fatal(err)
	}
	var decoder gosnmp.GoSNMP
	packet, err := decoder.SnmpDecodePacket(data[:n])
	if err != nil || packet.Version != gosnmp.Version3 || packet.PDUType != gosnmp.GetRequest || len(packet.Variables) != 0 {
		t.Fatal("expected only an SNMPv3 discovery GET before authentication")
	}
	cancel()
	select {
	case err := <-result:
		if !errors.Is(err, context.Canceled) {
			t.Fatalf("expected cancellation, got %v", err)
		}
	case <-time.After(time.Second):
		t.Fatal("cancellation did not stop the UDP receive promptly")
	}
}
