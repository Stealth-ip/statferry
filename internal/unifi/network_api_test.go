package unifi

import (
	"encoding/json"
	"encoding/pem"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"
	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

const apiSite = "00000000-0000-0000-0000-000000000001"
const apiGateway = "00000000-0000-0000-0000-000000000002"
const apiPeer = "00000000-0000-0000-0000-000000000003"
const apiNetwork = "00000000-0000-0000-0000-000000000004"
const apiOtherSite = "00000000-0000-0000-0000-000000000005"
const apiBase = "/proxy/network/integration"
const apiKeyFixture = "local-only-test-key"

func apiDefault() map[string]any {
	return map[string]any{"id": apiNetwork, "default": true, "enabled": true, "management": "GATEWAY", "vlanId": 1}
}
func apiNetworkDetail() map[string]any {
	r := apiDefault()
	r["ipv4Configuration"] = map[string]any{"hostIpAddress": "192.0.2.1", "prefixLength": 24, "autoScaleEnabled": false}
	return r
}
func apiDevices() []any {
	return []any{
		map[string]any{"id": apiGateway, "macAddress": "02:00:00:00:00:01", "model": "UXGA6AA", "state": "ONLINE", "supported": true},
		map[string]any{"id": apiPeer, "macAddress": "02:00:00:00:00:02", "model": "USWED37", "state": "ONLINE", "supported": true},
	}
}
func apiPage(rows []any) map[string]any {
	return map[string]any{"offset": 0, "limit": 25, "count": len(rows), "totalCount": len(rows), "data": rows}
}
func apiSetup(t *testing.T, handler http.HandlerFunc) (config.ControllerAPI, *NetworkAPI) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	key := filepath.Join(dir, "key")
	ca := filepath.Join(dir, "ca")
	if err := os.WriteFile(key, []byte(apiKeyFixture+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	s := config.ControllerAPI{Endpoint: server.URL + apiBase, KeyFile: key, CAFile: ca}
	a, e := OpenNetworkAPI(s)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Close)
	return s, a
}

func apiHandler(t *testing.T, w http.ResponseWriter, r *http.Request, flaw string) {
	t.Helper()
	if r.Method != "GET" || r.Header.Get("X-API-KEY") != apiKeyFixture || r.Header.Get("Accept") != "application/json" {
		t.Error("wrong read method or authentication")
		w.WriteHeader(400)
		return
	}
	if flaw == "denied" {
		w.WriteHeader(403)
		return
	}
	if flaw == "redirect" {
		http.Redirect(w, r, "/do-not-follow", 302)
		return
	}
	var body any
	switch r.URL.Path {
	case apiBase + "/v1/sites":
		body = apiPage([]any{map[string]any{"id": apiSite}})
		if flaw == "split" || flaw == "duplicate-pair" {
			body = apiPage([]any{map[string]any{"id": apiSite}, map[string]any{"id": apiOtherSite}})
		}
	case apiBase + "/v1/sites/" + apiSite + "/devices", apiBase + "/v1/sites/" + apiOtherSite + "/devices":
		if r.URL.Query().Get("filter") != "macAddress.in('02:00:00:00:00:01','02:00:00:00:00:02')" {
			t.Error("device filter missing")
		}
		rows := apiDevices()
		if flaw == "split" {
			if strings.Contains(r.URL.Path, apiOtherSite) {
				rows = rows[1:]
			} else {
				rows = rows[:1]
			}
		}
		if flaw == "offline" {
			rows[0].(map[string]any)["state"] = "OFFLINE"
		}
		if flaw == "model" {
			rows[0].(map[string]any)["model"] = "unknown"
		}
		if flaw == "unrelated" {
			rows[0].(map[string]any)["macAddress"] = "02:00:00:00:00:99"
		}
		if flaw == "duplicate-id" {
			rows[1].(map[string]any)["id"] = apiGateway
		}
		body = apiPage(rows)
	case apiBase + "/v1/sites/" + apiSite + "/networks":
		if r.URL.Query().Get("filter") != "vlanId.eq(1)" {
			t.Error("network filter missing")
		}
		rows := []any{apiDefault()}
		if flaw == "multiple-networks" {
			rows = append(rows, apiDefault())
		}
		body = apiPage(rows)
	case apiBase + "/v1/sites/" + apiSite + "/networks/" + apiNetwork:
		if r.URL.RawQuery != "" {
			t.Error("unexpected detail query")
		}
		row := apiNetworkDetail()
		ip := row["ipv4Configuration"].(map[string]any)
		switch flaw {
		case "mismatch":
			ip["hostIpAddress"] = "192.0.2.2"
		case "autoscale":
			ip["autoScaleEnabled"] = true
		case "additional":
			ip["additionalHostIpSubnets"] = []any{"192.0.2.2/24"}
		case "vlan":
			row["vlanId"] = 2
		case "not-default":
			row["default"] = false
		case "unmanaged":
			row["management"] = "UNMANAGED"
		case "disabled":
			row["enabled"] = false
		case "bad-prefix":
			ip["prefixLength"] = 31
		case "duplicate-json":
			ioBody := `{"id":"` + apiNetwork + `","ID":"x"}`
			_, _ = w.Write([]byte(ioBody))
			return
		case "oversize":
			_, _ = w.Write([]byte(strings.Repeat("x", networkAPIMaxResponse+1)))
			return
		}
		body = row
	default:
		t.Error("unexpected endpoint")
		w.WriteHeader(500)
		return
	}
	if pg, ok := body.(map[string]any); ok && strings.HasSuffix(r.URL.Path, "/sites") || ok && strings.HasSuffix(r.URL.Path, "/devices") || ok && strings.HasSuffix(r.URL.Path, "/networks") {
		if r.URL.Query().Get("offset") != "0" || r.URL.Query().Get("limit") != "25" {
			t.Error("missing pagination shape")
		}
		if flaw == "partial" {
			pg["totalCount"] = 100
		}
	}
	_ = json.NewEncoder(w).Encode(body)
}

func TestNetworkAPICurrentProofAndHints(t *testing.T) {
	flaw := ""
	calls := 0
	_, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) { calls++; apiHandler(t, w, r, flaw) })
	g, p, s := proofFixtures(time.Now())
	if !a.Verify(t.Context(), g, p, s) || !a.Verified(time.Now(), g, p, s) || calls != 4 {
		t.Fatalf("discovery proof or calls (%d)", calls)
	}
	s.ObservedAt = time.Now()
	if !a.Verify(t.Context(), g, p, s) || calls != 6 {
		t.Fatalf("current proof must replay only exact two GETs (%d)", calls)
	}
	if a.Verified(time.Now().Add(6*time.Second), g, p, s) {
		t.Fatal("stale proof")
	}
	s.ObservedAt = time.Now()
	if !a.Verify(t.Context(), g, p, s) {
		t.Fatal("fresh proof missing")
	}
	p.Session.ConfigVersion = "changed"
	if a.Verified(time.Now(), g, p, s) {
		t.Fatal("changed peer session retained proof")
	}
	p.Session.ConfigVersion = "peer"
	if !a.Verify(t.Context(), g, p, s) {
		t.Fatal("proof missing")
	}
	flaw = "mismatch"
	s.ObservedAt = time.Now()
	if a.Verify(t.Context(), g, p, s) || a.Verified(time.Now(), g, p, s) {
		t.Fatal("native mismatch retained old proof")
	}
	flaw = ""
	before := calls
	if a.Verify(t.Context(), g, p, s) || calls != before {
		t.Fatal("failed scope hot-looped discovery")
	}
}
func TestNetworkAPIFailClosed(t *testing.T) {
	for _, flaw := range []string{"denied", "redirect", "split", "duplicate-pair", "offline", "model", "unrelated", "duplicate-id", "multiple-networks", "mismatch", "autoscale", "additional", "vlan", "not-default", "unmanaged", "disabled", "bad-prefix", "duplicate-json", "oversize", "partial"} {
		t.Run(flaw, func(t *testing.T) {
			_, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) { apiHandler(t, w, r, flaw) })
			g, p, s := proofFixtures(time.Now())
			if a.Verify(t.Context(), g, p, s) || a.Verified(time.Now(), g, p, s) {
				t.Fatal("invalid API evidence accepted")
			}
		})
	}
}
func TestNetworkAPIBadTLSAndSource(t *testing.T) {
	settings, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted or stale source reached handler") })
	g, p, s := proofFixtures(time.Now())
	settings.CAFile = ""
	bad, err := OpenNetworkAPI(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer bad.Close()
	if bad.Verify(t.Context(), g, p, s) {
		t.Fatal("untrusted cert accepted")
	}
	s.ObservedAt = time.Now().Add(-6 * time.Second)
	if a.Verify(t.Context(), g, p, s) {
		t.Fatal("stale source accepted")
	}
	s.ObservedAt = time.Now()
	s.LANAssociation.IPv4 = netip.MustParsePrefix("192.0.2.0/24")
	if a.Verify(t.Context(), g, p, s) {
		t.Fatal("invalid host prefix accepted")
	}
}

func TestNetworkAPIWithdrawalDuringRead(t *testing.T) {
	entered, release := make(chan struct{}), make(chan struct{})
	_, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/networks/"+apiNetwork) {
			close(entered)
			<-release
		}
		apiHandler(t, w, r, "")
	})
	g, p, s := proofFixtures(time.Now())
	done := make(chan bool, 1)
	go func() { done <- a.Verify(t.Context(), g, p, s) }()
	select {
	case <-entered:
	case <-time.After(time.Second):
		t.Fatal("missing scoped detail read")
	}
	a.Withdraw()
	close(release)
	if <-done || a.Verified(time.Now(), g, p, s) {
		t.Fatal("in-flight proof revived after withdrawal")
	}
}

