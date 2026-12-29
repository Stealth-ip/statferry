package routeros

import (
	"bufio"
	"bytes"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"testing"
	"time"

	"statferry/internal/telemetry"
)

func observedInput() conntrackInput {
	scope := telemetry.ConntrackScope{
		LAN:          telemetry.LANAssociation{Bridge: "bridge", IPv4: netip.MustParsePrefix("192.0.2.1/24")},
		WANInterface: "wan", WANPrefix: netip.MustParsePrefix("198.51.100.2/24"), NativeVLAN: 1,
	}
	return conntrackInput{at: time.Now(), scope: scope, bindings: []telemetry.ConntrackBinding{{MAC: "02:00:00:00:00:01", IP: netip.MustParseAddr("192.0.2.10"), Interface: "ether2", VLAN: 1}}}
}

func observedRow() map[string]string {
	return map[string]string{
		".id": "*10", "protocol": "tcp", "src-address": "192.0.2.10", "src-port": "49152",
		"dst-address": "8.8.8.8", "dst-port": "443", "reply-src-address": "8.8.8.8", "reply-src-port": "443",
		"reply-dst-address": "198.51.100.2", "reply-dst-port": "49152",
		"srcnat": "true", "dstnat": "false", "fasttrack": "false", "hw-offload": "false", "expected": "false", "confirmed": "true",
		"dying": "false", "uses-helper": "false", "seen-reply": "true", "connection-mark": "no-mark",
		"orig-bytes": "1000", "repl-bytes": "2000", "orig-packets": "10", "repl-packets": "20",
		"orig-fasttrack-bytes": "0", "repl-fasttrack-bytes": "0", "orig-fasttrack-packets": "0", "repl-fasttrack-packets": "0",
	}
}

func observedRoutes() []activeRoute {
	return []activeRoute{{netip.MustParsePrefix("0.0.0.0/0"), "198.51.100.1%wan"}, {netip.MustParsePrefix("192.0.2.0/24"), "bridge"}}
}

func TestConntrackObservedFlowStrictNATAndScope(t *testing.T) {
	input := observedInput()
	f := conntrackFilters{input.bindings[0], "tcp"}
	r := conntrackReader{key: [32]byte{1}}
	row := observedRow()
	got, ok := r.flow(row, f, input.scope, observedRoutes())
	if ok != conntrackEligible || got.Binding != f.binding || got.Upload != 1000 || got.Download != 2000 || got.Key == (telemetry.ConntrackFlowKey{}) {
		t.Fatal("valid SNAT flow rejected")
	}
	row["orig-bytes"] = "1500"
	again, ok := r.flow(row, f, input.scope, observedRoutes())
	if ok != conntrackEligible || again.Key != got.Key {
		t.Fatal("counter change affected flow identifier")
	}
	row["reply-dst-port"] = "49153"
	again, ok = r.flow(row, f, input.scope, observedRoutes())
	if ok != conntrackEligible || again.Key == got.Key {
		t.Fatal("translated port change did not change flow identity")
	}
	for _, tc := range []struct{ key, value string }{
		{"src-address", "192.0.2.11"}, {"reply-dst-address", "198.51.100.3"}, {"reply-src-address", "8.8.8.9"},
		{"dst-address", "192.0.2.20"}, {"dst-port", "0"}, {"src-port", "65536"}, {"fasttrack", "true"}, {"hw-offload", "true"},
		{"expected", "true"}, {"confirmed", "false"}, {"dying", "true"}, {"uses-helper", "true"}, {"seen-reply", "false"},
		{"connection-mark", "routed-other"}, {"orig-fasttrack-bytes", "1"}, {"repl-fasttrack-packets", "1"}, {"orig-bytes", "-1"}, {"repl-packets", "bad"},
	} {
		t.Run(tc.key+"-"+tc.value, func(t *testing.T) {
			m := observedRow()
			m[tc.key] = tc.value
			if _, disposition := r.flow(m, f, input.scope, observedRoutes()); disposition == conntrackEligible {
				t.Fatal("ineligible flow accepted")
			}
		})
	}
	m := observedRow()
	delete(m, "hw-offload")
	if _, disposition := r.flow(m, f, input.scope, observedRoutes()); disposition == conntrackEligible {
		t.Fatal("unknown offload status accepted")
	}
	routes := append(observedRoutes(), activeRoute{netip.MustParsePrefix("8.8.8.0/24"), "other"})
	if _, disposition := r.flow(observedRow(), f, input.scope, routes); disposition != conntrackExcluded {
		t.Fatal("wrong longest route accepted")
	}
	routes = append(observedRoutes(), activeRoute{netip.MustParsePrefix("8.8.8.0/24"), "wan"}, activeRoute{netip.MustParsePrefix("8.8.8.0/24"), "other"})
	if _, disposition := r.flow(observedRow(), f, input.scope, routes); disposition != conntrackInvalid {
		t.Fatal("ambiguous route accepted")
	}
}

