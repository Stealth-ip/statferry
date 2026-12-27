package unifi

// The optional Network Integration client performs only exact, bounded reads
// of adopted device identity and default LAN configuration. Cached UUIDs are
// hints, not authorizations; every proof requires current authenticated reads.

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"regexp"
	"sync"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

var errNetworkProof = errors.New("controller native LAN API proof unavailable")
var networkUUID = regexp.MustCompile(`^[0-9a-f]{8}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{4}-[0-9a-f]{12}$`)

func validNetworkUUID(id string) bool {
	return id != "00000000-0000-0000-0000-000000000000" && networkUUID.MatchString(id)
}

const networkAPIPageSize = 25
const networkAPIByteLimit = 1 << 20
const networkAPIMaxResponse = 256 << 10
const networkAPIMaxSites = 8
const networkAPIMaxRequests = 20

type networkAPIHints struct {
	site, gateway, peer, network string
	binding                      nativeProofBinding
}
type networkAPIEvidence struct {
	binding     nativeProofBinding
	association telemetry.LANAssociation
	at          time.Time
}

type NetworkAPI struct {
	pollMu     sync.Mutex
	mu         sync.Mutex
	epoch      uint64
	endpoint   *url.URL
	key        string
	http       *http.Client
	hints      networkAPIHints
	evidence   networkAPIEvidence
	retryAfter time.Time
}

func OpenNetworkAPI(settings config.ControllerAPI) (*NetworkAPI, error) {
	endpoint, err := settings.URL()
	if err != nil {
		return nil, err
	}
	key, err := settings.Key()
	if err != nil {
		return nil, err
	}
	roots, err := settings.TrustRoots()
	if err != nil {
		return nil, err
	}
	return &NetworkAPI{endpoint: endpoint, key: key, http: &http.Client{
		Timeout: 3 * time.Second,
		Transport: &http.Transport{TLSClientConfig: &tls.Config{RootCAs: roots, MinVersion: tls.VersionTLS12},
			MaxResponseHeaderBytes: 32 << 10, DisableCompression: true, IdleConnTimeout: 30 * time.Second, MaxIdleConnsPerHost: 1},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}}, nil
}

func (a *NetworkAPI) Close() { a.http.CloseIdleConnections() }

type networkReadBudget struct{ bytes, requests int }

