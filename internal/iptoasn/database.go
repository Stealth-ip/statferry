// Package iptoasn resolves public IPv4 addresses against an embedded IPtoASN
// snapshot. Lookups only read the local, immutable database.
package iptoasn

import (
	"bytes"
	"compress/gzip"
	_ "embed"
	"encoding/binary"
	"errors"
	"io"
	"net/netip"
	"slices"
	"sort"
	"strings"
	"unicode"
	"unicode/utf8"
)

//go:embed ipv4.asn.gz
var snapshot []byte

const (
	rangeSize       = 12
	operatorHeader  = 6
	maxSnapshotSize = 32 << 20
)

var errSnapshot = errors.New("invalid embedded IPtoASN snapshot")

// Operator identifies the origin AS and preserves its upstream description.
type Operator struct {
	ASN         uint32
	Description string
}

type Database struct {
	ranges    []byte
	operators []Operator
}

func Load() (*Database, error) {
	return load(snapshot)
}

func load(compressed []byte) (*Database, error) {
	reader, err := gzip.NewReader(bytes.NewReader(compressed))
	if err != nil {
		return nil, errSnapshot
	}
	defer reader.Close()
	data, err := io.ReadAll(io.LimitReader(reader, maxSnapshotSize+1))
	if err != nil || len(data) < 12 || len(data) > maxSnapshotSize || string(data[:4]) != "ASN1" {
		return nil, errSnapshot
	}
	rangeCount := int(binary.BigEndian.Uint32(data[4:8]))
	operatorCount := int(binary.BigEndian.Uint32(data[8:12]))
	data = data[12:]
	if rangeCount <= 0 || rangeCount > len(data)/rangeSize {
		return nil, errSnapshot
	}
	ranges := data[:rangeCount*rangeSize]
	data = data[len(ranges):]
	if operatorCount <= 0 || operatorCount > rangeCount || operatorCount > len(data)/(operatorHeader+1) {
		return nil, errSnapshot
	}

	var previousEnd uint32
	for offset := 0; offset < len(ranges); offset += rangeSize {
		start := binary.BigEndian.Uint32(ranges[offset:])
		end := binary.BigEndian.Uint32(ranges[offset+4:])
		index := binary.BigEndian.Uint32(ranges[offset+8:])
		if start > end || (offset != 0 && start <= previousEnd) || index >= uint32(operatorCount) {
			return nil, errSnapshot
		}
		previousEnd = end
	}
	operators := make([]Operator, 0, operatorCount)
	for range operatorCount {
		if len(data) < operatorHeader {
			return nil, errSnapshot
		}
		asn := binary.BigEndian.Uint32(data)
		size := int(binary.BigEndian.Uint16(data[4:]))
		data = data[operatorHeader:]
		if asn == 0 || size > len(data) || !utf8.Valid(data[:size]) {
			return nil, errSnapshot
		}
		description := string(data[:size])
		if strings.TrimSpace(description) == "" || strings.ContainsFunc(description, unicode.IsControl) {
			return nil, errSnapshot
		}
		operators = append(operators, Operator{ASN: asn, Description: description})
		data = data[size:]
	}
	if len(data) != 0 {
		return nil, errSnapshot
	}
	return &Database{ranges: ranges, operators: operators}, nil
}

// Lookup returns a zero Operator for an unknown or ineligible address.
func (d *Database) Lookup(addr netip.Addr) Operator {
	if d == nil || !addr.Is4() || !addr.IsGlobalUnicast() || addr.IsPrivate() ||
		slices.ContainsFunc(specialIPv4, func(prefix netip.Prefix) bool { return prefix.Contains(addr) }) {
		return Operator{}
	}
	ip := addr.As4()
	target := binary.BigEndian.Uint32(ip[:])
	count := len(d.ranges) / rangeSize
	i := sort.Search(count, func(i int) bool {
		return binary.BigEndian.Uint32(d.ranges[i*rangeSize+4:]) >= target
	})
	if i == count {
		return Operator{}
	}
	entry := d.ranges[i*rangeSize:]
	if target < binary.BigEndian.Uint32(entry) {
		return Operator{}
	}
	return d.operators[binary.BigEndian.Uint32(entry[8:])]
}

// Remaining IANA IPv4 Special-Purpose Address Registry blocks, including
// anycast assignments. IsGlobalUnicast and IsPrivate filter the other blocks.
var specialIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"),
	netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"),
	netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"),
	netip.MustParsePrefix("192.52.193.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"),
	netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"),
	netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}
