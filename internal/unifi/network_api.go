package unifi

// The optional local UniFi OS session client uses exactly one authentication
// POST and bounded site-scoped legacy GETs. It refuses an account unless the
// authenticated self response proves precisely Network View Only.

import (
	"bytes"
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"reflect"
	"regexp"
	"strings"
	"sync"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

var errNetworkProof = errors.New("controller native LAN API proof unavailable")
var legacyID = regexp.MustCompile(`^[0-9a-f]{24}$`)
var legacyUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validLegacyID(s string) bool {
	return s != "000000000000000000000000" && s != "00000000-0000-0000-0000-000000000000" && (legacyID.MatchString(s) || legacyUUID.MatchString(s))
}

const networkAPIByteLimit = 1 << 20
const networkAPIMaxResponse = 256 << 10
const networkAPIMaxSites = 64
const networkAPIMaxDevices = 128
const networkAPIMaxNetworks = 32
const networkAPIMaxRequests = 8
const networkAPISessionTTL = 10 * time.Minute
const legacyBase = "/proxy/network/api"

type networkAPIHints struct {
	site, siteID, network string
	binding               nativeProofBinding
}
type networkAPIEvidence struct {
	binding     nativeProofBinding
	association telemetry.LANAssociation
	at          time.Time
	scopeEpoch  uint64
}
type NetworkAPI struct {
	pollMu     sync.Mutex
	mu         sync.Mutex
	epoch      uint64
	endpoint   *url.URL
	settings   config.ControllerAPI
	http       *http.Client
	hints      networkAPIHints
	evidence   networkAPIEvidence
	retryAfter time.Time
	token      string // only used under pollMu, never persisted
	expires    time.Time
	lastScope  networkAPIHints
	scopeEpoch uint64
}

func OpenNetworkAPI(settings config.ControllerAPI) (*NetworkAPI, error) {
	if err := settings.Validate(); err != nil {
		return nil, err
	}
	endpoint, err := settings.URL()
	if err != nil {
		return nil, err
	}
	roots, err := settings.TrustRoots()
	if err != nil {
		return nil, err
	}
	return &NetworkAPI{endpoint: endpoint, settings: settings, http: &http.Client{
		Timeout:       3 * time.Second,
		Transport:     &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12}, MaxResponseHeaderBytes: 32 << 10, DisableCompression: true, IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 1},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}
func (a *NetworkAPI) Close() {
	a.Withdraw()
	a.pollMu.Lock()
	defer a.pollMu.Unlock()
	a.Withdraw()
	a.dropSession()
	a.http.CloseIdleConnections()
}
func (a *NetworkAPI) dropSession() { a.token = ""; a.expires = time.Time{} }

type networkReadBudget struct{ bytes, requests int }

func tokenCookie(resp *http.Response) (*http.Cookie, bool) {
	var token *http.Cookie
	for _, header := range resp.Header.Values("Set-Cookie") {
		first := strings.SplitN(header, ";", 2)[0]
		name, _, _ := strings.Cut(first, "=")
		if strings.TrimSpace(name) != "TOKEN" {
			continue
		}
		c, err := http.ParseSetCookie(header)
		if err != nil || token != nil || c.Name != "TOKEN" || len(c.Value) == 0 || len(c.Value) > 8192 || c.MaxAge < 0 || (!c.Expires.IsZero() && !c.Expires.After(time.Now())) {
			return nil, false
		}
		for _, v := range c.Value {
			if v < 0x21 || v > 0x7e || v == ';' || v == ',' || v == '"' || v == '\\' {
				return nil, false
			}
		}
		token = c
	}
	return token, true
}

// Explicit allowlist: a session cookie cannot be attached to any arbitrary
// controller endpoint, even if a later caller accidentally supplies a path.
func allowedNetworkReadPath(path string) bool {
	if path == "/api/users/self" || path == legacyBase+"/self/sites" {
		return true
	}
	rest, ok := strings.CutPrefix(path, legacyBase+"/s/")
	if !ok {
		return false
	}
	parts := strings.Split(rest, "/")
	if len(parts) < 3 || !config.ValidControllerSite(parts[0]) {
		return false
	}
	if len(parts) == 3 && parts[1] == "stat" && parts[2] == "device-basic" {
		return true
	}
	return parts[1] == "rest" && parts[2] == "networkconf" && (len(parts) == 3 || len(parts) == 4 && validLegacyID(parts[3]))
}

func (a *NetworkAPI) request(ctx context.Context, b *networkReadBudget, method, path string, body []byte) (map[string]any, error) {
	if b.requests >= networkAPIMaxRequests || b.bytes >= networkAPIByteLimit {
		return nil, errNetworkProof
	}
	login := method == http.MethodPost && path == "/api/auth/login"
	if !login && (method != http.MethodGet || len(body) != 0 || a.token == "" || !allowedNetworkReadPath(path)) {
		return nil, errNetworkProof
	}
	b.requests++
	u := *a.endpoint
	u.Path = path
	req, err := http.NewRequestWithContext(ctx, method, u.String(), bytes.NewReader(body))
	if err != nil {
		return nil, errNetworkProof
	}
	req.Header.Set("Accept", "application/json")
	if login {
		req.Header.Set("Content-Type", "application/json")
	} else {
		req.AddCookie(&http.Cookie{Name: "TOKEN", Value: a.token})
	}
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, errNetworkProof
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" {
		return nil, errNetworkProof
	}
	cookie, valid := tokenCookie(resp)
	if !valid || login && cookie == nil || !login && cookie != nil && cookie.Value != a.token {
		return nil, errNetworkProof
	}
	limit := min(networkAPIMaxResponse, networkAPIByteLimit-b.bytes)
	raw, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	b.bytes += len(raw)
	if err != nil || len(raw) > limit {
		return nil, errNetworkProof
	}
	obj, ok := strictObject(string(raw))
	if !ok {
		return nil, errNetworkProof
	}
	if login {
		a.token = cookie.Value
		a.expires = time.Now().Add(networkAPISessionTTL)
		if !cookie.Expires.IsZero() && cookie.Expires.Before(a.expires) {
			a.expires = cookie.Expires
		}
		if cookie.MaxAge > 0 {
			expiry := time.Now().Add(time.Duration(min(cookie.MaxAge, 600)) * time.Second)
			if expiry.Before(a.expires) {
				a.expires = expiry
			}
		}
	}
	return obj, nil
}
func (a *NetworkAPI) read(ctx context.Context, b *networkReadBudget, path string) (map[string]any, error) {
	return a.request(ctx, b, http.MethodGet, path, nil)
}
func (a *NetworkAPI) ensureSession(ctx context.Context, b *networkReadBudget) error {
	if a.token == "" || !time.Now().Before(a.expires) {
		a.dropSession()
		username, password, err := a.settings.Credentials()
		if err != nil {
			return errNetworkProof
		}
		body, err := json.Marshal(map[string]any{"username": username, "password": password, "rememberMe": false})
		if err != nil {
			return errNetworkProof
		}
		if _, err = a.request(ctx, b, http.MethodPost, "/api/auth/login", body); err != nil {
			return err
		}
	}
	self, err := a.read(ctx, b, "/api/users/self")
	if err != nil {
		return err
	}
	p := asObject(self["permissions"])
	role, ok := p["network.management"].([]any)
	if self["role"] != "custom" || self["isOwner"] != false || self["isSuperAdmin"] != false || len(p) != 1 || !ok || len(role) != 1 || role[0] != "readonly" {
		return errNetworkProof
	}
	return nil
}
func networkInt(v any) (int, bool) {
	n, ok := v.(json.Number)
	if !ok {
		return 0, false
	}
	i, err := n.Int64()
	if err != nil || i < 0 || i > 1<<30 {
		return 0, false
	}
	return int(i), true
}
func (a *NetworkAPI) rows(ctx context.Context, b *networkReadBudget, path string, maximum int) ([]any, error) {
	obj, err := a.read(ctx, b, path)
	if err != nil {
		return nil, err
	}
	rows, ok := obj["data"].([]any)
	if !ok || len(rows) > maximum || asObject(obj["meta"])["rc"] != "ok" {
		return nil, errNetworkProof
	}
	return rows, nil
}
func (a *NetworkAPI) discover(ctx context.Context, b *networkReadBudget, bind nativeProofBinding) (networkAPIHints, error) {
	cap := 8
	if a.settings.Site != "" {
		cap = networkAPIMaxSites
	}
	rows, err := a.rows(ctx, b, legacyBase+"/self/sites", cap)
	if err != nil {
		return networkAPIHints{}, err
	}
	// Implicit scope requires one site. An explicit operator-supplied reference
	// pins the allowed site; no device/network queries run for other sites.
	if a.settings.Site == "" && len(rows) != 1 {
		return networkAPIHints{}, errNetworkProof
	}
	h := networkAPIHints{binding: bind}
	seen := map[string]bool{}
	ids := map[string]bool{}
	for _, x := range rows {
		row := asObject(x)
		name, id := asString(row["name"]), asString(row["_id"])
		if !config.ValidControllerSite(name) || !validLegacyID(id) || seen[name] || ids[id] {
			return networkAPIHints{}, errNetworkProof
		}
		seen[name] = true
		ids[id] = true
		if a.settings.Site == "" || name == a.settings.Site {
			h.site, h.siteID = name, id
		}
	}
	if h.site == "" {
		return networkAPIHints{}, errNetworkProof
	}
	return h, nil
}
func matchingPair(rows []any, b nativeProofBinding) bool {
	seen := map[string]bool{}
	gateway, peer := false, false
	for _, x := range rows {
		row := asObject(x)
		mac := asString(row["mac"])
		if !identity.ValidCompanionMAC(mac) || seen[mac] {
			return false
		}
		seen[mac] = true
		if mac != b.gateway && mac != b.peer {
			continue
		}
		state, ok := networkInt(row["state"])
		if !ok || state != 1 || row["adopted"] != true || row["disabled"] != false {
			return false
		}
		if mac == b.gateway {
			gateway = row["model"] == identity.Model
		} else {
			peer = row["model"] == identity.CompanionModel
		}
	}
	return gateway && peer
}

