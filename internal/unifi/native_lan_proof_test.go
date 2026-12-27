package unifi

import (
	"encoding/json"
	"io"
	"net/http"
	"net/netip"
	"strings"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"
	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

const nativeLANConfig = `{"udapi":{"interfaces":[
 {"identification":{"id":"lo","type":"loopback"},"status":{"enabled":true},"addresses":[{"cidr":"127.0.0.1/8"}]},
 {"identification":{"id":"eth4","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}},
 {"identification":{"id":"eth5","type":"ethernet"},"status":{"enabled":true}},
 {"identification":{"id":"br0","type":"bridge"},"status":{"enabled":true,"comment":"LAN"},"addresses":[{"cidr":"192.0.2.1/24"}]},
 {"identification":{"id":"br0.40","type":"vlan"},"status":{"enabled":true},"addresses":[{"cidr":"198.51.100.1/24"}]}
 ]}}`

func TestNativeLANProofStrictParser(t *testing.T) {
	want := netip.MustParsePrefix("192.0.2.1/24")
	for _, tc := range []struct {
		name, raw string
		ok        bool
	}{
		{"exact", nativeLANConfig, true},
		{"WAN DHCP origin only", strings.Replace(nativeLANConfig, `"id":"eth4","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}`, `"id":"eth4","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"},"addresses":[{"origin":"dhcp"}]`, 1), true},
		{"IPv6 unrelated", strings.Replace(nativeLANConfig, `{"cidr":"192.0.2.1/24"}`, `{"cidr":"192.0.2.1/24"},{"cidr":"2001:db8::1/64"}`, 1), true},
		{"duplicate outer", `{"udapi":{},` + nativeLANConfig[1:], false},
		{"duplicate case", strings.Replace(nativeLANConfig, `"id":"br0"`, `"id":"br0","ID":"other"`, 1), false},
		{"duplicate key", strings.Replace(nativeLANConfig, `"enabled":true,"comment":"LAN"`, `"enabled":true,"enabled":false,"comment":"LAN"`, 1), false},
		{"duplicate id", strings.Replace(nativeLANConfig, `"id":"eth5"`, `"id":"br0"`, 1), false},
		{"duplicate IPv4", strings.Replace(nativeLANConfig, `{"cidr":"192.0.2.1/24"}`, `{"cidr":"192.0.2.1/24"},{"cidr":"192.0.2.2/24"}`, 1), false},
		{"wrong type", strings.Replace(nativeLANConfig, `"id":"br0","type":"bridge"`, `"id":"br0","type":"ethernet"`, 1), false},
		{"disabled", strings.Replace(nativeLANConfig, `"enabled":true,"comment":"LAN"`, `"enabled":false,"comment":"LAN"`, 1), false},
		{"missing enabled", strings.Replace(nativeLANConfig, `"enabled":true,"comment":"LAN"`, `"comment":"LAN"`, 1), false},
		{"wrong role", strings.Replace(nativeLANConfig, `"comment":"LAN"`, `"comment":"other"`, 1), false},
		{"other LAN role", strings.Replace(nativeLANConfig, `"id":"br0.40","type":"vlan"},"status":{"enabled":true}`, `"id":"br0.40","type":"vlan"},"status":{"enabled":true,"comment":"LAN"}`, 1), false},
		{"subnet instead of host", strings.Replace(nativeLANConfig, "192.0.2.1/24", "192.0.2.0/24", 1), false},
		{"broadcast", strings.Replace(nativeLANConfig, "192.0.2.1/24", "192.0.2.255/24", 1), false},
		{"overlap", strings.Replace(nativeLANConfig, "198.51.100.1/24", "192.0.2.129/25", 1), false},
		{"non-cidr", strings.Replace(nativeLANConfig, "192.0.2.1/24", "192.0.2.1", 1), false},
		{"empty", "", false},
		{"trailing", nativeLANConfig + "{}", false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			got, ok := parseNativeLANPrefix(tc.raw)
			if ok != tc.ok || ok && got != want {
				t.Fatalf("wrong prefix or validity: %v %v", got, ok)
			}
		})
	}
}

