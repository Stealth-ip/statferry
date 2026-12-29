package telemetry

import (
	"math"
	"net"
	"net/netip"
	"time"
)

const (
	MaxConntrackBindings = 128
	MaxConntrackRows     = 512
	MaxConntrackGlobal   = 4096
)

// ConntrackBindingEvidence distinguishes reachability from a configured assignment.
type ConntrackBindingEvidence uint8

const (
	// Reachable is zero for existing precise dynamic source bindings.
	ConntrackReachable ConntrackBindingEvidence = iota
	// Configured is a complete configured binding independently joined
	// to a fresh native FDB observation; it is not reachability evidence.
	ConntrackConfigured
)

// ConntrackBinding identifies one verified native LAN attachment. The source
// establishes fresh FDB plus unique scoped ARP evidence; a guest config or
// DHCP assignment alone is insufficient.
type ConntrackBinding struct {
	MAC, Interface string
	IP             netip.Addr
	VLAN           int
	Evidence       ConntrackBindingEvidence
}

// ConntrackScope is the exact source-side route/address scope of one sample.
// It is not evidence of a matching native controller network.
type ConntrackScope struct {
	LAN          LANAssociation
	WANInterface string
	WANPrefix    netip.Prefix
	NativeVLAN   int
}

func (s ConntrackScope) Valid() bool {
	return s.LAN.Valid() && s.WANInterface != "" && s.WANInterface != s.LAN.Bridge &&
		s.WANPrefix.IsValid() && s.WANPrefix.Addr().Is4() &&
		s.WANPrefix.Addr().IsGlobalUnicast() && !s.LAN.IPv4.Masked().Overlaps(s.WANPrefix.Masked()) &&
		s.NativeVLAN >= 1 && s.NativeVLAN <= 4094
}

func (s ConntrackScope) Accepts(b ConntrackBinding) bool {
	m, err := net.ParseMAC(b.MAC)
	return s.Valid() && err == nil && len(m) == 6 && m.String() == b.MAC && m[0]&1 == 0 &&
		[6]byte(m) != [6]byte{} && b.Interface != "" && b.Interface != s.LAN.Bridge &&
		b.Interface != s.WANInterface && b.VLAN == s.NativeVLAN &&
		(b.Evidence == ConntrackReachable || b.Evidence == ConntrackConfigured) &&
		b.IP.Is4() && b.IP != s.LAN.IPv4.Addr() &&
		(LANAssociation{Bridge: s.LAN.Bridge, IPv4: netip.PrefixFrom(b.IP, s.LAN.IPv4.Bits())}).Valid() &&
		s.LAN.IPv4.Contains(b.IP)
}

// ConntrackFlowKey is a process-keyed opaque digest of a verified source
// flow identifier and its original/reply tuples. No remote addresses or
// ports are retained by the tracker or serialized.
type ConntrackFlowKey [32]byte

type ConntrackFlow struct {
	Key                      ConntrackFlowKey `json:"-"`
	Binding                  ConntrackBinding
	Upload, Download         uint64
	UploadPkts, DownloadPkts uint64
}

// ConntrackSample includes only eligible observed SNAT flows. Available is
// true only after complete bounded reads and stable source/offload evidence.
// An absent or unsuccessful sample must break adjacency.
type ConntrackSample struct {
	At        time.Time
	Uptime    time.Duration
	Scope     ConntrackScope
	Available bool
	Bindings  []ConntrackBinding
	Flows     []ConntrackFlow `json:"-"`
}

// ConntrackDelta is observed adjacent-sample traffic, not total client or
// physical NIC traffic. No comparable flow means no delta row, rather than
// an invented measured zero.
type ConntrackDelta struct {
	Binding          ConntrackBinding
	Upload, Download uint64
	ComparableFlows  int
	Elapsed          time.Duration
}

type ConntrackTracker struct {
	maxGap time.Duration
	lastAt time.Time
	last   ConntrackSample
}

func NewConntrackTracker(maxGap time.Duration) *ConntrackTracker {
	return &ConntrackTracker{maxGap: maxGap}
}

func (t *ConntrackTracker) Reset() {
	*t = ConntrackTracker{maxGap: t.maxGap}
}

