package iptoasn

import (
	"bytes"
	"compress/gzip"
	"errors"
	"net/netip"
	"testing"
)

func TestEmbeddedIPv4Snapshot(t *testing.T) {
	db, err := Load()
	if err != nil {
		t.Fatal(err)
	}
	// Test addresses are selected from the published AS12400 announcement
	// 2.52.0.0/14, including both inclusive boundaries in this snapshot.
	partner := Operator{ASN: 12400, Description: "PARTNER-AS Partner Communications Ltd."}
	for _, address := range []string{"2.52.0.0", "2.52.0.42", "2.55.255.255"} {
		if got := db.Lookup(netip.MustParseAddr(address)); got != partner {
			t.Errorf("%s resolved to %+v, want %+v", address, got, partner)
		}
	}
	if got := db.Lookup(netip.MustParseAddr("2.56.0.0")); got == partner {
		t.Errorf("lookup returned AS12400 past the end of the range")
	}
	for _, address := range []string{"1.0.1.5", "10.0.0.1", "100.64.0.1", "172.16.0.1", "192.168.0.1",
		"127.0.0.1", "169.254.1.1", "192.0.0.9", "192.0.2.5", "192.31.196.1", "192.52.193.1",
		"192.88.99.2", "192.175.48.1", "198.18.0.1", "198.51.100.1", "203.0.113.1",
		"224.0.0.1", "240.0.0.1", "2001:db8::1", "::ffff:2.52.0.42"} {
		if got := db.Lookup(netip.MustParseAddr(address)); got != (Operator{}) {
			t.Errorf("%s unexpectedly resolved to %+v", address, got)
		}
	}
}

func TestSnapshotUnavailable(t *testing.T) {
	corrupt := bytes.Clone(snapshot)
	corrupt[len(corrupt)-8] ^= 1 // Corrupt the gzip checksum.
	var malformed bytes.Buffer
	writer := gzip.NewWriter(&malformed)
	if _, err := writer.Write([]byte("ASN1\x00\x00\x00\x01\x00\x00\x00\x01")); err != nil {
		t.Fatal(err)
	}
	if err := writer.Close(); err != nil {
		t.Fatal(err)
	}
	for name, data := range map[string][]byte{
		"missing": nil, "corrupt gzip": corrupt, "missing IPv4 range": malformed.Bytes(),
	} {
		t.Run(name, func(t *testing.T) {
			db, err := load(data)
			if db != nil || !errors.Is(err, errSnapshot) {
				t.Fatalf("load returned database %v, error %v", db != nil, err)
			}
			if got := db.Lookup(netip.MustParseAddr("2.52.0.42")); got != (Operator{}) {
				t.Fatalf("unavailable database resolved %+v", got)
			}
		})
	}
}