func proofFixtures(now time.Time) (identity.Record, identity.Record, telemetry.Snapshot) {
	gateway := identity.Record{Model: identity.Model, MAC: "02:00:00:00:00:01", InformURL: controller, Session: identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "known"}}
	peer := identity.Record{Model: identity.CompanionModel, MAC: "02:00:00:00:00:02", InformURL: controller, Session: identity.Session{Adopted: true, Key: otherKey, Mode: identity.GCM, ConfigVersion: "peer"}}
	snapshot := telemetry.Snapshot{Freshness: telemetry.Fresh, ObservedAt: now, LANAssociation: telemetry.LANAssociation{Bridge: "source-bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")}}
	return gateway, peer, snapshot
}
func proofReply(t *testing.T, version, cfg string) []byte {
	t.Helper()
	raw, err := json.Marshal(map[string]any{"_type": "setparam", "cfgversion": version, "system_cfg": cfg})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func proofFrame(n byte) []byte { frame := make([]byte, headerLen); frame[16] = n; return frame }

func TestNativeLANProofRetentionAndInvalidation(t *testing.T) {
	now := time.Now()
	g, p, s := proofFixtures(now)
	proof := newNativeLANProof(5 * time.Second)
	set := proofReply(t, "known", nativeLANConfig)
	proof.accept(now, g, g, p, s, []byte(`{"_type":"noop","cfgversion":"known"}`), proofFrame(1), true)
	if proof.valid(now, g, p, s) {
		t.Fatal("noop created proof")
	}
	proof.accept(now, g, g, p, s, set, proofFrame(2), true)
	if !proof.valid(now, g, p, s) {
		t.Fatal("accepted GCM proof missing")
	}
	proof.suspend()
	if proof.valid(now, g, p, s) {
		t.Fatal("suspended proof remained active")
	}
	proof.accept(now, g, g, p, s, []byte(`{"_type":"noop"}`), proofFrame(3), true)
	if proof.valid(now, g, p, s) {
		t.Fatal("unknown-version noop renewed suspended proof")
	}
	proof.accept(now, g, g, p, s, []byte(`{"_type":"noop","cfgversion":"known"}`), proofFrame(4), true)
	if !proof.valid(now, g, p, s) {
		t.Fatal("same-version authenticated fresh nonce did not renew")
	}
	if proof.valid(now.Add(16*time.Second), g, p, s) {
		t.Fatal("proof did not expire")
	}
	s.ObservedAt = now.Add(16 * time.Second)
	proof.accept(now.Add(16*time.Second), g, g, p, s, []byte(`{"_type":"noop","cfgversion":"known"}`), proofFrame(5), true)
	if !proof.valid(now.Add(16*time.Second), g, p, s) {
		t.Fatal("same-version revalidation failed")
	}
	proof.accept(now.Add(16*time.Second), g, g, p, s, []byte(`{"_type":"noop","cfgversion":"known"}`), proofFrame(5), true)
	if proof.valid(now.Add(16*time.Second), g, p, s) {
		t.Fatal("replayed nonce renewed proof")
	}
	s.ObservedAt = now
	proof.accept(now, g, g, p, s, set, proofFrame(6), true)
	proof.accept(now, g, g, p, s, []byte(`{"_type":"setparam","cfgversion":"known"}`), proofFrame(7), true)
	if proof.valid(now, g, p, s) {
		t.Fatal("missing native config retained proof")
	}
	proof.accept(now, g, g, p, s, set, proofFrame(8), true)
	conflict := s
	conflict.LANAssociation.IPv4 = netip.MustParsePrefix("192.0.2.2/24")
	if proof.valid(now, g, p, conflict) {
		t.Fatal("changed source prefix allowed")
	}
	proof.accept(now, g, g, p, s, []byte(`{"_type":"noop","cfgversion":"known"}`), proofFrame(11), true)
	if proof.valid(now, g, p, s) {
		t.Fatal("contradictory source returned and noop resurrected proof")
	}
	proof.accept(now, g, g, p, conflict, proofReply(t, "known", strings.Replace(nativeLANConfig, "192.0.2.1/24", "192.0.2.2/24", 1)), proofFrame(9), true)
	if proof.valid(now, g, p, conflict) {
		t.Fatal("same-version contradiction accepted after invalidation")
	}
	newGateway := g
	newGateway.Session.ConfigVersion = "later"
	proof.accept(now, g, newGateway, p, conflict, proofReply(t, "later", strings.Replace(nativeLANConfig, "192.0.2.1/24", "192.0.2.2/24", 1)), proofFrame(10), true)
	if !proof.valid(now, newGateway, p, conflict) {
		t.Fatal("new accepted version did not replace proof")
	}
}

func TestNativeLANProofRejectsPriorSessionAndAmbiguousReply(t *testing.T) {
	now := time.Now()
	for _, tc := range []struct {
		name   string
		modify func(*identity.Record, *identity.Record, *telemetry.Snapshot)
		reply  []byte
		gcm    bool
	}{
		{"pre-adopt", func(g, p *identity.Record, s *telemetry.Snapshot) { g.Session.Adopted = false }, proofReply(t, "known", nativeLANConfig), true},
		{"CBC", func(g, p *identity.Record, s *telemetry.Snapshot) { g.Session.Mode = identity.CBC }, proofReply(t, "known", nativeLANConfig), false},
		{"peer unadopted", func(g, p *identity.Record, s *telemetry.Snapshot) { p.Session.Adopted = false }, proofReply(t, "known", nativeLANConfig), true},
		{"different endpoint", func(g, p *identity.Record, s *telemetry.Snapshot) { p.InformURL = "http://192.0.2.11:8080/inform" }, proofReply(t, "known", nativeLANConfig), true},
		{"stale source", func(g, p *identity.Record, s *telemetry.Snapshot) { s.Freshness = telemetry.Stale }, proofReply(t, "known", nativeLANConfig), true},
		{"mismatch", func(g, p *identity.Record, s *telemetry.Snapshot) {
			s.LANAssociation.IPv4 = netip.MustParsePrefix("192.0.2.2/24")
		}, proofReply(t, "known", nativeLANConfig), true},
		{"ambiguous version", func(g, p *identity.Record, s *telemetry.Snapshot) {}, []byte(`{"_type":"setparam","cfgversion":"known","mgmt_cfg":"cfgversion=other","system_cfg":""}`), true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			g, p, s := proofFixtures(now)
			tc.modify(&g, &p, &s)
			proof := newNativeLANProof(5 * time.Second)
			proof.accept(now, g, g, p, s, tc.reply, proofFrame(1), tc.gcm)
			if proof.valid(now, g, p, s) {
				t.Fatal("ambiguous or untrusted proof accepted")
			}
		})
	}
}