func TestConntrackInputNeedsFreshUniqueFDBAndARP(t *testing.T) {
	x := observedInput()
	b := x.bindings[0]
	sample := telemetry.Sample{ObservedAt: x.at, LANAssociation: x.scope.LAN, Interfaces: []telemetry.Interface{{Name: "wan", WANLease: x.scope.WANPrefix, LinkState: telemetry.LinkUp}}, WiredClients: []telemetry.WiredClient{{MAC: b.MAC, IPv4: b.IP, Interface: b.Interface, VLAN: b.VLAN}}}
	arp := telemetry.ClientObservation{Source: telemetry.ClientSourceARP, ObservedAt: x.at, IP: b.IP, MAC: b.MAC, State: telemetry.ClientCurrent, Interface: x.scope.LAN.Bridge, VRF: "main"}
	input, ok := makeConntrackInput(sample, []telemetry.ClientObservation{arp}, nil, "wan", 1)
	if !ok || len(input.bindings) != 1 || input.bindings[0] != b {
		t.Fatal("valid binding lost")
	}
	for _, other := range []telemetry.ClientObservation{
		{Source: telemetry.ClientSourceDHCP, ObservedAt: x.at, IP: b.IP, MAC: b.MAC, State: telemetry.ClientCurrent, Interface: x.scope.LAN.Bridge, VRF: "main"},
		{Source: telemetry.ClientSourceARP, ObservedAt: x.at, IP: b.IP, MAC: b.MAC, State: telemetry.ClientStale, Interface: x.scope.LAN.Bridge, VRF: "main"},
		{Source: telemetry.ClientSourceARP, ObservedAt: x.at.Add(time.Minute), IP: b.IP, MAC: b.MAC, State: telemetry.ClientCurrent, Interface: x.scope.LAN.Bridge, VRF: "main"},
		{Source: telemetry.ClientSourceARP, ObservedAt: x.at.Add(-time.Second), IP: b.IP, MAC: b.MAC, State: telemetry.ClientCurrent, Interface: x.scope.LAN.Bridge, VRF: "main"},
	} {
		input, _ := makeConntrackInput(sample, []telemetry.ClientObservation{other}, nil, "wan", 1)
		if len(input.bindings) != 0 {
			t.Fatal("unconfirmed binding accepted")
		}
	}
	conflict := arp
	conflict.MAC = "02:00:00:00:00:02"
	input, _ = makeConntrackInput(sample, []telemetry.ClientObservation{arp, conflict}, nil, "wan", 1)
	if len(input.bindings) != 0 {
		t.Fatal("conflicting ARP accepted")
	}
	input, _ = makeConntrackInput(sample, []telemetry.ClientObservation{arp, arp}, nil, "wan", 1)
	if len(input.bindings) != 0 {
		t.Fatal("duplicate ARP accepted")
	}
	input, _ = makeConntrackInput(sample, []telemetry.ClientObservation{arp}, nil, "wan", 2)
	if len(input.bindings) != 0 {
		t.Fatal("wrong native VLAN accepted")
	}
}

