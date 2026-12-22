package routeros

import "testing"

func TestParseOptionalInterfaceCounters(t *testing.T) {
	sample, ok := parseInterface(map[string]string{
		"name": "ether1", "rx-byte": "10", "tx-byte": "20",
		"rx-packet": "0", "tx-packet": "18446744073709551615",
		"rx-error": "-1", "tx-error": "bad",
		"tx-drop":       "18446744073709551616",
		"tx-queue-drop": "100", "rx-fcs-error": "200",
	})
	if !ok || sample.RXPackets == nil || *sample.RXPackets != 0 ||
		sample.TXPackets == nil || *sample.TXPackets != ^uint64(0) {
		t.Fatalf("valid counters not retained: %+v", sample)
	}
	if sample.RXErrors != nil || sample.TXErrors != nil || sample.RXDropped != nil || sample.TXDropped != nil {
		t.Fatalf("missing or malformed counters unexpectedly present: %+v", sample)
	}

	sample, ok = parseInterface(map[string]string{
		"name": "ether1", "rx-byte": "10", "tx-byte": "20",
		"rx-error": "701", "tx-error": "702", "rx-drop": "703", "tx-drop": "704",
	})
	if !ok || sample.RXErrors == nil || *sample.RXErrors != 701 ||
		sample.TXErrors == nil || *sample.TXErrors != 702 ||
		sample.RXDropped == nil || *sample.RXDropped != 703 ||
		sample.TXDropped == nil || *sample.TXDropped != 704 {
		t.Fatalf("valid directional error/drop counters not retained: %+v", sample)
	}
}