func TestNativeLANProofRequiresAcceptedAuthenticatedExchange(t *testing.T) {
	_, state := openTestState(t)
	defer state.Close()
	if err := state.SaveSession(identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "old", VirtualWANSlot: 5}); err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	_, peer, snapshot := proofFixtures(now)
	tracker, _ := telemetry.NewTracker(time.Minute)
	tracker.Observe(telemetry.Sample{ObservedAt: now, LANAssociation: snapshot.LANAssociation, Interfaces: []telemetry.Interface{{Name: "wan", WANMedia: telemetry.PortMediaSFPPlus, LinkState: telemetry.LinkUp}}})
	c := NewWithTelemetry(state, []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}, tracker.Snapshot)
	c.ConfigureVirtualWAN(true)
	c.logicalPeer = func(identity.Record) string { return peer.MAC }
	c.nativePeer = func(identity.Record) (identity.Record, bool) { return peer, true }
	c.ConfigureNativeLANProof(5 * time.Second)
	set := proofReply(t, "known", nativeLANConfig)
	reply := func(status int, body []byte, gcm bool) {
		c.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			frame, e := io.ReadAll(req.Body)
			if e != nil {
				t.Fatal(e)
			}
			pkt, e := wire.Decode(frame, adoptedKey)
			if e != nil {
				t.Fatal(e)
			}
			if body == nil {
				return response(status, nil), nil
			}
			return response(status, makeReply(t, pkt.MAC, adoptedKey, gcm, string(body))), nil
		})
	}
	reply(http.StatusOK, set, true)
	if err := c.exchange(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if state.Current().Session.ConfigVersion != "known" || !c.NativeLANVerified(time.Now(), tracker.Snapshot(time.Now())) {
		t.Fatal("accepted persisted proof missing")
	}
	reply(http.StatusNoContent, nil, true)
	if err := c.exchange(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if c.NativeLANVerified(time.Now(), tracker.Snapshot(time.Now())) {
		t.Fatal("204 renewed proof")
	}
	reply(http.StatusOK, []byte(`{"_type":"noop","cfgversion":"known"}`), true)
	if err := c.exchange(t.Context(), now); err != nil {
		t.Fatal(err)
	}
	if !c.NativeLANVerified(time.Now(), tracker.Snapshot(time.Now())) {
		t.Fatal("same-version authenticated noop did not renew suspended proof")
	}
	peer.Session.Key = adoptedKey
	if c.NativeLANVerified(time.Now(), tracker.Snapshot(time.Now())) {
		t.Fatal("peer key change retained proof")
	}
}

func TestNativeLANProofRejectsDelayedSourceEvenIfMarkedFresh(t *testing.T) {
	now := time.Now()
	g, p, s := proofFixtures(now)
	proof := newNativeLANProof(5 * time.Second)
	proof.accept(now, g, g, p, s, proofReply(t, "known", nativeLANConfig), proofFrame(1), true)
	if !proof.valid(now, g, p, s) {
		t.Fatal("first proof missing")
	}
	later := now.Add(6 * time.Second)
	if proof.valid(later, g, p, s) {
		t.Fatal("delayed source remained valid")
	}
	s.ObservedAt = later
	if proof.valid(later, g, p, s) {
		t.Fatal("fresh source alone renewed suspended proof")
	}
	proof.accept(later, g, g, p, s, []byte(`{"_type":"noop","cfgversion":"known"}`), proofFrame(2), true)
	if !proof.valid(later, g, p, s) {
		t.Fatal("fresh source and fresh same-version authentication did not renew")
	}
	s.ObservedAt = later.Add(time.Minute)
	if proof.valid(later, g, p, s) {
		t.Fatal("future source accepted")
	}
}