func TestConntrackSampleExactReadOnlyQueryAndCaps(t *testing.T) {
	for _, scenario := range []string{"complete", "omitted-mark", "marked-reply", "global-cap", "fasttrack-active", "fasttrack-count", "hw-count", "row-cap", "wrong-row", "extra-row", "offload-changed", "arp-changed", "route-changed", "denied", "duplicate-raw-id", "valid-excluded", "LAN-host-changed"} {
		t.Run(scenario, func(t *testing.T) {
			input := observedInput()
			r := conntrackReader{key: [32]byte{1}}
			var replies, commands bytes.Buffer
			var expected [][]string
			add := func(cmd []string, rows ...[]string) {
				expected = append(expected, cmd)
				for _, words := range rows {
					if err := writeSentence(&replies, words...); err != nil {
						t.Fatal(err)
					}
				}
			}
			count := func(n int, filters ...string) {
				cmd := append([]string{conntrackPath, "=count-only="}, filters...)

				add(cmd, []string{"!done", "=ret=" + strconv.Itoa(n)})
			}
			offload := func(active bool, bytes int, f, h int) {
				add([]string{"/ip/settings/print", "=.proplist=ipv4-fasttrack-active,ipv4-fasttrack-packets,ipv4-fasttrack-bytes"},
					[]string{"!re", "=ipv4-fasttrack-active=" + strconv.FormatBool(active), "=ipv4-fasttrack-packets=10", "=ipv4-fasttrack-bytes=" + strconv.Itoa(bytes)}, []string{"!done"})
				if active {
					return
				}
				count(f, "?fasttrack=true")
				if f != 0 {
					return
				}
				count(h, "?hw-offload=true")
			}
			resources := func() {
				add([]string{"/system/resource/print", "=.proplist=cpu-load,total-memory,free-memory,uptime"}, []string{"!re", "=cpu-load=1", "=total-memory=4096", "=free-memory=2048", "=uptime=1h"}, []string{"!done"})
			}
			routes := func(changed bool) {
				gateway := "198.51.100.1%wan"
				if changed {
					gateway = "198.51.100.1%other"
				}
				add([]string{"/ip/route/print", "?active=true", "?routing-table=main", "=.proplist=dst-address,active,routing-table,immediate-gw"},
					[]string{"!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw=" + gateway},
					[]string{"!re", "=dst-address=192.0.2.0/24", "=active=true", "=routing-table=main", "=immediate-gw=bridge"}, []string{"!done"})
			}
			lease := func() {
				add([]string{"/ip/dhcp-client/print", "=.proplist=interface,status,disabled,address", "?interface=wan"},
					[]string{"!re", "=interface=wan", "=status=bound", "=disabled=false", "=address=198.51.100.2/24"}, []string{"!done"})
			}
			arp := func(changed bool) {
				mac := "02:00:00:00:00:01"
				if changed {
					mac = "02:00:00:00:00:02"
				}
				add([]string{"/ip/arp/print", "=.proplist=address,mac-address,interface,vrf,status,complete,disabled,invalid,published", "?address=192.0.2.10", "?interface=bridge", "?vrf=main", "?#&&"},
					[]string{"!re", "=address=192.0.2.10", "=mac-address=" + mac, "=interface=bridge", "=vrf=main", "=status=reachable", "=complete=true", "=disabled=false", "=invalid=false", "=published=false"}, []string{"!done"})
			}
			filter := []string{"?src-address=192.0.2.10", "?protocol=tcp", "?protocol=udp", "?#|", "?-connection-mark", "?connection-mark=no-mark", "?connection-mark=", "?#||", "?srcnat=true", "?dstnat=false", "?confirmed=true", "?seen-reply=true", "?fasttrack=false", "?hw-offload=false", "?expected=false", "?dying=false", "?uses-helper=false", "?#&&&&&&&&&&&"}
			if scenario == "global-cap" {
				count(4097)
			} else {
				count(5)
				f, h := 0, 0
				if scenario == "fasttrack-count" {
					f = 1
				}
				if scenario == "hw-count" {
					h = 1
				}
				offload(scenario == "fasttrack-active", 100, f, h)
				if scenario != "fasttrack-active" && f == 0 && h == 0 {
					resources()
					routes(false)
					lease()
					n := 1
					if scenario == "duplicate-raw-id" || scenario == "valid-excluded" {
						n = 2
					}
					if scenario == "row-cap" {
						n = 513
					}
					count(n, filter...)
					if n == 1 || n == 2 {
						args := append([]string{conntrackPath, conntrackProjection}, filter...)

						if scenario == "denied" {
							add(args, []string{"!trap"}, []string{"!done"})
						} else {
							row := observedRow()
							if scenario == "omitted-mark" {
								delete(row, "connection-mark")
							}
							if scenario == "marked-reply" {
								row["connection-mark"] = "routed-other"
							}
							if scenario == "wrong-row" {
								row["src-address"] = "192.0.2.99"
							}
							words := []string{"!re"}
							for k, v := range row {
								words = append(words, "="+k+"="+v)
							}
							if scenario == "extra-row" {
								add(args, words, words, []string{"!done"})
							} else if n == 2 {
								second := observedRow()
								second["reply-dst-port"] = "49153"
								second[".id"] = "*0010"
								if scenario == "valid-excluded" {
									second[".id"] = "*11"
									second["dst-address"] = "10.1.1.1"
									second["reply-src-address"] = "10.1.1.1"
								}
								other := []string{"!re"}
								for k, v := range second {
									other = append(other, "="+k+"="+v)
								}
								add(args, words, other, []string{"!done"})
							} else {
								add(args, words, []string{"!done"})
							}
							if scenario != "wrong-row" && scenario != "marked-reply" && scenario != "extra-row" && scenario != "duplicate-raw-id" {
								arp(scenario == "arp-changed")
								if scenario != "arp-changed" {
									after := 100
									if scenario == "offload-changed" {
										after = 101
									}
									offload(false, after, 0, 0)
									if scenario != "offload-changed" {
										count(5)
										resources()
										routes(scenario == "route-changed")
										if scenario != "route-changed" {
											lease()
											ip := "192.0.2.1/24"
											if scenario == "LAN-host-changed" {
												ip = "192.0.2.2/24"
											}
											add([]string{"/ip/address/print", "=.proplist=address,interface,actual-interface,disabled,invalid", "?interface=bridge"}, []string{"!re", "=interface=bridge", "=actual-interface=bridge", "=address=" + ip, "=disabled=false", "=invalid=false"}, []string{"!done"})
										}
									}
								}
							}
						}
					}
				}
			}
			s := session{conn: &commands, reader: bufio.NewReader(&replies)}
			got, err := r.sample(s, input)
			if scenario == "complete" || scenario == "omitted-mark" || scenario == "valid-excluded" {
				if err != nil || !got.Available || len(got.Flows) != 1 || got.Flows[0].Upload != 1000 || got.Flows[0].Download != 2000 {
					t.Fatalf("bad complete sample: %+v %v", got, err)
				}
			} else if err == nil || got.Available || len(got.Flows) != 0 {
				t.Fatal("partial/ambiguous sample accepted")
			}
			reader := bufio.NewReader(&commands)
			for i, want := range expected {
				got, err := readSentence(reader)
				if err != nil || !slices.Equal(want, got) {
					t.Fatalf("query %d mismatch: %v / %v (%v)", i, want, got, err)
				}
			}
			if commands.Len() != 0 || reader.Buffered() != 0 {
				t.Fatal("extra command on unavailable input")
			}
		})
	}
}