// Observe compares only exact eligible flow keys and unchanged bindings in
// consecutive complete samples. New flows only establish a baseline. Flows
// that disappear cannot be counted after their final observation.
func (t *ConntrackTracker) Observe(sample ConntrackSample) []ConntrackDelta {
	if sample.At.IsZero() || !sample.At.After(t.lastAt) {
		t.last = ConntrackSample{}
		return nil
	}
	t.lastAt = sample.At
	flows, bindings, ok := validConntrackSample(sample)
	if !ok || t.maxGap <= 0 {
		t.last = ConntrackSample{}
		return nil
	}
	previous := t.last
	t.last = cloneConntrackSample(sample)
	gap := sample.At.Sub(previous.At)
	if previous.At.IsZero() || gap > t.maxGap || sample.Scope != previous.Scope || !conntrackUptimeComparable(previous.Uptime, sample.Uptime, gap) {
		return nil
	}
	oldFlows, oldBindings, ok := validConntrackSample(previous)
	if !ok {
		return nil
	}
	results := make(map[ConntrackBinding]ConntrackDelta)
	invalid := make(map[ConntrackBinding]bool)
	for key, flow := range flows {
		binding := flow.Binding
		if oldBindings[binding.MAC] != binding || bindings[binding.MAC] != binding {
			continue
		}
		old, found := oldFlows[key]
		if !found || old.Binding != binding {
			continue
		}
		if flow.Upload < old.Upload || flow.Download < old.Download ||
			flow.UploadPkts < old.UploadPkts || flow.DownloadPkts < old.DownloadPkts ||
			flow.Upload > old.Upload && flow.UploadPkts == old.UploadPkts ||
			flow.Download > old.Download && flow.DownloadPkts == old.DownloadPkts {
			invalid[binding] = true
			continue
		}
		delta := results[binding]
		up, down := flow.Upload-old.Upload, flow.Download-old.Download
		if up > math.MaxUint64-delta.Upload || down > math.MaxUint64-delta.Download {
			invalid[binding] = true
			continue
		}
		delta.Binding, delta.Elapsed = binding, gap
		delta.Upload += up
		delta.Download += down
		delta.ComparableFlows++
		results[binding] = delta
	}
	var out []ConntrackDelta
	for _, b := range sample.Bindings {
		if d, found := results[b]; found && !invalid[b] &&
			(b.Evidence != ConntrackConfigured || d.Upload != 0 || d.Download != 0) {
			out = append(out, d)
		}
	}
	return out
}

// RouterOS uptime has whole-second granularity. Allow bounded sampling jitter
// but require the router's elapsed uptime to agree with elapsed wall time.
func conntrackUptimeComparable(before, after, elapsed time.Duration) bool {
	if before <= 0 || after < before || elapsed <= 0 {
		return false
	}
	delta := after - before
	const tolerance = 2 * time.Second
	return delta >= max(elapsed-tolerance, 0) && delta <= elapsed+tolerance
}

func validConntrackSample(s ConntrackSample) (map[ConntrackFlowKey]ConntrackFlow, map[string]ConntrackBinding, bool) {
	if !s.Available || s.At.IsZero() || s.Uptime <= 0 || !s.Scope.Valid() ||
		len(s.Bindings) > MaxConntrackBindings || len(s.Flows) > MaxConntrackRows {
		return nil, nil, false
	}
	bindings := make(map[string]ConntrackBinding, len(s.Bindings))
	ips := make(map[netip.Addr]bool, len(s.Bindings))
	for _, b := range s.Bindings {
		if _, found := bindings[b.MAC]; found || ips[b.IP] || !s.Scope.Accepts(b) {
			return nil, nil, false
		}
		bindings[b.MAC], ips[b.IP] = b, true
	}
	flows := make(map[ConntrackFlowKey]ConntrackFlow, len(s.Flows))
	for _, f := range s.Flows {
		binding, bound := bindings[f.Binding.MAC]
		if _, found := flows[f.Key]; found || f.Key == (ConntrackFlowKey{}) || !bound || binding != f.Binding {
			return nil, nil, false
		}
		flows[f.Key] = f
	}
	return flows, bindings, true
}

func cloneConntrackSample(s ConntrackSample) ConntrackSample {
	s.Bindings = append([]ConntrackBinding(nil), s.Bindings...)
	s.Flows = append([]ConntrackFlow(nil), s.Flows...)
	return s
}
