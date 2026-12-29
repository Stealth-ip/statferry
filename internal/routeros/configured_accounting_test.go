package routeros

import (
	"bufio"
	"bytes"
	"maps"
	"net/netip"
	"reflect"
	"slices"
	"statferry/internal/config"
	"statferry/internal/telemetry"
	"testing"
	"time"
)

func configuredARPFixture() map[string]string {
	return map[string]string{"address": "192.0.2.10", "mac-address": "02:00:00:00:00:01", "interface": "bridge", "vrf": "main", "status": "permanent", "complete": "true", "disabled": "false", "invalid": "false", "published": "false"}
}
func TestConfiguredARPRequiresExplicitAssignmentFlags(t *testing.T) {
	fields := configuredARPFixture()
	now := time.Now()
	a, ok := arpObservation(fields, now)
	if !ok || a.State != telemetry.ClientConfiguredBinding || !bindingEvidenceMatches(a.State, telemetry.ConntrackConfigured) || bindingEvidenceMatches(a.State, telemetry.ConntrackReachable) {
		t.Fatal("configured evidence treated as reachability")
	}
	for _, tc := range []struct{ key, value string }{{"complete", ""}, {"invalid", ""}, {"disabled", ""}, {"published", ""}, {"complete", "false"}, {"invalid", "true"}, {"disabled", "true"}, {"published", "true"}, {"status", "delay"}, {"status", "probe"}, {"status", "stale"}, {"status", "reachable"}} {
		r := maps.Clone(fields)
		r[tc.key] = tc.value
		a, ok := arpObservation(r, now)
		if ok && a.State == telemetry.ClientConfiguredBinding {
			t.Fatalf("incorrect configured evidence: %s=%s", tc.key, tc.value)
		}
	}
}
func TestConfiguredAccountingPreservesNormalTopologyAndRequiresUniqueFDB(t *testing.T) {
	x := observedInput()
	b := x.bindings[0]
	b.Evidence = telemetry.ConntrackConfigured
	a, ok := arpObservation(configuredARPFixture(), x.at)
	if !ok {
		t.Fatal("fixture parse failed")
	}
	sample := telemetry.Sample{ObservedAt: x.at, LANAssociation: x.scope.LAN, Interfaces: []telemetry.Interface{{Name: "wan", WANLease: x.scope.WANPrefix, LinkState: telemetry.LinkUp}}, WiredClients: []telemetry.WiredClient{{MAC: b.MAC, Interface: b.Interface, VLAN: b.VLAN}}}
	before := slices.Clone(sample.WiredClients)
	enrichWiredIPv4(sample.WiredClients, []telemetry.ClientObservation{a}, nil, config.WiredClients{Bridge: x.scope.LAN.Bridge, UntaggedVLAN: 1})
	if !reflect.DeepEqual(before, sample.WiredClients) {
		t.Fatal("permanent ARP changed normal display IP/FDB")
	}
	got, ok := makeConntrackInput(sample, []telemetry.ClientObservation{a}, nil, "wan", 1)
	if !ok || len(got.bindings) != 1 || got.bindings[0] != b {
		t.Fatal("configured accounting proof missing")
	}
	for _, tc := range []struct {
		name   string
		change func(*telemetry.Sample, *[]telemetry.ClientObservation)
	}{
		{"missing FDB", func(s *telemetry.Sample, _ *[]telemetry.ClientObservation) { s.WiredClients = nil }},
		{"duplicate FDB", func(s *telemetry.Sample, _ *[]telemetry.ClientObservation) {
			s.WiredClients = append(s.WiredClients, s.WiredClients[0])
		}},
		{"wrong VLAN", func(s *telemetry.Sample, _ *[]telemetry.ClientObservation) { s.WiredClients[0].VLAN = 2 }},
		{"inconsistent display IP", func(s *telemetry.Sample, _ *[]telemetry.ClientObservation) {
			s.WiredClients[0].IPv4 = netip.MustParseAddr("192.0.2.11")
		}},
		{"another client's display IP", func(s *telemetry.Sample, _ *[]telemetry.ClientObservation) {
			s.WiredClients = append(s.WiredClients, telemetry.WiredClient{MAC: "02:00:00:00:00:02", Interface: "ether3", VLAN: 1, IPv4: b.IP})
		}},
		{"duplicate ARP", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) { *r = append(*r, (*r)[0]) }},
		{"alias ARP", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) {
			other := (*r)[0]
			other.IP = netip.MustParseAddr("192.0.2.30")
			*r = append(*r, other)
		}},
		{"competing ARP", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) {
			other := (*r)[0]
			other.MAC = "02:00:00:00:00:02"
			*r = append(*r, other)
		}},
		{"stale ARP", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) {
			(*r)[0].ObservedAt = x.at.Add(-time.Second)
		}},
		{"future ARP", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) {
			(*r)[0].ObservedAt = x.at.Add(time.Minute)
		}},
		{"wrong bridge", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) { (*r)[0].Interface = "other" }},
		{"wrong VRF", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) { (*r)[0].VRF = "other" }},
		{"unconfirmed", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) {
			(*r)[0].State = telemetry.ClientUnconfirmed
		}},
		{"DHCP alone", func(_ *telemetry.Sample, r *[]telemetry.ClientObservation) {
			(*r)[0].Source = telemetry.ClientSourceDHCP
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			s := sample
			s.WiredClients = slices.Clone(before)
			r := []telemetry.ClientObservation{a}
			tc.change(&s, &r)
			got, _ := makeConntrackInput(s, r, nil, "wan", 1)
			if len(got.bindings) != 0 {
				t.Fatal("ambiguous configured accounting accepted")
			}
		})
	}
	// Contradictory DHCP can make the display IP blank. Do not treat
	// absence of the enriched address as absence of that conflict.
	for _, lease := range []telemetry.ClientObservation{
		{Source: telemetry.ClientSourceDHCP, State: telemetry.ClientCurrent, MAC: "02:00:00:00:00:02", IP: b.IP},
		{Source: telemetry.ClientSourceDHCP, State: telemetry.ClientCurrent, MAC: b.MAC, IP: netip.MustParseAddr("192.0.2.30")},
	} {
		got, _ := makeConntrackInput(sample, []telemetry.ClientObservation{a}, []telemetry.ClientObservation{lease}, "wan", 1)
		if len(got.bindings) != 0 {
			t.Fatal("conflicting current DHCP lease accepted")
		}
	}
	// A matching ordinary address is compatible, but not needed as an
	// independent display presentation change.
	sample.WiredClients[0].IPv4 = b.IP
	got, ok = makeConntrackInput(sample, []telemetry.ClientObservation{a}, nil, "wan", 1)
	if !ok || len(got.bindings) != 1 || got.bindings[0] != b {
		t.Fatal("same visible IP rejected")
	}
}
func TestConfiguredARPReconfirmationUsesExactExistingCommand(t *testing.T) {
	for _, tc := range []struct {
		name     string
		evidence telemetry.ConntrackBindingEvidence
		change   func(map[string]string)
		extra    bool
		want     bool
	}{
		{"configured", telemetry.ConntrackConfigured, nil, false, true},
		{"type changed to reachable", telemetry.ConntrackConfigured, func(r map[string]string) { r["status"] = "reachable" }, false, false},
		{"dynamic changed to configured", telemetry.ConntrackReachable, nil, false, false},
		{"missing explicit flag", telemetry.ConntrackConfigured, func(r map[string]string) { delete(r, "published") }, false, false},
		{"MAC changed", telemetry.ConntrackConfigured, func(r map[string]string) { r["mac-address"] = "02:00:00:00:00:02" }, false, false},
		{"duplicate row", telemetry.ConntrackConfigured, nil, true, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			x := observedInput()
			x.bindings[0].Evidence = tc.evidence
			v := configuredARPFixture()
			if tc.change != nil {
				tc.change(v)
			}
			words := []string{"!re"}
			for k, v := range v {
				words = append(words, "="+k+"="+v)
			}
			var bytesIn, commands bytes.Buffer
			if e := writeSentence(&bytesIn, words...); e != nil {
				t.Fatal(e)
			}
			if tc.extra {
				if e := writeSentence(&bytesIn, words...); e != nil {
					t.Fatal(e)
				}
			}
			if e := writeSentence(&bytesIn, "!done"); e != nil {
				t.Fatal(e)
			}
			s := session{conn: &commands, reader: bufio.NewReader(&bytesIn)}
			if got := s.confirmConntrackBindings(x.scope, x.bindings); got != tc.want {
				t.Fatalf("confirmation=%v want=%v", got, tc.want)
			}
			r := bufio.NewReader(&commands)
			got, e := readSentence(r)
			want := []string{"/ip/arp/print", "=.proplist=address,mac-address,interface,vrf,status,complete,disabled,invalid,published", "?address=192.0.2.10", "?interface=bridge", "?vrf=main", "?#&&"}
			if e != nil || !slices.Equal(got, want) || r.Buffered() != 0 || commands.Len() != 0 {
				t.Fatal("source query changed")
			}
		})
	}
}
