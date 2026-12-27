package unifi

import (
	"crypto/sha256"
	"sync"
	"time"

	"statferry/internal/identity"
)

// apiSessionLiveness is authentication evidence only. A versionless noop
// never proves current LAN configuration; the independent API does that.
// It cannot create a configuration proof or keep an expired API proof alive.
type apiSessionLiveness struct {
	mu       sync.Mutex
	binding  nativeProofBinding
	at       time.Time
	ttl      time.Duration
	nonceKey [32]byte
	nonces   [64][32]byte
	next     int
}

func newAPISessionLiveness(interval time.Duration) *apiSessionLiveness {
	return &apiSessionLiveness{ttl: 2*interval + 5*time.Second}
}
func (s *apiSessionLiveness) accept(now time.Time, old, gateway, peer identity.Record, decoded, frame []byte, useGCM bool) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := makeNativeProofBinding(gateway, peer)
	if !ok || !old.Session.Adopted || old.Session.Mode != identity.GCM || !useGCM || old.Session.Key != gateway.Session.Key || old.MAC != gateway.MAC || old.InformURL != gateway.InformURL || len(frame) < headerLen {
		s.at = time.Time{}
		return false
	}
	if s.nonceKey != b.key {
		s.nonceKey = b.key
		s.nonces = [64][32]byte{}
		s.next = 0
	}
	digest := sha256.Sum256(frame[16:32])
	for _, n := range s.nonces {
		if digest == n {
			s.at = time.Time{}
			return false
		}
	}
	s.nonces[s.next] = digest
	s.next = (s.next + 1) % len(s.nonces)
	obj, ok := strictObject(string(decoded))
	if !ok {
		s.at = time.Time{}
		return false
	}
	version, ok := effectiveProofVersion(obj, gateway.InformURL)
	if !ok || version != "" && version != b.version {
		s.at = time.Time{}
		return false
	}
	switch asString(obj["_type"]) {
	case "noop":
	case "setparam":
		// Configuration change is allowed only after accepted session transition.
		if version != b.version {
			s.at = time.Time{}
			return false
		}
	default:
		s.at = time.Time{}
		return false
	}
	s.binding = b
	s.at = now
	return true
}
func (s *apiSessionLiveness) valid(now time.Time, gateway, peer identity.Record) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	b, ok := makeNativeProofBinding(gateway, peer)
	return ok && b == s.binding && !s.at.IsZero() && !now.Before(s.at) && now.Sub(s.at) <= s.ttl
}
func (s *apiSessionLiveness) suspend() { s.mu.Lock(); defer s.mu.Unlock(); s.at = time.Time{} }