func TestConntrackBatchQueryExactORThenAND(t *testing.T) {
	in := observedInput()
	other := in.bindings[0]
	other.IP = netip.MustParseAddr("192.0.2.11")
	other.MAC = "02:00:00:00:00:02"
	in.bindings = append(in.bindings, other)
	query := conntrackBatchWords(in.bindings)
	// Evaluate RouterOS's documented boolean stack for the explicit equality
	// predicates, not an approximation using a broad subnet/source filter.
	matches := func(row map[string]string) bool {
		var stack []bool
		for _, word := range query {
			if strings.HasPrefix(word, "?#") {
				for _, op := range word[2:] {
					if len(stack) < 2 {
						t.Fatal("invalid query stack")
					}
					a, b := stack[len(stack)-2], stack[len(stack)-1]
					stack = stack[:len(stack)-2]
					switch op {
					case '|':
						stack = append(stack, a || b)
					case '&':
						stack = append(stack, a && b)
					default:
						t.Fatal("unsupported operation")
					}
				}
			} else {
				if strings.HasPrefix(word, "?-") {
					_, present := row[word[2:]]
					stack = append(stack, !present)
					continue
				}
				k, v, ok := strings.Cut(word[1:], "=")
				if !ok {
					t.Fatal("not exact equality")
				}
				value, present := row[k]
				stack = append(stack, present && value == v)
			}
		}
		if len(stack) != 1 {
			t.Fatal("unbalanced stack")
		}
		return stack[0]
	}
	row := observedRow()
	if !matches(row) {
		t.Fatal("first selected IP not matched")
	}
	delete(row, "connection-mark")
	if !matches(row) {
		t.Fatal("unmarked omitted property not matched")
	}
	row["connection-mark"] = ""
	if !matches(row) {
		t.Fatal("unmarked empty property not matched")
	}
	row["connection-mark"] = "marked"
	if matches(row) {
		t.Fatal("marked connection matched")
	}
	row["connection-mark"] = "no-mark"
	row["src-address"] = "192.0.2.11"
	row["protocol"] = "udp"
	if !matches(row) {
		t.Fatal("second selected IP and UDP not matched")
	}
	row["src-address"] = "192.0.2.12"
	if matches(row) {
		t.Fatal("unselected IP matched")
	}
	row["src-address"] = "192.0.2.11"
	row["protocol"] = "icmp"
	if matches(row) {
		t.Fatal("unselected protocol matched")
	}
	row["protocol"] = "tcp"
	row["srcnat"] = "false"
	if matches(row) {
		t.Fatal("non-SNAT matched")
	}
	row["srcnat"] = "true"
	row["hw-offload"] = "true"
	if matches(row) {
		t.Fatal("offloaded flow matched")
	}
}

