package unifi

import (
	"crypto/sha256"
	"encoding/json"
	"io"
	"net/netip"
	"strings"
	"sync"
	"time"

	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

// strictObject accepts one bounded JSON object and rejects duplicate keys,
// including case-folded aliases, at every depth. Unknown values never leave
// this transient parser. The existing inform JSON limit still applies.
func strictObject(raw string) (map[string]any, bool) {
	if len(raw) == 0 || len(raw) > maxJSONBytes {
		return nil, false
	}
	d := json.NewDecoder(strings.NewReader(raw))
	d.UseNumber()
	tokens := 0
	var read func(int) (any, bool)
	read = func(depth int) (any, bool) {
		tokens++
		if depth > 32 || tokens > 100000 {
			return nil, false
		}
		tok, err := d.Token()
		if err != nil {
			return nil, false
		}
		delim, isDelim := tok.(json.Delim)
		if !isDelim {
			return tok, true
		}
		switch delim {
		case '{':
			out := map[string]any{}
			seen := map[string]bool{}
			for d.More() {
				k, err := d.Token()
				key, isString := k.(string)
				folded := strings.ToLower(key)
				if err != nil || !isString || seen[folded] {
					return nil, false
				}
				seen[folded] = true
				value, ok := read(depth + 1)
				if !ok {
					return nil, false
				}
				out[key] = value
			}
			end, err := d.Token()
			if err != nil || end != json.Delim('}') {
				return nil, false
			}
			return out, true
		case '[':
			var rows []any
			for d.More() {
				v, ok := read(depth + 1)
				if !ok {
					return nil, false
				}
				rows = append(rows, v)
			}
			end, err := d.Token()
			if err != nil || end != json.Delim(']') {
				return nil, false
			}
			return rows, true
		default:
			return nil, false
		}
	}
	value, ok := read(0)
	if !ok {
		return nil, false
	}
	if _, err := d.Token(); err != io.EOF {
		return nil, false
	}
	obj, ok := value.(map[string]any)
	return obj, ok
}

func asObject(value any) map[string]any { m, _ := value.(map[string]any); return m }
func asString(value any) string         { s, _ := value.(string); return s }

// parseNativeLANPrefix understands only the native Network 11.1.61 accepted
// GCM setparam shape observed on an isolated controller. It does not infer
// network configuration from anything the emulator sent.
func parseNativeLANPrefix(raw string) (netip.Prefix, bool) {
	obj, ok := strictObject(raw)
	if !ok {
		return netip.Prefix{}, false
	}
	interfaces, ok := asObject(obj["udapi"])["interfaces"].([]any)
	if !ok || len(interfaces) == 0 || len(interfaces) > 64 {
		return netip.Prefix{}, false
	}
	seen := map[string]bool{}
	var lan netip.Prefix
	var other []netip.Prefix
	lanCount := 0
	for _, v := range interfaces {
		row := asObject(v)
		id := asObject(row["identification"])
		status := asObject(row["status"])
		name, typ := asString(id["id"]), asString(id["type"])
		enabled, known := status["enabled"].(bool)
		role := asString(status["comment"])
		if name == "" || typ == "" || !known || seen[name] {
			return netip.Prefix{}, false
		}
		seen[name] = true
		target := name == "br0"
		if target {
			lanCount++
			if typ != "bridge" || !enabled || role != "LAN" {
				return netip.Prefix{}, false
			}
		} else if enabled && role == "LAN" {
			return netip.Prefix{}, false
		}
		addresses, exists := row["addresses"]
		if !exists && !target {
			continue
		}
		list, ok := addresses.([]any)
		if !ok || len(list) > 64 {
			return netip.Prefix{}, false
		}
		for _, value := range list {
			address := asObject(value)
			cidr := asString(address["cidr"])
			// Existing UDAPI WAN DHCP declarations may contain origin only.
			// That is not a conflicting literal native LAN prefix.
			if !target && (role == "WAN" || role == "WAN2") && address["cidr"] == nil && asString(address["origin"]) == "dhcp" {
				continue
			}
			p, err := netip.ParsePrefix(cidr)
			if err != nil {
				return netip.Prefix{}, false
			}
			if !p.Addr().Is4() {
				if p.Addr().Is4In6() {
					return netip.Prefix{}, false
				}
				continue
			}
			if target {
				if lan.IsValid() || !(telemetry.LANAssociation{Bridge: "native", IPv4: p}).Valid() {
					return netip.Prefix{}, false
				}
				lan = p
			} else if enabled {
				other = append(other, p)
			}
		}
	}
	if lanCount != 1 || !lan.IsValid() {
		return netip.Prefix{}, false
	}
	for _, p := range other {
		if p.Masked().Overlaps(lan.Masked()) {
			return netip.Prefix{}, false
		}
	}
	return lan, true
}

type nativeProofBinding struct {
	gateway, peer, endpoint, version, peerVersion string
	key, peerKey                                  [32]byte
	peerMode                                      identity.Mode
}

func makeNativeProofBinding(gateway, peer identity.Record) (nativeProofBinding, bool) {
	g, p := gateway.Session, peer.Session
	if gateway.Model != identity.Model || peer.Model != identity.CompanionModel || !g.Adopted || g.Mode != identity.GCM ||
		!p.Adopted || (p.Mode != identity.CBC && p.Mode != identity.GCM) || !validAdoptionKey(g.Key) || !validAdoptionKey(p.Key) || g.ConfigVersion == "" || g.ConfigVersion == "0" ||
		gateway.MAC == peer.MAC || gateway.InformURL == "" || gateway.InformURL != peer.InformURL {
		return nativeProofBinding{}, false
	}
	return nativeProofBinding{gateway: gateway.MAC, peer: peer.MAC, endpoint: gateway.InformURL, version: g.ConfigVersion,
		peerVersion: p.ConfigVersion, key: sha256.Sum256([]byte(g.Key)), peerKey: sha256.Sum256([]byte(p.Key)), peerMode: p.Mode}, true
}

type nativeLANProof struct {
	mu                  sync.Mutex
	binding             nativeProofBinding
	prefix              netip.Prefix
	lastAuth            time.Time
	active              bool
	ttl                 time.Duration
	lastEvidenceBinding nativeProofBinding
	lastEvidencePrefix  netip.Prefix
	// Keep a bounded replay window within the same gateway key epoch,
	// including suspension. Never persist or log these nonce digests.
	nonceKey  [32]byte
	nonces    [64][32]byte
	nextNonce int
}

func newNativeLANProof(interval time.Duration) *nativeLANProof {
	return &nativeLANProof{ttl: 2*interval + 5*time.Second}
}

func (p *nativeLANProof) clearLocked() {
	p.binding = nativeProofBinding{}
	p.prefix = netip.Prefix{}
	p.lastAuth = time.Time{}
	p.active = false
}
func (p *nativeLANProof) clear()   { p.mu.Lock(); defer p.mu.Unlock(); p.clearLocked() }
func (p *nativeLANProof) suspend() { p.mu.Lock(); defer p.mu.Unlock(); p.active = false }

func freshLAN(snapshot telemetry.Snapshot, now time.Time) bool {
	return snapshot.Freshness == telemetry.Fresh && !snapshot.ObservedAt.IsZero() && !now.Before(snapshot.ObservedAt) && now.Sub(snapshot.ObservedAt) <= 5*time.Second && snapshot.LANAssociation.Valid()
}

func (p *nativeLANProof) valid(now time.Time, gateway, peer identity.Record, snapshot telemetry.Snapshot) bool {
	p.mu.Lock()
	defer p.mu.Unlock()
	binding, ok := makeNativeProofBinding(gateway, peer)
	if !ok || binding != p.binding {
		p.clearLocked()
		return false
	}
	if !freshLAN(snapshot, now) {
		p.active = false
		return false
	}
	if p.prefix != snapshot.LANAssociation.IPv4 {
		p.clearLocked()
		return false
	}
	if !p.active || p.lastAuth.IsZero() || now.Before(p.lastAuth) || now.Sub(p.lastAuth) > p.ttl {
		p.active = false
		return false
	}
	return true
}

func effectiveProofVersion(obj map[string]any, endpoint string) (string, bool) {
	version := ""
	if v, exists := obj["cfgversion"]; exists {
		var ok bool
		version, ok = v.(string)
		if !ok {
			return "", false
		}
	}
	management := ""
	if v, exists := obj["mgmt_cfg"]; exists {
		var ok bool
		management, ok = v.(string)
		if !ok {
			return "", false
		}
	}
	fields, err := managementFields(management, endpoint)
	if err != nil {
		return "", false
	}
	if v := fields["cfgversion"]; v != "" {
		if version != "" && v != version {
			return "", false
		}
		version = v
	}
	return version, validConfigVersion(version)
}

// accept runs only after an authenticated GCM exchange returned a valid
// accepted next session and any session change was durably saved. No proof
// is created by a noop, unknown config, CBC, or prior outbound inform.
func (p *nativeLANProof) accept(now time.Time, old, gateway, peer identity.Record, snapshot telemetry.Snapshot, plaintext, frame []byte, useGCM bool) {
	p.mu.Lock()
	defer p.mu.Unlock()
	binding, ok := makeNativeProofBinding(gateway, peer)
	if !ok || !old.Session.Adopted || old.Session.Mode != identity.GCM || !useGCM ||
		old.Session.Key != gateway.Session.Key || old.MAC != gateway.MAC || old.InformURL != gateway.InformURL || len(frame) < headerLen {
		p.clearLocked()
		return
	}
	if p.nonceKey != binding.key {
		p.nonceKey = binding.key
		p.nonces = [64][32]byte{}
		p.nextNonce = 0
		p.lastEvidenceBinding = nativeProofBinding{}
		p.lastEvidencePrefix = netip.Prefix{}
		p.clearLocked()
	}
	digest := sha256.Sum256(frame[16:32])
	for _, nonce := range p.nonces {
		if nonce == digest {
			p.clearLocked()
			return
		}
	}
	p.nonces[p.nextNonce] = digest
	p.nextNonce = (p.nextNonce + 1) % len(p.nonces)
	obj, ok := strictObject(string(plaintext))
	if !ok {
		p.clearLocked()
		return
	}
	version, ok := effectiveProofVersion(obj, gateway.InformURL)
	if !ok {
		p.clearLocked()
		return
	}
	switch asString(obj["_type"]) {
	case "setparam":
		if version == "" || version != binding.version {
			p.clearLocked()
			return
		}
		prefix, ok := parseNativeLANPrefix(asString(obj["system_cfg"]))
		if !ok || !freshLAN(snapshot, now) || prefix != snapshot.LANAssociation.IPv4 {
			p.clearLocked()
			return
		}
		previous := p.lastEvidenceBinding
		if previous.gateway == binding.gateway && previous.endpoint == binding.endpoint && previous.key == binding.key && previous.version == binding.version && p.lastEvidencePrefix.IsValid() && p.lastEvidencePrefix != prefix {
			p.clearLocked()
			return
		}
		p.binding, p.prefix, p.lastAuth, p.active = binding, prefix, now, true
		p.lastEvidenceBinding, p.lastEvidencePrefix = binding, prefix
	case "noop":
		if p.binding != binding {
			p.clearLocked()
			return
		}
		if !freshLAN(snapshot, now) {
			p.active = false
			return
		}
		if snapshot.LANAssociation.IPv4 != p.prefix {
			p.clearLocked()
			return
		}
		if version != "" && version != binding.version {
			p.clearLocked()
			return
		}
		// Omitted version is NOT sufficient to refresh proof. Native lab
		// evidence has not established its configuration-change semantics.
		if version == binding.version && p.prefix.IsValid() {
			p.lastAuth = now
			p.active = true
		}
	default:
		p.clearLocked()
	}
}
