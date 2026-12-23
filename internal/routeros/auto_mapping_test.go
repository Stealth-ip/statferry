package routeros

import (
	"bufio"
	"bytes"
	"net/netip"
	"reflect"
	"testing"

	"statferry/internal/config"
)

func TestResolveAutoMappingRequiresUnambiguousEvidence(t *testing.T) {
	wan := PhysicalPort{Name: "provider", DefaultName: "sfp-sfpplus1"}
	lan := PhysicalPort{Name: "renamed-lan", DefaultName: "ether2"}
	lan2 := PhysicalPort{Name: "another-lan", DefaultName: "ether3"}
	ports := []PhysicalPort{wan, lan, lan2}
	names := map[string]int{"provider": 1, "renamed-lan": 1, "another-lan": 1, "lan-br": 1, "other-br": 1, "wan-vlan": 1, "wan-ppp": 1}
	prefix := netip.MustParsePrefix("0.0.0.0/0")
	direct := []activeRoute{{prefix, "192.0.2.1%provider"}}
	member := []string{"!re", "=bridge=lan-br", "=interface=renamed-lan"}
	otherMember := []string{"!re", "=bridge=other-br", "=interface=another-lan"}
	bridge := []string{"!re", "=name=lan-br", "=disabled=false"}
	done := []string{"!done"}
	type testcase struct {
		name     string
		board    string
		ports    []PhysicalPort
		routes   []activeRoute
		override string
		replies  [][]string
		want     string
	}
	cases := []testcase{
		{name: "direct", routes: direct, replies: [][]string{member, done, bridge, done}, want: "provider"},
		{name: "unrelated dangling invalid membership", routes: direct, replies: [][]string{member, {"!re", "=bridge=*13", "=interface=*12", "=invalid=true"}, done, bridge, done}, want: "provider"},
		{name: "invalid row with WAN overlap", routes: direct, replies: [][]string{member, {"!re", "=bridge=*13", "=interface=provider", "=invalid=true"}, done}},
		{name: "explicit bridge override", routes: direct, override: "lan-br", replies: [][]string{member, otherMember, done, bridge, done}, want: "provider"},
		{name: "logical port in selected bridge", routes: direct, replies: [][]string{member, {"!re", "=bridge=lan-br", "=interface=wan-vlan"}, done, bridge, done}},
		{name: "multiple bridges", routes: direct, replies: [][]string{member, otherMember, done}},
		{name: "bridge override not present", routes: direct, override: "other-br", replies: [][]string{member, done}},
		{name: "disabled membership", routes: direct, replies: [][]string{{"!re", "=bridge=lan-br", "=interface=renamed-lan", "=disabled=true"}, done}},
		{name: "duplicate membership", routes: direct, replies: [][]string{member, member, done}},
		{name: "bridged WAN", routes: direct, replies: [][]string{member, {"!re", "=bridge=lan-br", "=interface=provider"}, done}},
		{name: "bridge not confirmed", routes: direct, replies: [][]string{member, done, done}},
		{name: "duplicate bridge", routes: direct, replies: [][]string{member, done, bridge, bridge, done}},
		{name: "ambiguous physical member", ports: []PhysicalPort{wan, {Name: "renamed-lan", DefaultName: "ether2", IdentityAmbiguous: true}}, routes: direct, replies: [][]string{member, done}},
		{name: "no route"},
		{name: "two routes", routes: []activeRoute{{prefix, "192.0.2.1%provider"}, {prefix, "192.0.2.2%another-lan"}}},
		{name: "ECMP", routes: []activeRoute{{prefix, "192.0.2.1%provider,192.0.2.2%another-lan"}}},
		{name: "unknown board", board: "CHR", routes: direct},
		{name: "PPPoE and VLAN", routes: []activeRoute{{prefix, "wan-ppp"}}, replies: [][]string{
			{"!re", "=name=wan-vlan", "=interface=provider"}, done,
			{"!re", "=name=wan-ppp", "=interface=wan-vlan"}, done,
			member, done, bridge, done,
		}, want: "wan-ppp"},
		{name: "disabled logical parent", routes: []activeRoute{{prefix, "wan-ppp"}}, replies: [][]string{
			{"!re", "=name=wan-vlan", "=interface=provider", "=disabled=true"}, done,
			{"!re", "=name=wan-ppp", "=interface=wan-vlan"}, done,
		}},
		{name: "parent cycle", routes: []activeRoute{{prefix, "wan-ppp"}}, replies: [][]string{
			{"!re", "=name=wan-vlan", "=interface=wan-ppp"}, done,
			{"!re", "=name=wan-ppp", "=interface=wan-vlan"}, done,
		}},
		{name: "malformed parent", routes: []activeRoute{{prefix, "wan-ppp"}}, replies: [][]string{
			{"!re", "=name=wan-vlan", "=interface=provider", "=interface=another-lan"}, done,
		}},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			board := tc.board
			if board == "" {
				board = "RB5009UG+S+IN"
			}
			inventory := tc.ports
			if inventory == nil {
				inventory = ports
			}
			var input, output bytes.Buffer
			for _, reply := range tc.replies {
				if err := writeSentence(&input, reply...); err != nil {
					t.Fatal(err)
				}
			}
			s := session{conn: &output, reader: bufio.NewReader(&input)}
			mapping, members, ok := s.resolveAutoMapping(board, names, inventory, tc.routes, tc.override)
			if ok != (tc.want != "") {
				t.Fatalf("mapping accepted = %v, want %v", ok, tc.want != "")
			}
			if !ok {
				return
			}
			if mapping.Bridge() != "lan-br" || members["renamed-lan"] != 1 || !mapping.wanPath["provider"] {
				t.Fatal("missing physical bridge or WAN-underlay evidence")
			}
			wantGateway := []config.Port{{Slot: 5, Role: "wan", CounterSource: tc.want}, {Slot: 1, Role: "lan", CounterSource: "lan-br"}}
			if !reflect.DeepEqual(mapping.Ports(false), wantGateway) || !reflect.DeepEqual(mapping.Ports(true), wantGateway[:1]) {
				t.Fatalf("wrong gateway/companion maps: %v", mapping.Ports(false))
			}
			if err := mapping.ValidateCompanion([]config.LANPort{{Slot: 1, CounterSource: "provider"}}); err == nil {
				t.Fatal("explicit companion source conflicts with WAN underlay")
			}
			if err := mapping.ValidateCompanion([]config.LANPort{{Slot: 1, CounterSource: "lan-br"}}); err == nil {
				t.Fatal("allowed bridge aggregate in companion alongside physical counters")
			}
			if err := mapping.ValidateCompanion([]config.LANPort{{Slot: 1, CounterSource: "renamed-lan"}, {Slot: 2, CounterSource: "ether2"}}); err == nil {
				t.Fatal("allowed one source through two aliases")
			}
			if err := mapping.ValidateCompanion([]config.LANPort{{Slot: 2, CounterSource: "renamed-lan"}}); err != nil {
				t.Fatalf("valid explicit companion override rejected: %v", err)
			}
		})
	}
}

func TestDiscoveryRoutesRejectsMalformedOrContradictoryReply(t *testing.T) {
	for _, row := range [][]string{
		{"!re", "=dst-address=bad", "=active=true", "=routing-table=main"},
		{"!re", "=dst-address=0.0.0.0/0", "=active=false", "=routing-table=main"},
		{"!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=other"},
		{"!re", "=dst-address=0.0.0.0/0", "=dst-address=192.0.2.0/24", "=active=true", "=routing-table=main"},
	} {
		var input, output bytes.Buffer
		for _, reply := range [][]string{{"!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw=192.0.2.1%provider"}, row, {"!done"}} {
			if err := writeSentence(&input, reply...); err != nil {
				t.Fatal(err)
			}
		}
		s := session{conn: &output, reader: bufio.NewReader(&input)}
		if s.discoveryRoutes() != nil {
			t.Fatal("incomplete routing evidence accepted")
		}
	}
}