func TestConntrackCommandAndByteCaps(t *testing.T) {
	var b bytes.Buffer
	w := conntrackCommandWriter{writer: &b, remaining: 2, bytes: 5}
	if _, err := w.Write([]byte("12")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("34")); err != nil {
		t.Fatal(err)
	}
	if _, err := w.Write([]byte("5")); err == nil {
		t.Fatal("command cap ignored")
	}
	w = conntrackCommandWriter{writer: &b, remaining: 3, bytes: 1}
	if _, err := w.Write([]byte("12")); err == nil {
		t.Fatal("write byte cap ignored")
	}
	if conntrackReadBudget+conntrackWriteBudget != 512<<10 {
		t.Fatal("incorrect total byte cap")
	}
}

func TestPublicConntrackDestinationExcludesSpecialRanges(t *testing.T) {
	for _, ip := range []string{"0.1.2.3", "10.1.2.3", "172.16.1.1", "192.168.1.1", "100.64.0.1", "127.0.0.1", "169.254.1.1", "192.0.2.1", "198.18.1.1", "198.51.100.1", "203.0.113.1", "224.1.1.1", "240.0.0.1", "255.255.255.255", "2001:db8::1"} {
		if publicConntrackDestination(netip.MustParseAddr(ip)) {
			t.Fatalf("special destination accepted: %s", ip)
		}
	}
	if !publicConntrackDestination(netip.MustParseAddr("8.8.8.8")) {
		t.Fatal("public destination rejected")
	}
}