func (a *NetworkAPI) read(ctx context.Context, b *networkReadBudget, path string, query url.Values) (map[string]any, error) {
	if b.requests >= networkAPIMaxRequests || b.bytes >= networkAPIByteLimit {
		return nil, errNetworkProof
	}
	b.requests++
	u := *a.endpoint
	u.Path += path
	u.RawQuery = query.Encode()
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return nil, errNetworkProof
	}
	req.Header.Set("X-API-KEY", a.key)
	req.Header.Set("Accept", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		return nil, errNetworkProof
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.Header.Get("Content-Encoding") != "" {
		return nil, errNetworkProof
	}
	limit := min(networkAPIMaxResponse, networkAPIByteLimit-b.bytes)
	body, err := io.ReadAll(io.LimitReader(resp.Body, int64(limit)+1))
	b.bytes += len(body)
	if err != nil || len(body) > limit {
		return nil, errNetworkProof
	}
	obj, ok := strictObject(string(body))
	if !ok {
		return nil, errNetworkProof
	}
	return obj, nil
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
func (a *NetworkAPI) page(ctx context.Context, b *networkReadBudget, path, filter string, maximum int) ([]any, error) {
	q := url.Values{"offset": {"0"}, "limit": {"25"}}
	if filter != "" {
		q.Set("filter", filter)
	}
	obj, err := a.read(ctx, b, path, q)
	if err != nil {
		return nil, err
	}
	rows, ok := obj["data"].([]any)
	offset, o := networkInt(obj["offset"])
	limit, l := networkInt(obj["limit"])
	count, c := networkInt(obj["count"])
	total, t := networkInt(obj["totalCount"])
	if !ok || !o || !l || !c || !t || offset != 0 || limit != networkAPIPageSize || count != len(rows) || count != total || count > maximum {
		return nil, errNetworkProof
	}
	return rows, nil
}

func networkDeviceFilter(b nativeProofBinding) string {
	return "macAddress.in('" + b.gateway + "','" + b.peer + "')"
}

// Official model field values are checked against exact known model codes;
// unrecognized controller revisions leave the optional proof unavailable.
func networkModelMatches(model string, gateway bool) bool {
	if gateway {
		return model == identity.Model
	}
	return model == identity.CompanionModel
}
func matchingPair(rows []any, b nativeProofBinding) (g, p string, ok bool) {
	seen := map[string]bool{}
	for _, v := range rows {
		row := asObject(v)
		id, mac := asString(row["id"]), asString(row["macAddress"])
		if !validNetworkUUID(id) || seen[id] || row["state"] != "ONLINE" || row["supported"] != true {
			return "", "", false
		}
		seen[id] = true
		switch mac {
		case b.gateway:
			if g != "" || !networkModelMatches(asString(row["model"]), true) {
				return "", "", false
			}
			g = id
		case b.peer:
			if p != "" || !networkModelMatches(asString(row["model"]), false) {
				return "", "", false
			}
			p = id
		default:
			return "", "", false
		}
	}
	return g, p, true
}

func networkDefault(row map[string]any, id string) bool {
	vlan, ok := networkInt(row["vlanId"])
	return validNetworkUUID(id) && row["id"] == id && row["default"] == true && row["enabled"] == true && row["management"] == "GATEWAY" && ok && vlan == 1
}
func networkPrefix(row map[string]any, id string) (netip.Prefix, bool) {
	if !networkDefault(row, id) {
		return netip.Prefix{}, false
	}
	ipv4 := asObject(row["ipv4Configuration"])
	bits, ok := networkInt(ipv4["prefixLength"])
	addr, err := netip.ParseAddr(asString(ipv4["hostIpAddress"]))
	if !ok || bits < 8 || bits > 30 || err != nil || !addr.Is4() || ipv4["autoScaleEnabled"] != false {
		return netip.Prefix{}, false
	}
	if extra, exists := ipv4["additionalHostIpSubnets"]; exists && extra != nil {
		list, ok := extra.([]any)
		if !ok || len(list) != 0 {
			return netip.Prefix{}, false
		}
	}
	prefix := netip.PrefixFrom(addr, bits)
	return prefix, (telemetry.LANAssociation{Bridge: "native", IPv4: prefix}).Valid()
}
func (a *NetworkAPI) discover(ctx context.Context, b *networkReadBudget, bind nativeProofBinding) (networkAPIHints, error) {
	sites, err := a.page(ctx, b, "/v1/sites", "", networkAPIMaxSites)
	if err != nil {
		return networkAPIHints{}, err
	}
	h := networkAPIHints{binding: bind}
	seen := map[string]bool{}
	for _, v := range sites {
		id := asString(asObject(v)["id"])
		if !validNetworkUUID(id) || seen[id] {
			return networkAPIHints{}, errNetworkProof
		}
		seen[id] = true
		rows, err := a.page(ctx, b, "/v1/sites/"+id+"/devices", networkDeviceFilter(bind), 2)
		if err != nil {
			return networkAPIHints{}, err
		}
		g, p, ok := matchingPair(rows, bind)
		if !ok {
			return networkAPIHints{}, errNetworkProof
		}
		if g == "" && p == "" {
			continue
		}
		if g == "" || p == "" || h.site != "" {
			return networkAPIHints{}, errNetworkProof
		}
		h.site, h.gateway, h.peer = id, g, p
	}
	if h.site == "" {
		return networkAPIHints{}, errNetworkProof
	}
	rows, err := a.page(ctx, b, "/v1/sites/"+h.site+"/networks", "vlanId.eq(1)", 1)
	if err != nil || len(rows) != 1 {
		return networkAPIHints{}, errNetworkProof
	}
	row := asObject(rows[0])
	h.network = asString(row["id"])
	if !networkDefault(row, h.network) {
		return networkAPIHints{}, errNetworkProof
	}
	return h, nil
}

// Verify performs current exact pair and LAN reads, independently of
// versionless inform replies. Its returned proof must be rechecked against
// current adopted identity/session and fresh source before any accounting.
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
	budget := networkReadBudget{}
	var err error
	if h.site == "" {
		h, err = a.discover(ctx, &budget, bind)
	} else {
		var rows []any
		rows, err = a.page(ctx, &budget, "/v1/sites/"+h.site+"/devices", networkDeviceFilter(bind), 2)
		if err == nil {
			g, p, ok := matchingPair(rows, bind)
			if !ok || g != h.gateway || p != h.peer {
				err = errNetworkProof
			}
		}
	}
	var prefix netip.Prefix
	if err == nil {
		var row map[string]any
		row, err = a.read(ctx, &budget, "/v1/sites/"+h.site+"/networks/"+h.network, nil)
		if err == nil {
			var ok bool
			prefix, ok = networkPrefix(row, h.network)
			if !ok {
				err = errNetworkProof
			}
		}
	}
	complete := time.Now()
	a.mu.Lock()
	defer a.mu.Unlock()
	if epoch != a.epoch {
		return false
	}
	if err == nil && ctx.Err() == nil && freshLAN(snapshot, complete) && prefix == snapshot.LANAssociation.IPv4 {
		a.hints = h
		// Proof age begins before the first request, not at completion.
		a.evidence = networkAPIEvidence{binding: bind, association: snapshot.LANAssociation, at: now}
		return true
	}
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

func (a *NetworkAPI) Withdraw() {
	a.mu.Lock()
	defer a.mu.Unlock()
	a.epoch++
	a.evidence = networkAPIEvidence{}
}