func legacyPrefix(row map[string]any, siteID string) (netip.Prefix, bool) {
	if !validLegacyID(asString(row["_id"])) || row["site_id"] != siteID || row["enabled"] != true || row["vlan_enabled"] != false || row["purpose"] != "corporate" || row["networkgroup"] != "LAN" {
		return netip.Prefix{}, false
	}
	// Verified legacy 11.1.61 LAN records omit newer default/management
	// discriminators. Explicit contradictory values are never ignored.
	for key, want := range map[string]any{"gateway_type": "default", "management": "GATEWAY", "default": true, "is_default": true, "ipv4_enabled": true} {
		if v, exists := row[key]; exists && v != want {
			return netip.Prefix{}, false
		}
	}
	if _, exists := row["network_type"]; exists {
		return netip.Prefix{}, false
	}
	for _, key := range []string{"switch_id", "switch_device_id", "network_switch_id"} {
		if value, exists := row[key]; exists && value != nil && value != "" {
			return netip.Prefix{}, false
		}
	}
	if v, exists := row["vlan"]; exists && v != nil {
		n, ok := networkInt(v)
		if !ok || n > 1 {
			return netip.Prefix{}, false
		}
	}
	p, e := netip.ParsePrefix(asString(row["ip_subnet"]))
	if e != nil || !p.Addr().Is4() || p.Bits() < 8 || !(telemetry.LANAssociation{Bridge: "native", IPv4: p}).Valid() {
		return netip.Prefix{}, false
	}
	// Additional IPv4 aliases cannot establish the exact native LAN proof.
	for key, v := range row {
		if key == "ip_subnet" || strings.Contains(key, "ipv6") || (!strings.Contains(key, "ip_subnet") && !strings.Contains(key, "ipv4_subnet") && key != "additional_subnets") {
			continue
		}
		if v != nil && v != "" {
			l, ok := v.([]any)
			if !ok || len(l) != 0 {
				return netip.Prefix{}, false
			}
		}
	}
	return p, true
}
func selectLegacyNetwork(rows []any, siteID string) (map[string]any, netip.Prefix, bool) {
	var chosen map[string]any
	var prefix netip.Prefix
	ids := map[string]bool{}
	var other []netip.Prefix
	for _, x := range rows {
		row := asObject(x)
		id := asString(row["_id"])
		enabled, ok := row["enabled"].(bool)
		if !validLegacyID(id) || row["site_id"] != siteID || ids[id] || !ok {
			return nil, netip.Prefix{}, false
		}
		ids[id] = true
		if !enabled {
			continue
		}
		purpose := asString(row["purpose"])
		tagged, ok := row["vlan_enabled"].(bool)
		// Native legacy 11.1.61 adds a WAN record after gateway adoption.
		// It explicitly declares purpose=wan and vlan_enabled=false but may
		// omit networkgroup and ip_subnet. It is not a candidate LAN.
		group, groupPresent := row["networkgroup"]
		wan := purpose == "wan" && ok && !tagged && (!groupPresent || group == "WAN" || group == "WAN2")
		if purpose == "wan" && !wan {
			return nil, netip.Prefix{}, false
		}
		if (purpose == "corporate" || row["networkgroup"] == "LAN") && !ok {
			return nil, netip.Prefix{}, false
		}
		if ok && !tagged && (purpose == "corporate" || row["networkgroup"] == "LAN") {
			p, ok := legacyPrefix(row, siteID)
			if !ok || chosen != nil {
				return nil, netip.Prefix{}, false
			}
			chosen, prefix = row, p
		} else {
			if (!ok || !tagged) && !wan {
				return nil, netip.Prefix{}, false
			}
			raw, present := row["ip_subnet"]
			value, isString := raw.(string)
			if present && !isString {
				return nil, netip.Prefix{}, false
			}
			if value != "" {
				p, e := netip.ParsePrefix(value)
				if e != nil || !p.Addr().Is4() {
					return nil, netip.Prefix{}, false
				}
				other = append(other, p)
			}
		}
	}
	if chosen == nil {
		return nil, netip.Prefix{}, false
	}
	for _, p := range other {
		if p.Masked().Overlaps(prefix.Masked()) {
			return nil, netip.Prefix{}, false
		}
	}
	return chosen, prefix, true
}
func (a *NetworkAPI) readProof(ctx context.Context, b *networkReadBudget, h networkAPIHints) (networkAPIHints, netip.Prefix, error) {
	base := legacyBase + "/s/" + h.site
	devices, err := a.rows(ctx, b, base+"/stat/device-basic", networkAPIMaxDevices)
	if err != nil || !matchingPair(devices, h.binding) {
		return h, netip.Prefix{}, errNetworkProof
	}
	networks, err := a.rows(ctx, b, base+"/rest/networkconf", networkAPIMaxNetworks)
	if err != nil {
		return h, netip.Prefix{}, err
	}
	selected, prefix, ok := selectLegacyNetwork(networks, h.siteID)
	if !ok {
		return h, netip.Prefix{}, errNetworkProof
	}
	id := asString(selected["_id"])
	if h.network != "" && h.network != id {
		return h, netip.Prefix{}, errNetworkProof
	}
	detail, err := a.rows(ctx, b, base+"/rest/networkconf/"+id, 1)
	if err != nil || len(detail) != 1 || !reflect.DeepEqual(selected, asObject(detail[0])) {
		return h, netip.Prefix{}, errNetworkProof
	}
	h.network = id
	return h, prefix, nil
}
func (a *NetworkAPI) Verify(parent context.Context, gateway, peer identity.Record, snapshot telemetry.Snapshot) bool {
	a.pollMu.Lock()
	defer a.pollMu.Unlock()
	a.mu.Lock()
	a.evidence = networkAPIEvidence{}
	now := time.Now()
	bind, ok := makeNativeProofBinding(gateway, peer)
	if !ok || !freshLAN(snapshot, now) || !identity.ValidCompanionMAC(bind.gateway) || !identity.ValidCompanionMAC(bind.peer) {
		a.hints = networkAPIHints{}
		a.mu.Unlock()
		return false
	}
	if a.hints.binding != bind {
		a.hints = networkAPIHints{}
	}
	if now.Before(a.retryAfter) {
		a.mu.Unlock()
		return false
	}
	h, epoch := a.hints, a.epoch
	a.mu.Unlock()
	ctx, cancel := context.WithTimeout(parent, 3*time.Second)
	defer cancel()
	b := networkReadBudget{}
	err := a.ensureSession(ctx, &b)
	if err == nil && h.site == "" {
		h, err = a.discover(ctx, &b, bind)
	}
	var prefix netip.Prefix
	if err == nil {
		h, prefix, err = a.readProof(ctx, &b, h)
	}
	complete := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	// A withdrawal during IO cannot be overwritten by this old proof. Drop
	// invalid auth even when the proof was concurrently withdrawn.
	if err != nil {
		a.dropSession()
	}
	if epoch != a.epoch {
		return false
	}
	if err == nil && ctx.Err() == nil && freshLAN(snapshot, complete) && prefix == snapshot.LANAssociation.IPv4 {
		if a.lastScope != h {
			a.scopeEpoch++
			a.lastScope = h
		}
		a.hints = h
		a.evidence = networkAPIEvidence{binding: bind, association: snapshot.LANAssociation, at: now, scopeEpoch: a.scopeEpoch}
		return true
	}
	a.dropSession()
	a.hints = networkAPIHints{}
	a.retryAfter = complete.Add(10 * time.Second)
	return false
}
func (a *NetworkAPI) Verified(now time.Time, gateway, peer identity.Record, snapshot telemetry.Snapshot) bool {
	a.mu.Lock()
	defer a.mu.Unlock()
	b, ok := makeNativeProofBinding(gateway, peer)
	e := a.evidence
	if !ok || b != e.binding || e.at.IsZero() || now.Before(e.at) || now.Sub(e.at) > 5*time.Second || !freshLAN(snapshot, now) || e.association != snapshot.LANAssociation {
		a.evidence = networkAPIEvidence{}
		return false
	}
	return true
}

// ScopeEpoch identifies stable verified site/network/pair/session configuration,
// not a transient session outage. It cannot authorize a proof on its own.
func (a *NetworkAPI) ScopeEpoch() uint64 {
	a.mu.Lock()
	defer a.mu.Unlock()
	return a.evidence.scopeEpoch
}
func (a *NetworkAPI) Withdraw() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.epoch++
	a.evidence = networkAPIEvidence{}
}
