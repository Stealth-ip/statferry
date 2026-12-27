package routeros

import (
	"bufio"
	"bytes"
	"net/netip"
	"slices"
	"testing"

	"statferry/internal/telemetry"
)

func TestLANAssociationReadRequiresExactCurrentEvidence(t *testing.T) {
	const bridge = "lan-bridge"
	prefix := netip.MustParsePrefix("192.0.2.1/24")
	valid := []string{"!re", "=interface=" + bridge, "=actual-interface=" + bridge, "=address=" + prefix.String(), "=disabled=false", "=invalid=false"}
	connected := []activeRoute{{prefix.Masked(), bridge}}
	tests := []struct {
		name   string
		rows   [][]string
		names  int
		state  telemetry.LinkState
		routes []activeRoute
		want   bool
	}{
		{"exact", [][]string{valid}, 1, telemetry.LinkUp, connected, true},
		{"denied", [][]string{{"!trap"}}, 1, telemetry.LinkUp, connected, false},
		{"empty", nil, 1, telemetry.LinkUp, connected, false},
		{"duplicate", [][]string{valid, valid}, 1, telemetry.LinkUp, connected, false},
		{"other interface", [][]string{{"!re", "=interface=other", "=actual-interface=other", "=address=192.0.2.1/24"}}, 1, telemetry.LinkUp, connected, false},
		{"indirect assignment", [][]string{{"!re", "=interface=" + bridge, "=actual-interface=other", "=address=192.0.2.1/24"}}, 1, telemetry.LinkUp, connected, false},
		{"disabled address", [][]string{{"!re", "=interface=" + bridge, "=actual-interface=" + bridge, "=address=192.0.2.1/24", "=disabled=true"}}, 1, telemetry.LinkUp, connected, false},
		{"invalid address", [][]string{{"!re", "=interface=" + bridge, "=actual-interface=" + bridge, "=address=192.0.2.1/24", "=invalid=true"}}, 1, telemetry.LinkUp, connected, false},
		{"nonhost", [][]string{{"!re", "=interface=" + bridge, "=actual-interface=" + bridge, "=address=192.0.2.255/24"}}, 1, telemetry.LinkUp, connected, false},
		{"source missing", [][]string{valid}, 0, telemetry.LinkUp, connected, false},
		{"source ambiguous", [][]string{valid}, 2, telemetry.LinkUp, connected, false},
		{"source down", [][]string{valid}, 1, telemetry.LinkDown, connected, false},
		{"source unknown", [][]string{valid}, 1, telemetry.LinkUnknown, connected, false},
		{"source disabled", [][]string{valid}, 1, telemetry.LinkDisabled, connected, false},
		{"main route unknown", [][]string{valid}, 1, telemetry.LinkUp, nil, false},
		{"via next hop", [][]string{valid}, 1, telemetry.LinkUp, []activeRoute{{prefix.Masked(), "192.0.2.2%" + bridge}}, false},
		{"ambiguous route", [][]string{valid}, 1, telemetry.LinkUp, []activeRoute{{prefix.Masked(), bridge}, {prefix.Masked(), bridge}}, false},
		{"wrong prefix", [][]string{valid}, 1, telemetry.LinkUp, []activeRoute{{netip.MustParsePrefix("192.0.2.0/25"), bridge}}, false},
	}
	for _, tt := range tests {
		t.Run(tt.name, func(t *testing.T) {
			var input, output bytes.Buffer
			for _, row := range tt.rows {
				if err := writeSentence(&input, row...); err != nil {
					t.Fatal(err)
				}
			}
			if err := writeSentence(&input, "!done"); err != nil {
				t.Fatal(err)
			}
			s := session{conn: &output, reader: bufio.NewReader(&input)}
			got := s.readLANAssociation(bridge, []telemetry.Interface{{Name: bridge, LinkState: tt.state}}, map[string]int{bridge: tt.names}, tt.routes)
			if got.Valid() != tt.want || tt.want && (got.Bridge != bridge || got.IPv4 != prefix) {
				t.Fatalf("association=%+v", got)
			}
			if tt.names != 1 || tt.state != telemetry.LinkUp {
				if output.Len() != 0 {
					t.Fatal("queried an unverified bridge")
				}
				return
			}
			words, err := readSentence(bufio.NewReader(&output))
			if err != nil || !slices.Equal(words, []string{"/ip/address/print", "=.proplist=address,interface,actual-interface,disabled,invalid", "?interface=" + bridge}) || output.Len() != 0 {
				t.Fatalf("unexpected command: %v %v", words, err)
			}
		})
	}
}
