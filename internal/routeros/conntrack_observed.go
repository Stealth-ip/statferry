package routeros

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"

	"statferry/internal/telemetry"
)

// This private sampler is not wired into the runtime until controller-native
// LAN matching is independently verified. It only uses the existing verified
// read-only RouterOS session. A fresh separate session bounds total bytes and
// isolates denial, deadline and parser failures from normal telemetry.
const conntrackPath = "/ip/firewall/connection/print"
const conntrackProjection = "=.proplist=.id,protocol,src-address,src-port,dst-address,dst-port,reply-src-address,reply-src-port,reply-dst-address,reply-dst-port,srcnat,dstnat,fasttrack,hw-offload,expected,confirmed,dying,uses-helper,seen-reply,connection-mark,orig-bytes,repl-bytes,orig-packets,repl-packets,orig-fasttrack-bytes,repl-fasttrack-bytes,orig-fasttrack-packets,repl-fasttrack-packets"

type conntrackReader struct {
	key [32]byte
}

func newConntrackReader() (conntrackReader, error) {
	var r conntrackReader
	_, err := rand.Read(r.key[:])
	return r, err
}

// conntrackInput is an ephemeral, same-source candidate set. The FDB and ARP
// candidates must come from the existing current compact bridge poll, not
// configured guest addresses or controller-supplied client rows.
type conntrackInput struct {
	at       time.Time
	scope    telemetry.ConntrackScope
	bindings []telemetry.ConntrackBinding
}

// makeConntrackInput does not create any client row. A binding requires
// existing FDB VLAN membership and current main-table ARP for the same MAC/IP.
// Conflicting or duplicate evidence is excluded without substituting DHCP.
func makeConntrackInput(sample telemetry.Sample, arp []telemetry.ClientObservation, wan string, vlan int) (conntrackInput, bool) {
	input := conntrackInput{at: sample.ObservedAt, scope: telemetry.ConntrackScope{LAN: sample.LANAssociation, WANInterface: wan, NativeVLAN: vlan}}
	if input.at.IsZero() || !sample.LANAssociation.Valid() || len(arp) == 0 {
		return conntrackInput{}, false
	}
	wanCount := 0
	for _, iface := range sample.Interfaces {
		if iface.Name == wan {
			wanCount++
			if iface.LinkState == telemetry.LinkUp {
				input.scope.WANPrefix = iface.WANLease
			}
		}
	}
	if wanCount != 1 || !input.scope.Valid() {
		return conntrackInput{}, false
	}
	// Mark conflicts across the bridge's main-table observations, including
	// non-current ARP evidence. Do not use a stale alias to select a client.
	type pair struct {
		mac string
		ip  netip.Addr
	}
	byMAC := map[string]netip.Addr{}
	byIP := map[netip.Addr]string{}
	badMAC := map[string]bool{}
	badIP := map[netip.Addr]bool{}
	current := map[pair]int{}
	seen := map[pair]int{}
	for _, a := range arp {
		if a.Source != telemetry.ClientSourceARP || a.Interface != input.scope.LAN.Bridge || a.VRF != "main" || !a.IP.Is4() || a.MAC == "" {
			continue
		}
		p := pair{a.MAC, a.IP}
		seen[p]++
		if previous, exists := byMAC[a.MAC]; exists && previous != a.IP {
			badMAC[a.MAC] = true
		}
		if previous, exists := byIP[a.IP]; exists && previous != a.MAC {
			badIP[a.IP] = true
		}
		byMAC[a.MAC], byIP[a.IP] = a.IP, a.MAC
		if a.State == telemetry.ClientCurrent && !a.ObservedAt.Before(input.at) {
			current[p]++
		}
	}
	macs := map[string]int{}
	ips := map[netip.Addr]int{}
	for _, w := range sample.WiredClients {
		macs[w.MAC]++
		if w.IPv4.Is4() {
			ips[w.IPv4]++
		}
	}
	for _, w := range sample.WiredClients {
		b := telemetry.ConntrackBinding{MAC: w.MAC, Interface: w.Interface, IP: w.IPv4, VLAN: w.VLAN}
		p := pair{w.MAC, w.IPv4}
		if input.scope.Accepts(b) && !badMAC[w.MAC] && !badIP[w.IPv4] && macs[w.MAC] == 1 &&
			ips[w.IPv4] == 1 && current[p] == 1 && seen[p] == 1 {
			input.bindings = append(input.bindings, b)
		}
	}
	if len(input.bindings) > telemetry.MaxConntrackBindings {
		return conntrackInput{}, false
	}
	slices.SortFunc(input.bindings, func(a, b telemetry.ConntrackBinding) int { return strings.Compare(a.MAC, b.MAC) })
	return input, true
}

