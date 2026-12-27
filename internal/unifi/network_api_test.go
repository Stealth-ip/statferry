package unifi

import (
	"encoding/json"
	"encoding/pem"
	wire "github.com/jamesbraid/unifi-emu/inform"
	"io"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
	"strings"
	"testing"
	"time"
)

const apiSite = "default"
const apiSiteID = "00000000-0000-0000-0000-000000000001"
const apiNetwork = "00000000-0000-0000-0000-000000000004"
const apiOtherSiteID = "00000000-0000-0000-0000-000000000005"
const apiBase = "/proxy/network/api"
const apiPasswordFixture = "local-only-fixture-password!"
const apiToken = "local-only-fixture-token"

func apiNetworkDetail() map[string]any {
	return map[string]any{"_id": apiNetwork, "site_id": apiSiteID, "enabled": true, "purpose": "corporate", "networkgroup": "LAN", "vlan_enabled": false, "ip_subnet": "192.0.2.1/24"}
}
func apiDevices() []any {
	return []any{
		map[string]any{"mac": "02:00:00:00:00:01", "model": "UXGA6AA", "state": 1, "adopted": true, "disabled": false},
		map[string]any{"mac": "02:00:00:00:00:02", "model": "USWED37", "state": 1, "adopted": true, "disabled": false},
	}
}
func apiPage(rows []any) map[string]any {
	return map[string]any{"meta": map[string]any{"rc": "ok"}, "data": rows}
}
func apiSetup(t *testing.T, handler http.HandlerFunc) (config.ControllerAPI, *NetworkAPI) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	pass := filepath.Join(dir, "password")
	ca := filepath.Join(dir, "ca")
	if err := os.WriteFile(pass, []byte(apiPasswordFixture+"\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}), 0600); err != nil {
		t.Fatal(err)
	}
	s := config.ControllerAPI{Endpoint: server.URL, Username: "reader", PasswordFile: pass, CAFile: ca}
	a, e := OpenNetworkAPI(s)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(a.Close)
	return s, a
}
func assertAPIRead(t *testing.T, r *http.Request) bool {
	t.Helper()
	if r.Method != "GET" || r.Header.Get("Cookie") != "TOKEN="+apiToken || r.Header.Get("X-API-KEY") != "" || r.URL.RawQuery != "" || r.Header.Get("Accept") != "application/json" {
		t.Error("wrong read authentication or path")
		return false
	}
	return true
}
func apiHandler(t *testing.T, w http.ResponseWriter, r *http.Request, flaw string) {
	t.Helper()
	if r.URL.Path == "/api/auth/login" {
		if r.Method != "POST" || r.Header.Get("Cookie") != "" || r.Header.Get("X-API-KEY") != "" || r.Header.Get("Content-Type") != "application/json" {
			t.Error("invalid login request")
			w.WriteHeader(400)
			return
		}
		var body map[string]any
		if json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 3 || body["username"] != "reader" || body["password"] != apiPasswordFixture || body["rememberMe"] != false {
			t.Error("invalid read-only auth payload")
			w.WriteHeader(400)
			return
		}
		if flaw == "login401" {
			w.WriteHeader(401)
			return
		}
		if flaw == "redirect" {
			http.Redirect(w, r, "/do-not-follow", 302)
			return
		}
		if flaw != "no-cookie" {
			http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: apiToken, Secure: true, HttpOnly: true})
		}
		if flaw == "duplicate-cookie" {
			http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: "different-cookie"})
		}
		if flaw == "expired-cookie" {
			http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: apiToken, Expires: time.Now().Add(-time.Hour)})
		}
		http.SetCookie(w, &http.Cookie{Name: "UNRELATED", Value: "do-not-send"})
		_ = json.NewEncoder(w).Encode(map[string]any{})
		return
	}
	if !assertAPIRead(t, r) {
		w.WriteHeader(400)
		return
	}
	if r.URL.Path == "/api/users/self" {
		p := map[string]any{"network.management": []any{"readonly"}}
		row := map[string]any{"role": "custom", "isOwner": false, "isSuperAdmin": false, "permissions": p}
		switch flaw {
		case "admin":
			p["network.management"] = []any{"admin"}
		case "extra-grant":
			p["system.management"] = []any{"readonly"}
		case "owner":
			row["isOwner"] = true
		case "missing-owner":
			delete(row, "isOwner")
		case "superadmin":
			row["isSuperAdmin"] = true
		case "role":
			row["role"] = "owner"
		case "self401":
			w.WriteHeader(401)
			return
		case "changed-cookie":
			http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: "different-cookie"})
		}
		_ = json.NewEncoder(w).Encode(row)
		return
	}
	if flaw == "denied" {
		w.WriteHeader(403)
		return
	}
	if flaw == "unauthorized" {
		w.WriteHeader(401)
		return
	}
	if slices := map[string]bool{"admin": true, "extra-grant": true, "owner": true, "missing-owner": true, "superadmin": true, "role": true}; slices[flaw] {
		t.Error("data access before exact RO role")
		w.WriteHeader(500)
		return
	}
	var body any
	switch r.URL.Path {
	case apiBase + "/self/sites":
		rows := []any{map[string]any{"name": apiSite, "_id": apiSiteID}}
		if flaw == "multi-site" {
			rows = append(rows, map[string]any{"name": "other", "_id": apiOtherSiteID})
		}
		if flaw == "duplicate-site" {
			rows = append(rows, map[string]any{"name": apiSite, "_id": apiOtherSiteID})
		}
		body = apiPage(rows)
	case apiBase + "/s/" + apiSite + "/stat/device-basic":
		rows := apiDevices()
		switch flaw {
		case "offline":
			rows[0].(map[string]any)["state"] = 0
		case "model":
			rows[0].(map[string]any)["model"] = "unknown"
		case "unrelated":
			rows[0].(map[string]any)["mac"] = "02:00:00:00:00:99"
		case "duplicate-mac":
			rows[1].(map[string]any)["mac"] = "02:00:00:00:00:01"
		case "disabled-device":
			rows[0].(map[string]any)["disabled"] = true
		case "unadopted":
			rows[1].(map[string]any)["adopted"] = false
		}
		body = apiPage(rows)
	case apiBase + "/s/" + apiSite + "/rest/networkconf", apiBase + "/s/" + apiSite + "/rest/networkconf/" + apiNetwork:
		row := apiNetworkDetail()
		switch flaw {
		case "mismatch":
			row["ip_subnet"] = "192.0.2.2/24"
		case "additional":
			row["additional_ip_subnets"] = []any{"192.0.2.2/24"}
		case "vlan":
			row["vlan_enabled"] = true
			row["vlan"] = 2
		case "unmanaged":
			row["purpose"] = "guest"
		case "disabled":
			row["enabled"] = false
		case "bad-prefix":
			row["ip_subnet"] = "192.0.2.1/31"
		case "wide-prefix":
			row["ip_subnet"] = "192.0.2.1/7"
		case "switch-gateway":
			row["gateway_type"] = "switch"
		case "missing-group":
			delete(row, "networkgroup")
		case "contradictory-management":
			row["management"] = "SWITCH"
		case "contradictory-default":
			row["is_default"] = false
		case "unknown-type":
			row["network_type"] = "unmanaged"
		case "wrong-site":
			row["site_id"] = apiOtherSiteID
		case "detail-mismatch":
			if strings.HasSuffix(r.URL.Path, "/"+apiNetwork) {
				row["ip_subnet"] = "192.0.2.2/24"
			}
		case "duplicate-json":
			_, _ = w.Write([]byte(`{"data":[],"Data":[]}`))
			return
		case "oversize":
			_, _ = w.Write([]byte(strings.Repeat("x", networkAPIMaxResponse+1)))
			return
		}
		rows := []any{row}
		if flaw == "multiple-networks" {
			rows = append(rows, apiNetworkDetail())
		}
		if flaw == "overlap" {
			other := apiNetworkDetail()
			other["_id"] = "00000000-0000-0000-0000-000000000010"
			other["vlan_enabled"] = true
			other["vlan"] = 2
			rows = append(rows, other)
		}
		body = apiPage(rows)
	default:
		t.Error("unexpected endpoint")
		w.WriteHeader(500)
		return
	}
	if flaw == "bad-meta" {
		body.(map[string]any)["meta"] = map[string]any{"rc": "error"}
	}
	_ = json.NewEncoder(w).Encode(body)
}
func TestNetworkAPICurrentProofAndHints(t *testing.T) {
	flaw := ""
	calls := 0
	logins := 0
	_, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		if r.Method == "POST" {
			logins++
		}
		apiHandler(t, w, r, flaw)
	})
	g, p, s := proofFixtures(time.Now())
	if !a.Verify(t.Context(), g, p, s) || !a.Verified(time.Now(), g, p, s) || calls != 6 || logins != 1 {
		t.Fatalf("initial current proof (%d)", calls)
	}
	scope := a.ScopeEpoch()
	s.ObservedAt = time.Now()
	if !a.Verify(t.Context(), g, p, s) || calls != 10 || logins != 1 || a.ScopeEpoch() != scope {
		t.Fatalf("current role+pair+network reads (%d)", calls)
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
		t.Fatal("changed peer retained proof")
	}
	p.Session.ConfigVersion = "peer"
	if !a.Verify(t.Context(), g, p, s) {
		t.Fatal("proof missing")
	}
	flaw = "unauthorized"
	s.ObservedAt = time.Now()
	if a.Verify(t.Context(), g, p, s) || a.Verified(time.Now(), g, p, s) || a.token != "" {
		t.Fatal("401 retained proof or cookie")
	}
	flaw = ""
	before := calls
	if a.Verify(t.Context(), g, p, s) || calls != before {
		t.Fatal("failed scope hot-looped")
	}
	a.retryAfter = time.Now().Add(-time.Second)
	if !a.Verify(t.Context(), g, p, s) || logins != 2 || a.ScopeEpoch() != scope {
		t.Fatal("reauth did not preserve stable scope")
	}
	a.expires = time.Now().Add(-time.Second)
	if !a.Verify(t.Context(), g, p, s) || logins != 3 {
		t.Fatal("expired cookie reused")
	}
	flaw = "extra-grant"
	if a.Verify(t.Context(), g, p, s) || a.token != "" {
		t.Fatal("elevated role retained session/proof")
	}
}
func TestNetworkAPIFailClosed(t *testing.T) {
	for _, flaw := range []string{"denied", "redirect", "login401", "no-cookie", "duplicate-cookie", "expired-cookie", "admin", "extra-grant", "owner", "missing-owner", "superadmin", "role", "self401", "changed-cookie", "multi-site", "duplicate-site", "offline", "model", "unrelated", "duplicate-mac", "disabled-device", "unadopted", "multiple-networks", "mismatch", "additional", "vlan", "unmanaged", "disabled", "bad-prefix", "wrong-site", "wide-prefix", "switch-gateway", "missing-group", "contradictory-management", "contradictory-default", "unknown-type", "detail-mismatch", "duplicate-json", "oversize", "overlap", "bad-meta"} {
		t.Run(flaw, func(t *testing.T) {
			_, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) { apiHandler(t, w, r, flaw) })
			g, p, s := proofFixtures(time.Now())
			if a.Verify(t.Context(), g, p, s) || a.Verified(time.Now(), g, p, s) || a.token != "" {
				t.Fatal("invalid role/config accepted")
			}
		})
	}
}
func TestNetworkAPIExplicitSitePin(t *testing.T) {
	settings, _ := apiSetup(t, func(w http.ResponseWriter, r *http.Request) { apiHandler(t, w, r, "multi-site") })
	settings.Site = "default"
	a, e := OpenNetworkAPI(settings)
	if e != nil {
		t.Fatal(e)
	}
	defer a.Close()
	g, p, s := proofFixtures(time.Now())
	if !a.Verify(t.Context(), g, p, s) {
		t.Fatal("explicit pinned site failed")
	}
}
func TestNetworkAPIBadTLSAndSource(t *testing.T) {
	settings, a := apiSetup(t, func(w http.ResponseWriter, r *http.Request) { t.Error("untrusted or stale source reached handler") })
	g, p, s := proofFixtures(time.Now())
	settings.CAFile = ""
	bad, e := OpenNetworkAPI(settings)
	if e != nil {
		t.Fatal(e)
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
		if strings.HasSuffix(r.URL.Path, "/networkconf/"+apiNetwork) {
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
		t.Fatal("missing scoped detail")
	}
	a.Withdraw()
	close(release)
	if <-done || a.Verified(time.Now(), g, p, s) {
		t.Fatal("withdrawn proof revived")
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
		if r.URL.Path == apiBase+"/s/"+apiSite+"/stat/device-basic" {
			if !assertAPIRead(t, r) {
				w.WriteHeader(400)
				return
			}
			rows := apiDevices()
			rows[0].(map[string]any)["mac"] = g.MAC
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
	if !c.VerifyNetworkLAN(t.Context(), s) || calls != 6 {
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

func TestVerifiedLegacyNativeSchemaWithoutOptionalRoleAndDHCP(t *testing.T) {
	for _, id := range []string{"0123456789abcdef01234567", "01234567-89ab-cdef-0123-456789abcdef"} {
		if !validLegacyID(id) {
			t.Fatal("known canonical ID rejected")
		}
	}
	for _, id := range []string{"", "../default", "0123456789ABCDEF01234567", "00000000-0000-0000-0000-000000000000", "000000000000000000000000"} {
		if validLegacyID(id) {
			t.Fatal("unsafe ID accepted")
		}
	}
	for _, dhcp := range []any{nil, false, true} {
		row := apiNetworkDetail()
		row["dhcpd_enabled"] = dhcp
		// JSON-normalized shape preserves actual numeric type semantics.
		raw, _ := json.Marshal(row)
		obj, ok := strictObject(string(raw))
		if !ok {
			t.Fatal("fixture")
		}
		if _, ok := legacyPrefix(obj, apiSiteID); !ok {
			t.Fatal("DHCP owner incorrectly required")
		}
		row["gateway_type"] = "default"
		row["management"] = "GATEWAY"
		row["default"] = true
		row["ipv4_enabled"] = true
		raw, _ = json.Marshal(row)
		obj, ok = strictObject(string(raw))
		if !ok {
			t.Fatal("fixture")
		}
		if _, ok = legacyPrefix(obj, apiSiteID); !ok {
			t.Fatal("affirmative optional role rejected")
		}
		obj["switch_device_id"] = "unverified"
		if _, ok = legacyPrefix(obj, apiSiteID); ok {
			t.Fatal("explicit switch role accepted")
		}
	}
}

func TestPostAdoptionDeclaredWAN(t *testing.T) {
	lan := apiNetworkDetail()
	for _, tc := range []struct {
		name   string
		modify func(map[string]any)
		want   bool
	}{
		{"observed", func(map[string]any) {}, true},
		{"explicit WAN", func(w map[string]any) { w["networkgroup"] = "WAN" }, true},
		{"explicit WAN2", func(w map[string]any) { w["networkgroup"] = "WAN2" }, true},
		{"contradictory LAN", func(w map[string]any) { w["networkgroup"] = "LAN" }, false},
		{"unknown group", func(w map[string]any) { w["networkgroup"] = "OTHER" }, false},
		{"missing explicit VLAN state", func(w map[string]any) { delete(w, "vlan_enabled") }, false},
		{"tagged WAN", func(w map[string]any) { w["vlan_enabled"] = true }, false},
		{"WAN group alone", func(w map[string]any) { w["purpose"] = "unknown"; w["networkgroup"] = "WAN" }, false},
		{"overlap", func(w map[string]any) { w["ip_subnet"] = "192.0.2.8/29" }, false},
		{"disjoint", func(w map[string]any) { w["ip_subnet"] = "198.51.100.1/24" }, true},
		{"non-string", func(w map[string]any) { w["ip_subnet"] = true }, false},
		{"null subnet", func(w map[string]any) { w["ip_subnet"] = nil }, false},
		{"malformed subnet", func(w map[string]any) { w["ip_subnet"] = "invalid" }, false},
	} {
		t.Run(tc.name, func(t *testing.T) {
			wan := map[string]any{"_id": "00000000-0000-0000-0000-000000000009", "site_id": apiSiteID, "enabled": true, "purpose": "wan", "vlan_enabled": false}
			tc.modify(wan)
			selected, p, ok := selectLegacyNetwork([]any{lan, wan}, apiSiteID)
			if ok != tc.want || (ok && (selected["_id"] != apiNetwork || p.String() != "192.0.2.1/24")) {
				t.Fatal("post-adoption native LAN proof unexpected")
			}
		})
	}
}