func TestAPISessionLivenessDoesNotProveLAN(t *testing.T) {
	now := time.Now()
	g, p, _ := proofFixtures(now)
	l := newAPISessionLiveness(5 * time.Second)
	if l.valid(now, g, p) {
		t.Fatal("no accepted reply")
	}
	noop := []byte(`{"_type":"noop"}`)
	if !l.accept(now, g, g, p, noop, proofFrame(5), true) || !l.valid(now, g, p) {
		t.Fatal("authenticated liveness missing")
	}
	if l.valid(now.Add(16*time.Second), g, p) {
		t.Fatal("stale liveness")
	}
	if l.accept(now, g, g, p, noop, proofFrame(5), true) || l.valid(now, g, p) {
		t.Fatal("replay renewed liveness")
	}
	if l.accept(now, g, g, p, noop, proofFrame(6), false) || l.valid(now, g, p) {
		t.Fatal("CBC renewed liveness")
	}
	if l.accept(now, g, g, p, []byte(`{"_type":"noop","cfgversion":"other"}`), proofFrame(7), true) || l.valid(now, g, p) {
		t.Fatal("wrong version renewed liveness")
	}
	if !l.accept(now, g, g, p, noop, proofFrame(8), true) {
		t.Fatal("fresh authenticated liveness unavailable")
	}
	l.suspend()
	if l.valid(now, g, p) {
		t.Fatal("disconnect retained liveness")
	}
	if !l.accept(now, g, g, p, noop, proofFrame(9), true) {
		t.Fatal("fresh authenticated liveness unavailable")
	}
	p.Session.ConfigVersion = "changed"
	if l.valid(now, g, p) {
		t.Fatal("peer config change retained liveness")
	}
}