var errConntrackEvidence = errors.New("conntrack observed evidence unavailable")

// Poll is deliberately separate from the normal collector and should only
// be called once a future native-network verification gate has succeeded.
// It returns no partial sample on any failure. It does not persist or log
// raw rows, destination addresses, ports or client identity.
func (r conntrackReader) poll(parent context.Context, c *Collector, input conntrackInput) (telemetry.ConntrackSample, error) {
	now := time.Now()
	if !input.scope.Valid() || input.at.IsZero() || now.Before(input.at) ||
		now.Sub(input.at) > min(2*c.polling.Interval+c.polling.Timeout, 30*time.Second) ||
		len(input.bindings) == 0 || len(input.bindings) > telemetry.MaxConntrackBindings {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	ctx, cancel := context.WithTimeout(parent, min(c.polling.Timeout, 30*time.Second))
	defer cancel()
	s, close, err := c.openSession(ctx)
	if err != nil {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	defer close()
	sample, err := r.sample(s, input)
	if err != nil || ctx.Err() != nil {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	return sample, nil
}

type conntrackOffload struct {
	packets, bytes uint64
}

func (s session) conntrackCount(filters ...string) (int, error) {
	args := append([]string{conntrackPath, "=count-only="}, filters...)
	if len(filters) > 1 {
		args = append(args, "?#"+strings.Repeat("&", len(filters)-1))
	}
	if err := writeSentence(s.conn, args...); err != nil {
		return 0, errConntrackEvidence
	}
	words, err := readSentence(s.reader)
	if err != nil || len(words) != 2 || words[0] != "!done" {
		return 0, errConntrackEvidence
	}
	fields, ok := properties(words[1:])
	n, parseErr := strconv.Atoi(fields["ret"])
	if !ok || parseErr != nil || n < 0 || n > telemetry.MaxConntrackGlobal {
		return 0, errConntrackEvidence
	}
	return n, nil
}

func explicitFlag(value string, want bool) bool {
	if want {
		return value == "true" || value == "yes"
	}
	return value == "false" || value == "no"
}

// Require all scalar metrics explicitly. FastTrack counters may be historical
// nonzero on an inactive router, but cannot advance between the two checks.
func (s session) conntrackOffload() (conntrackOffload, error) {
	var result conntrackOffload
	rows, valid := 0, false
	if err := writeSentence(s.conn, "/ip/settings/print", "=.proplist=ipv4-fasttrack-active,ipv4-fasttrack-packets,ipv4-fasttrack-bytes"); err != nil {
		return result, errConntrackEvidence
	}
	err := s.readTelemetryRows(func(fields map[string]string) {
		rows++
		packets, pErr := strconv.ParseUint(fields["ipv4-fasttrack-packets"], 10, 64)
		bytes, bErr := strconv.ParseUint(fields["ipv4-fasttrack-bytes"], 10, 64)
		valid = explicitFlag(fields["ipv4-fasttrack-active"], false) && pErr == nil && bErr == nil
		result = conntrackOffload{packets, bytes}
	}, true)
	if err != nil || rows != 1 || !valid {
		return conntrackOffload{}, errConntrackEvidence
	}
	for _, filter := range []string{"?fasttrack=true", "?hw-offload=true"} {
		if n, err := s.conntrackCount(filter); err != nil || n != 0 {
			return conntrackOffload{}, errConntrackEvidence
		}
	}
	return result, nil
}

func exactMainScope(routes []activeRoute, scope telemetry.ConntrackScope) bool {
	defaults, connected := 0, 0
	for _, route := range routes {
		switch {
		case route.prefix.Bits() == 0:
			if routeInterface(route.immediateGateway) != scope.WANInterface {
				return false
			}
			defaults++
		case route.prefix.Masked() == scope.LAN.IPv4.Masked():
			if route.immediateGateway != scope.LAN.Bridge {
				return false
			}
			connected++
		}
	}
	return defaults == 1 && connected == 1
}

func routedToWAN(routes []activeRoute, destination netip.Addr, wan string) bool {
	best, count, match := -1, 0, false
	for _, route := range routes {
		if !route.prefix.Contains(destination) || route.prefix.Bits() < best {
			continue
		}
		if route.prefix.Bits() > best {
			best, count = route.prefix.Bits(), 0
		}
		count++
		match = routeInterface(route.immediateGateway) == wan
	}
	return count == 1 && match
}

type conntrackFilters struct {
	binding  telemetry.ConntrackBinding
	protocol string
}

func (f conntrackFilters) words() []string {
	return []string{"?src-address=" + f.binding.IP.String(), "?srcnat=true", "?dstnat=false", "?protocol=" + f.protocol, "?confirmed=true", "?seen-reply=true", "?fasttrack=false", "?hw-offload=false", "?expected=false", "?dying=false", "?uses-helper=false"}
}

func (r conntrackReader) sample(s session, input conntrackInput) (telemetry.ConntrackSample, error) {
	fail := func() (telemetry.ConntrackSample, error) { return telemetry.ConntrackSample{}, errConntrackEvidence }
	if !input.scope.Valid() || len(input.bindings) == 0 || len(input.bindings) > telemetry.MaxConntrackBindings || r.key == ([32]byte{}) {
		return fail()
	}
	macs, ips := map[string]bool{}, map[netip.Addr]bool{}
	for _, b := range input.bindings {
		if !input.scope.Accepts(b) || macs[b.MAC] || ips[b.IP] {
			return fail()
		}
		macs[b.MAC], ips[b.IP] = true, true
	}
	initial, err := s.conntrackCount()
	if err != nil {
		return fail()
	}
	before, err := s.conntrackOffload()
	if err != nil {
		return fail()
	}
	resources, _, err := s.readResources(false, true)
	if err != nil || resources == nil || resources.Uptime <= 0 {
		return fail()
	}
	routes := s.discoveryRoutes()
	if !exactMainScope(routes, input.scope) || s.wanLease(input.scope.WANInterface) != input.scope.WANPrefix {
		return fail()
	}
	flows := make([]telemetry.ConntrackFlow, 0)
	ids := map[telemetry.ConntrackFlowKey]bool{}
	rowsRead := 0
	for _, b := range input.bindings {
		for _, protocol := range []string{"tcp", "udp"} {
			filter := conntrackFilters{b, protocol}
			words := filter.words()
			count, err := s.conntrackCount(words...)
			if err != nil || count > telemetry.MaxConntrackRows-rowsRead {
				return fail()
			}
			if count == 0 {
				continue
			}
			args := append([]string{conntrackPath, conntrackProjection}, words...)
			args = append(args, "?#"+strings.Repeat("&", len(words)-1))
			if err := writeSentence(s.conn, args...); err != nil {
				return fail()
			}
			n := 0
			invalid := false
			err = s.readConntrackRows(count, func(fields map[string]string) {
				n++
				if n > count || !rowInQuery(fields, filter) {
					invalid = true
					return
				}
				flow, ok := r.flow(fields, filter, input.scope, routes)
				if !ok {
					// Unsupported/ambiguous matching row makes this sample
					// unavailable; never turn unknown bytes into measured zero.
					invalid = true
					return
				}
				if ids[flow.Key] {
					invalid = true
					return
				}
				ids[flow.Key] = true
				flows = append(flows, flow)
			})
			if err != nil || invalid || n != count {
				return fail()
			}
			rowsRead += n
		}
	}
	for _, binding := range input.bindings {
		if !s.confirmConntrackBinding(input.scope, binding) {
			return fail()
		}
	}
	after, err := s.conntrackOffload()
	if err != nil || before != after {
		return fail()
	}
	final, err := s.conntrackCount()
	if err != nil || final > telemetry.MaxConntrackGlobal || rowsRead > initial || rowsRead > final {
		return fail()
	}
	end, _, err := s.readResources(false, true)
	if err != nil || end == nil || end.Uptime < resources.Uptime {
		return fail()
	}
	// Reconfirm the route/address boundary after the observations.
	endRoutes := s.discoveryRoutes()
	if !exactMainScope(endRoutes, input.scope) || s.wanLease(input.scope.WANInterface) != input.scope.WANPrefix || !slices.Equal(routes, endRoutes) {
		return fail()
	}
	return telemetry.ConntrackSample{
		At: time.Now(), Uptime: end.Uptime, Scope: input.scope, Available: true,
		Bindings: slices.Clone(input.bindings), Flows: flows,
	}, nil
}

// A separate sampler must not charge a reused local IP after the candidate
// poll. Verify exactly one reachable current main-bridge ARP row by its
// already eligible address; do not fetch unrelated client records here.
func (s session) confirmConntrackBinding(scope telemetry.ConntrackScope, binding telemetry.ConntrackBinding) bool {
	if !scope.Accepts(binding) {
		return false
	}
	if err := writeSentence(s.conn, "/ip/arp/print", "=.proplist=address,mac-address,interface,vrf,status,complete,disabled,invalid,published",
		"?interface="+scope.LAN.Bridge, "?address="+binding.IP.String(), "?vrf=main", "?#&&"); err != nil {
		return false
	}
	valid := false
	err := s.readConntrackRows(1, func(fields map[string]string) {
		a, ok := arpObservation(fields, time.Now())
		valid = ok && a.State == telemetry.ClientCurrent && a.MAC == binding.MAC && a.IP == binding.IP &&
			a.Interface == scope.LAN.Bridge && a.VRF == "main" &&
			explicitFlag(fields["complete"], true) && explicitFlag(fields["disabled"], false) &&
			explicitFlag(fields["invalid"], false) && explicitFlag(fields["published"], false)
	})
	return err == nil && valid
}

// Stop at the bounded requested count; a racing/ignored filter that yields
// even one extra sentence invalidates the entire separate read session. Do
// not drain a potentially large table after a count mismatch.
func (s session) readConntrackRows(limit int, accept func(map[string]string)) error {
	if limit < 1 || limit > telemetry.MaxConntrackRows {
		return errConntrackEvidence
	}
	for i := 0; i <= limit; i++ {
		words, err := readSentence(s.reader)
		if err != nil {
			return errConntrackEvidence
		}
		if words[0] == "!done" {
			if i != limit {
				return errConntrackEvidence
			}
			return nil
		}
		if words[0] != "!re" || i == limit {
			return errConntrackEvidence
		}
		fields, ok := properties(words[1:])
		if !ok {
			return errConntrackEvidence
		}
		accept(fields)
	}
	return errConntrackEvidence
}

func rowInQuery(fields map[string]string, filter conntrackFilters) bool {
	return fields["src-address"] == filter.binding.IP.String() && fields["protocol"] == filter.protocol &&
		explicitFlag(fields["srcnat"], true) && explicitFlag(fields["dstnat"], false) &&
		explicitFlag(fields["confirmed"], true) && explicitFlag(fields["seen-reply"], true) &&
		explicitFlag(fields["fasttrack"], false) && explicitFlag(fields["hw-offload"], false) &&
		explicitFlag(fields["expected"], false) && explicitFlag(fields["dying"], false) && explicitFlag(fields["uses-helper"], false)
}

func conntrackAddressPort(address, port string) (netip.AddrPort, bool) {
	ip, ipErr := netip.ParseAddr(address)
	p, portErr := strconv.ParseUint(port, 10, 16)
	if ipErr != nil || !ip.Is4() || !ip.IsGlobalUnicast() || portErr != nil || p == 0 {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip, uint16(p)), true
}

func (r conntrackReader) flow(fields map[string]string, filter conntrackFilters, scope telemetry.ConntrackScope, routes []activeRoute) (telemetry.ConntrackFlow, bool) {
	var flow telemetry.ConntrackFlow
	if !rowInQuery(fields, filter) || !scope.Accepts(filter.binding) {
		return flow, false
	}
	for _, name := range []string{"fasttrack", "hw-offload", "expected", "dying", "uses-helper"} {
		if !explicitFlag(fields[name], false) {
			return flow, false
		}
	}
	if !explicitFlag(fields["confirmed"], true) || !explicitFlag(fields["seen-reply"], true) {
		return flow, false
	}
	if mark, ok := fields["connection-mark"]; !ok || mark != "" && mark != "no-mark" {
		return flow, false
	}
	id := fields[".id"]
	if len(id) < 2 || len(id) > 17 || id[0] != '*' {
		return flow, false
	}
	if _, err := strconv.ParseUint(id[1:], 16, 64); err != nil {
		return flow, false
	}
	src, a := conntrackAddressPort(fields["src-address"], fields["src-port"])
	dst, b := conntrackAddressPort(fields["dst-address"], fields["dst-port"])
	replySrc, c := conntrackAddressPort(fields["reply-src-address"], fields["reply-src-port"])
	replyDst, d := conntrackAddressPort(fields["reply-dst-address"], fields["reply-dst-port"])
	if !a || !b || !c || !d || src.Addr() != filter.binding.IP || dst != replySrc ||
		replyDst.Addr() != scope.WANPrefix.Addr() || scope.LAN.IPv4.Contains(dst.Addr()) ||
		dst.Addr() == scope.WANPrefix.Addr() || !routedToWAN(routes, dst.Addr(), scope.WANInterface) {
		return flow, false
	}
	for _, name := range []string{"orig-fasttrack-bytes", "repl-fasttrack-bytes", "orig-fasttrack-packets", "repl-fasttrack-packets"} {
		if n, err := strconv.ParseUint(fields[name], 10, 64); err != nil || n != 0 {
			return flow, false
		}
	}
	for name, counter := range map[string]*uint64{"orig-bytes": &flow.Upload, "repl-bytes": &flow.Download,
		"orig-packets": &flow.UploadPkts, "repl-packets": &flow.DownloadPkts} {
		n, err := strconv.ParseUint(fields[name], 10, 64)
		if err != nil {
			return telemetry.ConntrackFlow{}, false
		}
		*counter = n
	}
	// Raw tuple retained only while parsing this row. The process-local HMAC
	// includes the RouterOS connection identifier and BOTH original/reply
	// tuples, reducing accidental reuse compared with an IP-only key.
	mac := hmac.New(sha256.New, r.key[:])
	fmt.Fprintf(mac, "%s\x00%s\x00%s\x00%s\x00%s\x00%s", id, filter.protocol, src, dst, replySrc, replyDst)
	copy(flow.Key[:], mac.Sum(nil))
	flow.Binding = filter.binding
	return flow, true
}
