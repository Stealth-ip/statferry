package routeros

import (
	"context"
	"crypto/hmac"
	"crypto/rand"
	"crypto/sha256"
	"errors"
	"fmt"
	"io"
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
const conntrackBindingMaxAge = 5 * time.Second
const conntrackWriteBudget = 64 << 10
const conntrackReadBudget = (512 << 10) - conntrackWriteBudget
const conntrackCommandCap = 20 // including login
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
// existing FDB VLAN membership and current or complete configured main-table
// ARP for the same MAC/IP.
// Conflicting or duplicate evidence is excluded without substituting DHCP.
func makeConntrackInput(sample telemetry.Sample, arp, leases []telemetry.ClientObservation, wan string, vlan int) (conntrackInput, bool) {
	input := conntrackInput{at: sample.ObservedAt, scope: telemetry.ConntrackScope{LAN: sample.LANAssociation, WANInterface: wan, NativeVLAN: vlan}}
	now := time.Now()
	if input.at.IsZero() || now.Before(input.at) || now.Sub(input.at) > conntrackBindingMaxAge || !sample.LANAssociation.Valid() || len(arp) == 0 {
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
	configured := map[pair]int{}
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
		if !a.ObservedAt.Before(input.at) && !a.ObservedAt.After(now) && now.Sub(a.ObservedAt) <= conntrackBindingMaxAge {
			switch a.State {
			case telemetry.ClientCurrent:
				current[p]++
			case telemetry.ClientConfiguredBinding:
				configured[p]++
			}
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
			continue
		}
		// A complete permanent ARP assignment may bind an independently
		// observed FDB MAC to an address for accounting. Keep the ordinary
		// display IP untouched, and exclude any conflict with that IP or
		// another visible client's display IP (including DHCP enrichment).
		ip := byMAC[w.MAC]
		p = pair{w.MAC, ip}
		b.IP, b.Evidence = ip, telemetry.ConntrackConfigured
		ownIP := w.IPv4.IsValid() && w.IPv4 == ip
		leaseConflict := false
		// Existing bridge-scoped current DHCP observations are used only
		// to reject contradictions, not to establish configured evidence.
		// Conflicts can leave a normal display IP blank.
		for _, lease := range leases {
			if lease.Source == telemetry.ClientSourceDHCP && lease.State == telemetry.ClientCurrent &&
				(lease.MAC == b.MAC && lease.IP != b.IP || lease.IP == b.IP && lease.MAC != b.MAC) {
				leaseConflict = true
				break
			}
		}
		if !leaseConflict && input.scope.Accepts(b) && !badMAC[w.MAC] && !badIP[ip] && macs[w.MAC] == 1 &&
			configured[p] == 1 && seen[p] == 1 &&
			(!w.IPv4.IsValid() && ips[ip] == 0 || ownIP && ips[ip] == 1) {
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
		now.Sub(input.at) > conntrackBindingMaxAge ||
		len(input.bindings) == 0 || len(input.bindings) > telemetry.MaxConntrackBindings {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	ctx, cancel := context.WithTimeout(parent, min(c.polling.Timeout, 2*time.Second))
	defer cancel()
	connection, stop, err := c.openConnectionBudget(ctx, conntrackReadBudget, func(w io.Writer) io.Writer {
		return &conntrackCommandWriter{writer: w, remaining: conntrackCommandCap, bytes: conntrackWriteBudget}
	})
	if err != nil {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	defer func() { stop(); _ = connection.conn.Close() }()

	sample, err := r.sample(connection.session, input)
	if err != nil || ctx.Err() != nil || time.Since(input.at) > conntrackBindingMaxAge {
		return telemetry.ConntrackSample{}, errConntrackEvidence
	}
	return sample, nil
}

type conntrackOffload struct {
	packets, bytes uint64
}

func (s session) conntrackCount(filters ...string) (int, error) {
	args := append([]string{conntrackPath, "=count-only="}, filters...)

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

func routedToWAN(routes []activeRoute, destination netip.Addr, wan string) (bool, bool) {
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
	return match, count == 1
}

type conntrackFilters struct {
	binding  telemetry.ConntrackBinding
	protocol string
}

// Sequential API query stack: collapse the exact IP alternatives, collapse
// the protocol alternatives, then AND every fixed scope predicate. There is
// no broad fallback and the request remains bounded by the binding cap.
func conntrackBatchWords(bindings []telemetry.ConntrackBinding) []string {
	var words []string
	for _, b := range bindings {
		words = append(words, "?src-address="+b.IP.String())
	}
	if len(bindings) > 1 {
		words = append(words, "?#"+strings.Repeat("|", len(bindings)-1))
	}
	// RouterOS API documents a missing projected property as having no
	// value. Restrict count AND data to unmarked flows, including that
	// exact absence predicate; an explicitly marked reply is invalid.
	words = append(words, "?protocol=tcp", "?protocol=udp", "?#|", "?-connection-mark", "?connection-mark=no-mark", "?connection-mark=", "?#||")
	fixed := []string{"?srcnat=true", "?dstnat=false", "?confirmed=true", "?seen-reply=true", "?fasttrack=false", "?hw-offload=false", "?expected=false", "?dying=false", "?uses-helper=false"}
	words = append(words, fixed...)
	return append(words, "?#"+strings.Repeat("&", len(fixed)+2))
}

type conntrackCommandWriter struct {
	writer           io.Writer
	remaining, bytes int
}

func (w *conntrackCommandWriter) Write(p []byte) (int, error) {
	if w.remaining <= 0 || len(p) > w.bytes {
		return 0, errConntrackEvidence
	}
	w.remaining--
	w.bytes -= len(p)
	return w.writer.Write(p)
}

func (r conntrackReader) sample(s session, input conntrackInput) (telemetry.ConntrackSample, error) {
	fail := func() (telemetry.ConntrackSample, error) { return telemetry.ConntrackSample{}, errConntrackEvidence }
	if !input.scope.Valid() || len(input.bindings) == 0 || len(input.bindings) > telemetry.MaxConntrackBindings || r.key == ([32]byte{}) {
		return fail()
	}
	if _, ok := s.conn.(*conntrackCommandWriter); !ok {
		s.conn = &conntrackCommandWriter{writer: s.conn, remaining: conntrackCommandCap - 1, bytes: conntrackWriteBudget}
	}
	started := time.Now()
	macs, ips := map[string]bool{}, map[netip.Addr]telemetry.ConntrackBinding{}
	for _, b := range input.bindings {
		if !input.scope.Accepts(b) || macs[b.MAC] || ips[b.IP].MAC != "" {
			return fail()
		}
		macs[b.MAC], ips[b.IP] = true, b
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
	ids := map[string]bool{}
	keys := map[telemetry.ConntrackFlowKey]bool{}
	words := conntrackBatchWords(input.bindings)
	rowsRead, err := s.conntrackCount(words...)
	if err != nil || rowsRead > telemetry.MaxConntrackRows {
		return fail()
	}
	if rowsRead > 0 {
		args := append([]string{conntrackPath, conntrackProjection}, words...)
		if err := writeSentence(s.conn, args...); err != nil {
			return fail()
		}
		invalid := false
		err = s.readConntrackRows(rowsRead, func(fields map[string]string) {
			ip, err := netip.ParseAddr(fields["src-address"])
			binding, ok := ips[ip]
			protocol := fields["protocol"]
			filter := conntrackFilters{binding, protocol}
			id, validID := canonicalConntrackID(fields[".id"])
			if err != nil || !ok || !rowInQuery(fields, filter) || !validID || ids[id] {
				invalid = true
				return
			}
			ids[id] = true
			flow, status := r.flow(fields, filter, input.scope, routes)
			switch status {
			case conntrackInvalid:
				invalid = true
			case conntrackExcluded: // Well-formed but independently outside WAN scope.
			case conntrackEligible:
				if keys[flow.Key] {
					invalid = true
					return
				}
				keys[flow.Key] = true
				flows = append(flows, flow)
			}
		})
		if err != nil || invalid {
			return fail()
		}
	}
	if !s.confirmConntrackBindings(input.scope, input.bindings) {
		return fail()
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
	if err != nil || end == nil || end.Uptime < resources.Uptime || end.Uptime-resources.Uptime > time.Since(started)+2*time.Second {
		return fail()
	}
	// Reconfirm the route/address boundary after the observations.
	endRoutes := s.discoveryRoutes()
	if !exactMainScope(endRoutes, input.scope) || s.wanLease(input.scope.WANInterface) != input.scope.WANPrefix || !slices.Equal(routes, endRoutes) || s.readLANHostPrefix(input.scope.LAN.Bridge) != input.scope.LAN {
		return fail()
	}
	return telemetry.ConntrackSample{
		At: time.Now(), Uptime: end.Uptime, Scope: input.scope, Available: true,
		Bindings: slices.Clone(input.bindings), Flows: flows,
	}, nil
}

func bindingEvidenceMatches(state telemetry.ClientState, evidence telemetry.ConntrackBindingEvidence) bool {
	return state == telemetry.ClientCurrent && evidence == telemetry.ConntrackReachable ||
		state == telemetry.ClientConfiguredBinding && evidence == telemetry.ConntrackConfigured
}

// A separate sampler must not charge a reused local IP after the candidate
// poll. Verify exactly one matching typed main-bridge ARP binding by its
// already eligible address; do not fetch unrelated client records here.
func (s session) confirmConntrackBindings(scope telemetry.ConntrackScope, bindings []telemetry.ConntrackBinding) bool {
	if len(bindings) == 0 || len(bindings) > telemetry.MaxConntrackBindings {
		return false
	}
	args := []string{"/ip/arp/print", "=.proplist=address,mac-address,interface,vrf,status,complete,disabled,invalid,published"}
	expected := make(map[netip.Addr]telemetry.ConntrackBinding, len(bindings))
	for _, b := range bindings {
		if !scope.Accepts(b) || expected[b.IP].MAC != "" {
			return false
		}
		expected[b.IP] = b
		args = append(args, "?address="+b.IP.String())
	}
	if len(bindings) > 1 {
		args = append(args, "?#"+strings.Repeat("|", len(bindings)-1))
	}
	args = append(args, "?interface="+scope.LAN.Bridge, "?vrf=main", "?#&&")
	if err := writeSentence(s.conn, args...); err != nil {
		return false
	}
	valid := true
	seen := map[netip.Addr]bool{}
	err := s.readConntrackRows(len(bindings), func(fields map[string]string) {
		a, ok := arpObservation(fields, time.Now())
		b, known := expected[a.IP]
		if !ok || !known || seen[a.IP] || !bindingEvidenceMatches(a.State, b.Evidence) || a.MAC != b.MAC ||
			a.Interface != scope.LAN.Bridge || a.VRF != "main" || !explicitFlag(fields["complete"], true) ||
			!explicitFlag(fields["disabled"], false) || !explicitFlag(fields["invalid"], false) || !explicitFlag(fields["published"], false) {
			valid = false
			return
		}
		seen[a.IP] = true
	})
	return err == nil && valid && len(seen) == len(bindings)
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
	return (filter.protocol == "tcp" || filter.protocol == "udp") && fields["src-address"] == filter.binding.IP.String() && fields["protocol"] == filter.protocol &&
		explicitFlag(fields["srcnat"], true) && explicitFlag(fields["dstnat"], false) &&
		explicitFlag(fields["confirmed"], true) && explicitFlag(fields["seen-reply"], true) &&
		explicitFlag(fields["fasttrack"], false) && explicitFlag(fields["hw-offload"], false) &&
		explicitFlag(fields["expected"], false) && explicitFlag(fields["dying"], false) && explicitFlag(fields["uses-helper"], false) &&
		(fields["connection-mark"] == "" || fields["connection-mark"] == "no-mark")
}

func conntrackAddressPort(address, port string) (netip.AddrPort, bool) {
	ip, ipErr := netip.ParseAddr(address)
	p, portErr := strconv.ParseUint(port, 10, 16)
	if ipErr != nil || !ip.Is4() || portErr != nil || p == 0 {
		return netip.AddrPort{}, false
	}
	return netip.AddrPortFrom(ip, uint16(p)), true
}

type conntrackDisposition uint8

const (
	conntrackInvalid conntrackDisposition = iota
	conntrackExcluded
	conntrackEligible
)

func canonicalConntrackID(id string) (string, bool) {
	if len(id) < 2 || len(id) > 17 || id[0] != '*' {
		return "", false
	}
	n, err := strconv.ParseUint(id[1:], 16, 64)
	if err != nil {
		return "", false
	}
	return "*" + strings.ToUpper(strconv.FormatUint(n, 16)), true
}

// IANA IPv4 special-use ranges are intentionally excluded, including
// addresses otherwise considered global unicast by netip. Keep this
// conservative first external scope; WAN-connected addresses are excluded
// separately by the exact measured WAN prefix.
var conntrackSpecialIPv4 = []netip.Prefix{
	netip.MustParsePrefix("0.0.0.0/8"), netip.MustParsePrefix("100.64.0.0/10"),
	netip.MustParsePrefix("192.0.0.0/24"), netip.MustParsePrefix("192.0.2.0/24"),
	netip.MustParsePrefix("192.31.196.0/24"), netip.MustParsePrefix("192.52.193.0/24"), netip.MustParsePrefix("192.175.48.0/24"),
	netip.MustParsePrefix("192.88.99.0/24"), netip.MustParsePrefix("198.18.0.0/15"),
	netip.MustParsePrefix("198.51.100.0/24"), netip.MustParsePrefix("203.0.113.0/24"),
	netip.MustParsePrefix("240.0.0.0/4"),
}

func publicConntrackDestination(ip netip.Addr) bool {
	if !ip.Is4() || !ip.IsGlobalUnicast() || ip.IsPrivate() {
		return false
	}
	for _, p := range conntrackSpecialIPv4 {
		if p.Contains(ip) {
			return false
		}
	}
	return true
}

func (r conntrackReader) flow(fields map[string]string, filter conntrackFilters, scope telemetry.ConntrackScope, routes []activeRoute) (telemetry.ConntrackFlow, conntrackDisposition) {
	var flow telemetry.ConntrackFlow
	if !rowInQuery(fields, filter) || !scope.Accepts(filter.binding) {
		return flow, conntrackInvalid
	}
	for _, name := range []string{"fasttrack", "hw-offload", "expected", "dying", "uses-helper"} {
		if !explicitFlag(fields[name], false) {
			return flow, conntrackInvalid
		}
	}
	if !explicitFlag(fields["confirmed"], true) || !explicitFlag(fields["seen-reply"], true) {
		return flow, conntrackInvalid
	}
	id, validID := canonicalConntrackID(fields[".id"])
	if !validID {
		return flow, conntrackInvalid
	}
	src, a := conntrackAddressPort(fields["src-address"], fields["src-port"])
	dst, b := conntrackAddressPort(fields["dst-address"], fields["dst-port"])
	replySrc, c := conntrackAddressPort(fields["reply-src-address"], fields["reply-src-port"])
	replyDst, d := conntrackAddressPort(fields["reply-dst-address"], fields["reply-dst-port"])
	if !a || !b || !c || !d || src.Addr() != filter.binding.IP || dst != replySrc {
		return flow, conntrackInvalid
	}
	for _, name := range []string{"orig-fasttrack-bytes", "repl-fasttrack-bytes", "orig-fasttrack-packets", "repl-fasttrack-packets"} {
		if n, err := strconv.ParseUint(fields[name], 10, 64); err != nil || n != 0 {
			return flow, conntrackInvalid
		}
	}
	for name, counter := range map[string]*uint64{"orig-bytes": &flow.Upload, "repl-bytes": &flow.Download,
		"orig-packets": &flow.UploadPkts, "repl-packets": &flow.DownloadPkts} {
		n, err := strconv.ParseUint(fields[name], 10, 64)
		if err != nil {
			return telemetry.ConntrackFlow{}, conntrackInvalid
		}
		*counter = n
	}
	if replyDst.Addr() != scope.WANPrefix.Addr() || scope.WANPrefix.Contains(dst.Addr()) ||
		scope.LAN.IPv4.Contains(dst.Addr()) || !publicConntrackDestination(dst.Addr()) {
		return telemetry.ConntrackFlow{}, conntrackExcluded
	}
	viaWAN, knownRoute := routedToWAN(routes, dst.Addr(), scope.WANInterface)
	if !knownRoute {
		return telemetry.ConntrackFlow{}, conntrackInvalid
	}
	if !viaWAN {
		return telemetry.ConntrackFlow{}, conntrackExcluded
	}
	// Raw tuple retained only while parsing this row. The process-local HMAC
	// includes the RouterOS connection identifier and BOTH original/reply
	// tuples, reducing accidental reuse compared with an IP-only key.
	mac := hmac.New(sha256.New, r.key[:])
	fmt.Fprintf(mac, "%s\x00%s\x00%s\x00%s\x00%s\x00%s", id, filter.protocol, src, dst, replySrc, replyDst)
	copy(flow.Key[:], mac.Sum(nil))
	flow.Binding = filter.binding
	return flow, conntrackEligible
}
