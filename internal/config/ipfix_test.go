package config

import "testing"

func TestIPFIXValidation(t *testing.T) {
	ports := []Port{{Slot: 1}, {Slot: 5}}
	for _, tc := range []struct {
		name string
		edit func(*IPFIX)
		ok   bool
	}{
		{"literal management addresses", func(*IPFIX) {}, true},
		{"container wildcard", func(c *IPFIX) { c.Listen = "0.0.0.0:2055" }, true},
		{"privileged port", func(c *IPFIX) { c.Listen = "192.0.2.20:80" }, false},
		{"ambiguous listener", func(c *IPFIX) { c.Listen = "localhost:2055" }, false},
		{"remote address wildcard", func(c *IPFIX) { c.Exporter = "0.0.0.0" }, false},
		{"remote multicast", func(c *IPFIX) { c.Exporter = "224.0.0.1" }, false},
		{"unconfigured slot", func(c *IPFIX) { c.InterfaceIndices = map[int]uint32{1: 2, 3: 3} }, false},
		{"shared index", func(c *IPFIX) { c.InterfaceIndices[5] = 2 }, false},
		{"zero index", func(c *IPFIX) { c.InterfaceIndices[5] = 0 }, false},
		{"single slot", func(c *IPFIX) { delete(c.InterfaceIndices, 5) }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			settings := IPFIX{Listen: "192.0.2.20:2055", Exporter: "192.0.2.21", InterfaceIndices: map[int]uint32{1: 2, 5: 3}}
			tc.edit(&settings)
			if err := settings.validate(ports); (err == nil) != tc.ok {
				t.Fatalf("validation returned %v, expected success: %v", err, tc.ok)
			}
		})
	}
}
