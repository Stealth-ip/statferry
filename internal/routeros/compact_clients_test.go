package routeros

import "testing"

func TestCompactBridgeEvidenceDoesNotUseLegacyRoutedARPClientFallback(t *testing.T) {
	mapping := &AutoMapping{}
	mapping.switchSlots[1] = "lan"
	c := &Collector{switchOnly: true, autoMapping: mapping}
	physical := map[string]bool{"lan": true}
	names := map[string]int{"lan": 1}
	if !c.routedLAN(nil, physical, names, nil)["lan"] {
		t.Fatal("fixture does not exercise legacy routed client fallback")
	}
	c.UseBridgeClientEvidenceOnly()
	if got := c.routedLAN(nil, physical, names, nil); len(got) != 0 {
		t.Fatal("compact client evidence includes ARP-only routed candidates")
	}
}