func TestNetworkAPIRejectsChangedBridge(t *testing.T) {
	_, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) { apiHandler(t, w, r, "") })
	g, p, s := proofFixtures(time.Now())
	if !a.Verify(t.Context(), g, p, s) {
		t.Fatal("proof missing")
	}
	s.LANAssociation.Bridge = "different-bridge"
	if a.Verified(time.Now(), g, p, s) {
		t.Fatal("identical prefix on another source bridge retained proof")
	}
}

func TestNetworkAPIRequiresAcceptedGCMAndCurrentSourceGeneration(t *testing.T) {
	_, state := openTestState(t)
	if err := state.SaveSession(identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "known"}); err != nil {
		t.Fatal(err)
	}
	g := state.Current()
	_, p, s := proofFixtures(time.Now())
	calls := 0
	_, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.URL.Path == apiBase+"/v1/sites/"+apiSite+"/devices" {
			if r.URL.Query().Get("filter") != "macAddress.in('"+g.MAC+"','"+p.MAC+"')" {
				t.Error("scope mismatch")
			}
			rows := apiDevices()
			rows[0].(map[string]any)["macAddress"] = g.MAC
			_ = json.NewEncoder(w).Encode(apiPage(rows))
			return
		}
		apiHandler(t, w, r, "")
	})
	tracker, _ := telemetry.NewTracker(time.Minute)
	observe := func() {
		tracker.Observe(telemetry.Sample{ObservedAt: time.Now(), LANAssociation: s.LANAssociation})
		s = tracker.Snapshot(time.Now())
	}
	observe()
	c := NewWithTelemetry(state, []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}, tracker.Snapshot)
	c.logicalPeer = func(identity.Record) string { return p.MAC }
	c.nativePeer = func(identity.Record) (identity.Record, bool) { return p, true }
	if err := c.ConfigureNetworkLANProof(a, 5*time.Second); err != nil {
		t.Fatal(err)
	}
	reply := func(status int, body string) {
		c.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			raw, e := io.ReadAll(req.Body)
			if e != nil {
				t.Fatal(e)
			}
			pkt, e := wire.Decode(raw, adoptedKey)
			if e != nil {
				t.Fatal(e)
			}
			if body == "" {
				return response(status, nil), nil
			}
			return response(status, makeReply(t, pkt.MAC, adoptedKey, true, body)), nil
		})
	}
	if c.VerifyNetworkLAN(t.Context(), s) || calls != 0 {
		t.Fatal("API accessed before accepted authentication")
	}
	reply(http.StatusOK, `{"_type":"noop"}`)
	if err := c.exchange(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if c.NetworkLANVerified(time.Now(), s) {
		t.Fatal("noop became LAN proof")
	}
	if !c.VerifyNetworkLAN(t.Context(), s) || calls != 4 {
		t.Fatal("fresh independent proof missing")
	}
	previous := s
	observe()
	if c.NetworkLANVerified(time.Now(), previous) {
		t.Fatal("old source generation remained authorized")
	}
	if !c.VerifyNetworkLAN(t.Context(), s) {
		t.Fatal("fresh generation proof missing")
	}
	reply(http.StatusNoContent, "")
	if err := c.exchange(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if c.NetworkLANVerified(time.Now(), s) {
		t.Fatal("no-content reply retained proof")
	}
	reply(http.StatusOK, `{"_type":"noop"}`)
	if err := c.exchange(t.Context(), time.Now()); err != nil {
		t.Fatal(err)
	}
	if c.NetworkLANVerified(time.Now(), s) {
		t.Fatal("noop restored withdrawn independent API proof")
	}
	if !c.VerifyNetworkLAN(t.Context(), s) {
		t.Fatal("fresh independent revalidation missing")
	}
}
