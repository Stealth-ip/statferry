package proxmox

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/netip"
	"reflect"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"statferry/internal/config"
)

const lxcConfig = `{"net0":"name=eth0,bridge=vmbr0,hwaddr=02:00:00:00:00:04,ip=192.0.2.2/24,type=veth","net1":"name=eth1,bridge=excluded,hwaddr=02:00:00:00:00:05,type=veth"}`
const lxcModern = `[{"name":"lo","hardware-address":"00:00:00:00:00:00","hwaddr":"00:00:00:00:00:00","ip-addresses":[{"ip-address-type":"inet","ip-address":"127.0.0.1","prefix":8}]},{"name":"eth0","hardware-address":"02:00:00:00:00:04","hwaddr":"02:00:00:00:00:04","inet":"198.51.100.77/24","inet6":"fe80::4/64","ip-addresses":[{"ip-address-type":"inet","ip-address":"198.51.100.77","prefix":24},{"ip-address-type":"inet6","ip-address":"2001:db8::4","prefix":64},{"ip-address-type":"inet6","ip-address":"fe80::4","prefix":64}]},{"name":"eth1","hardware-address":"02:00:00:00:00:05","ip-addresses":[{"ip-address-type":"inet","ip-address":"203.0.113.99","prefix":24}]}]`

// Real PVE 9 CT interface JSON encodes the documented integer prefix as a string.
var lxcModernStringPrefixes = strings.NewReplacer(`"prefix":8`, `"prefix":"8"`, `"prefix":24`, `"prefix":"24"`, `"prefix":64`, `"prefix":"64"`).Replace(lxcModern)

const lxcLegacy = `[{"name":"eth0","hwaddr":"02:00:00:00:00:04","inet":"198.51.100.77/24","inet6":"2001:db8::4/64"}]`

func TestLXCRuntimeMatchModernLegacyAndConflicts(t *testing.T) {
	nics, _, _, err := parseConfig([]byte(lxcConfig), "source", LXC, 101, []string{"vmbr0"})
	if err != nil || len(nics) != 1 {
		t.Fatal("fixture config")
	}
	claims := eligibleLXCClaims([]byte(lxcConfig), nics)
	if len(claims) != 1 {
		t.Fatal("eligible count")
	}
	now := time.Now()
	want := []netip.Prefix{netip.MustParsePrefix("198.51.100.77/24"), netip.MustParsePrefix("2001:db8::4/64")}
	for _, raw := range []string{lxcModern, lxcModernStringPrefixes, lxcLegacy} {
		got := matchLXCRuntime([]byte(raw), claims, now.Add(-time.Millisecond), now)
		if len(got) != 1 || got[0] == nil || got[0].MAC != "02:00:00:00:00:04" || !reflect.DeepEqual(got[0].Addresses, want) {
			t.Fatal("valid selected modern/legacy evidence not matched")
		}
	}
	cases := []struct{ name, raw string }{
		{"runtime name mismatch", strings.ReplaceAll(lxcLegacy, "eth0", "eth2")},
		{"runtime mac mismatch", strings.ReplaceAll(lxcLegacy, "00:04", "00:09")},
		{"MAC legacy conflict", strings.Replace(lxcLegacy, `"hwaddr":`, `"hardware-address":"02:00:00:00:00:09","hwaddr":`, 1)},
		{"duplicate runtime name", strings.Replace(lxcModern, `"name":"eth1"`, `"name":"eth0"`, 1)},
		{"duplicate modern MAC", strings.Replace(lxcModern, `"hardware-address":"02:00:00:00:00:05"`, `"hardware-address":"02:00:00:00:00:04"`, 1)},
		{"duplicate conflicting legacy MAC", strings.Replace(lxcModern, `"hardware-address":"02:00:00:00:00:05"`, `"hardware-address":"02:00:00:00:00:05","hwaddr":"02:00:00:00:00:04"`, 1)},
		{"duplicate IP in foreign row", strings.Replace(lxcModern, "203.0.113.99", "198.51.100.77", 1)},
		{"duplicate IP in same row", strings.Replace(lxcModern, `{"ip-address-type":"inet6","ip-address":"2001:db8::4","prefix":64}`, `{"ip-address-type":"inet","ip-address":"198.51.100.77","prefix":24}`, 1)},
		{"invalid prefix", strings.Replace(lxcLegacy, "/24", "/33", 1)},
		{"v4 string overflow", strings.Replace(lxcModernStringPrefixes, `"prefix":"24"`, `"prefix":"33"`, 1)},
		{"v6 string overflow", strings.Replace(lxcModernStringPrefixes, `"prefix":"64"`, `"prefix":"129"`, 1)},
		{"leading sign", strings.Replace(lxcModernStringPrefixes, `"prefix":"24"`, `"prefix":"+24"`, 1)},
		{"negative prefix", strings.Replace(lxcModernStringPrefixes, `"prefix":"24"`, `"prefix":"-1"`, 1)},
		{"whitespace prefix", strings.Replace(lxcModernStringPrefixes, `"prefix":"24"`, `"prefix":" 24"`, 1)},
		{"leading zero", strings.Replace(lxcModernStringPrefixes, `"prefix":"24"`, `"prefix":"024"`, 1)},
		{"decimal string", strings.Replace(lxcModernStringPrefixes, `"prefix":"24"`, `"prefix":"2.4"`, 1)},
		{"overflow string", strings.Replace(lxcModernStringPrefixes, `"prefix":"24"`, `"prefix":"999999999999999999999"`, 1)},
		{"float literal", strings.Replace(lxcModern, `"prefix":24`, `"prefix":24.0`, 1)},
		{"negative zero numeric", strings.Replace(lxcModern, `"prefix":24`, `"prefix":-0`, 1)},
		{"family mismatch", strings.Replace(lxcModern, `"ip-address-type":"inet","ip-address":"198.51.100.77"`, `"ip-address-type":"inet6","ip-address":"198.51.100.77"`, 1)},
		{"legacy conflict with modern", strings.Replace(lxcModern, `"inet":"198.51.100.77/24"`, `"inet":"198.51.100.78/24"`, 1)},
		{"malformed modern data no fallback", strings.Replace(lxcLegacy, `"inet":`, `"ip-addresses":null,"inet":`, 1)},
		{"duplicate JSON keys", strings.Replace(lxcLegacy, `"hwaddr":`, `"hwaddr":"02:00:00:00:00:09","hwaddr":`, 1)},
		{"null", "null"},
		{"wrong array type", `{"eth0":{}}`},
		{"oversized rows", "[" + strings.Repeat(`{"name":"x"},`, 256) + `{"name":"x"}]`},
		{"oversized IP list", `[{"name":"eth0","hardware-address":"02:00:00:00:00:04","ip-addresses":[` + strings.Repeat(`{},`, 128) + `{}]}]`},
	}
	for _, tc := range cases {
		t.Run(tc.name, func(t *testing.T) {
			if got := matchLXCRuntime([]byte(tc.raw), claims, now, now); len(got) != 0 {
				t.Fatal("ambiguous/invalid observation matched")
			}
		})
	}
	// Legitimately no global unicast IP is not a synthetic zero or stale IP.
	got := matchLXCRuntime([]byte(`[{"name":"eth0","hardware-address":"02:00:00:00:00:04","ip-addresses":[{"ip-address-type":"inet6","ip-address":"fe80::4","prefix":64}]}]`), claims, now, now)
	if got[0] == nil || len(got[0].Addresses) != 0 {
		t.Fatal("valid MAC-only observation denied or address fabricated")
	}
	// Excluded bridge config can make the allowed identity ambiguous.
	for _, bad := range []string{
		strings.Replace(lxcConfig, "name=eth1", "name=eth0", 1),
		strings.Replace(lxcConfig, "00:05", "00:04", 1),
	} {
		n, _, _, err := parseConfig([]byte(bad), "source", LXC, 101, []string{"vmbr0"})
		if err != nil || len(eligibleLXCClaims([]byte(bad), n)) != 0 {
			t.Fatal("excluded config ambiguity not rejected")
		}
	}
}

func TestLXCRuntimeOptionalScopedPoll(t *testing.T) {
	for _, tc := range []struct {
		name                              string
		enable                            bool
		state                             string
		configBody                        string
		runtimeHTTP                       int
		runtimeBody                       string
		revalidateState, revalidateConfig string
		expectedReads, expectedMatches    int
	}{
		{"default off", false, "running", lxcConfig, 200, lxcModern, "", "", 0, 0},
		{"modern", true, "running", lxcConfig, 200, lxcModern, "", "", 1, 1},
		{"real string prefixes", true, "running", lxcConfig, 200, lxcModernStringPrefixes, "", "", 1, 1},
		{"legacy", true, "running", lxcConfig, 200, lxcLegacy, "", "", 1, 1},
		{"stopped", true, "stopped", lxcConfig, 200, lxcModern, "", "", 0, 0},
		{"no scoped bridge", true, "running", strings.ReplaceAll(lxcConfig, "vmbr0", "excluded"), 200, lxcModern, "", "", 0, 0},
		{"admin down", true, "running", strings.Replace(lxcConfig, "type=veth", "type=veth,link_down=1", 1), 200, lxcModern, "", "", 0, 0},
		{"conflicting config", true, "running", strings.Replace(lxcConfig, "name=eth1", "name=eth0", 1), 200, lxcModern, "", "", 0, 0},
		{"denied", true, "running", lxcConfig, 403, "PRIVATE-RAW", "", "", 1, 0},
		{"missing", true, "running", lxcConfig, 404, "PRIVATE-RAW", "", "", 1, 0},
		{"malformed", true, "running", lxcConfig, 200, `[{"name":"eth0","hardware-address":42}]`, "", "", 1, 0},
		{"migration/stop", true, "running", lxcConfig, 200, lxcModern, `{"vmid":101,"status":"stopped"}`, "", 1, 0},
		{"migration lock", true, "running", lxcConfig, 200, lxcModern, `{"vmid":101,"status":"running","pid":42,"lock":"migrate"}`, "", 1, 0},
		{"restart", true, "running", lxcConfig, 200, lxcModern, `{"vmid":101,"status":"running","pid":43}`, "", 1, 0},
		{"changed config", true, "running", lxcConfig, 200, lxcModern, "", strings.Replace(lxcConfig, "ip=192.0.2.2", "ip=192.0.2.3", 1), 1, 0},
		{"changed configured MAC", true, "running", lxcConfig, 200, lxcModern, "", strings.Replace(lxcConfig, "00:04", "00:09", 1), 1, 0},
		{"runtime MAC contradiction", true, "running", lxcConfig, 200, strings.ReplaceAll(lxcLegacy, "00:04", "00:09"), "", "", 1, 0},
		{"changed configured bridge", true, "running", lxcConfig, 200, lxcModern, "", strings.Replace(lxcConfig, "vmbr0", "excluded", 1), 1, 0},
	} {
		t.Run(tc.name, func(t *testing.T) {
			responses := fixtureResponses()
			responses[nodePath+"/lxc"] = fmt.Sprintf(`[{"vmid":101,"status":%q}]`, tc.state)
			status := fmt.Sprintf(`{"vmid":101,"status":%q,"pid":42}`, tc.state)
			var interfaces, configs, statuses atomic.Int32
			s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.Method != "GET" || r.Header.Get("Authorization") != authHeader {
					t.Error("bad method/auth")
					w.WriteHeader(500)
					return
				}
				var value string
				switch r.URL.RequestURI() {
				case nodePath + "/lxc/101/interfaces":
					interfaces.Add(1)
					if tc.runtimeHTTP != 200 {
						w.WriteHeader(tc.runtimeHTTP)
						fmt.Fprint(w, tc.runtimeBody)
						return
					}
					value = tc.runtimeBody
				case nodePath + "/lxc/101/config?current=1":
					value = tc.configBody
					if configs.Add(1) > 1 && tc.revalidateConfig != "" {
						value = tc.revalidateConfig
					}
				case nodePath + "/lxc/101/status/current":
					value = status
					if statuses.Add(1) > 1 && tc.revalidateState != "" {
						value = tc.revalidateState
					}
				default:
					var ok bool
					value, ok = responses[r.URL.RequestURI()]
					if !ok {
						t.Error("unexpected endpoint")
						w.WriteHeader(500)
						return
					}
				}
				fmt.Fprintf(w, `{"data":%s}`, value)
			})
			if tc.enable {
				s.LXCRuntime = &config.ProxmoxLXCRuntime{GuestIDs: []int{101}}
			}
			a, err := New("source", s, p)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			inv, err := a.Poll(t.Context())
			if err != nil || len(inv.Guests) != 3 || int(interfaces.Load()) != tc.expectedReads {
				t.Fatalf("required poll/optional scope: %v", err)
			}
			var observedState RunState
			for _, guest := range inv.Guests {
				if guest.VMID == 101 {
					observedState = guest.State
				}
			}
			expectedState := Running
			if tc.state == "stopped" {
				expectedState = Stopped
			}
			switch tc.name {
			case "migration/stop", "migration lock", "restart", "changed config", "changed configured MAC", "runtime MAC contradiction", "changed configured bridge":
				expectedState = Unknown
			}
			if observedState != expectedState {
				t.Fatal("confirmed contradiction retained old running state or optional unavailable read invalidated inventory")
			}
			matched, addresses := inv.LXCRuntimeCounts(time.Now(), p.Timeout)
			if matched != tc.expectedMatches || addresses != 2*tc.expectedMatches {
				t.Fatal("incorrect count-only runtime evidence")
			}
			got, ok := inv.LXCRuntime(NICKey{"source", LXC, 101, 0}, time.Now(), p.Timeout)
			if ok != (tc.expectedMatches == 1) {
				t.Fatal("wrong runtime evidence presence")
			}
			if ok {
				if got.Name != "eth0" || got.Addresses[0].Addr().String() != "198.51.100.77" {
					t.Fatal("incorrect interface match")
				}
				got.Addresses[0] = netip.Prefix{}
				again, ok := inv.LXCRuntime(NICKey{"source", LXC, 101, 0}, time.Now(), p.Timeout)
				if !ok || !again.Addresses[0].IsValid() {
					t.Fatal("caller changed sample")
				}
			}
			if _, ok := inv.LXCRuntime(NICKey{"source", LXC, 101, 0}, time.Now().Add(time.Minute), p.Timeout); ok {
				t.Fatal("stale evidence retained")
			}
			if _, ok := inv.LXCRuntime(NICKey{"other", LXC, 101, 0}, time.Now(), p.Timeout); ok {
				t.Fatal("foreign scope evidence")
			}
			// No runtime interface/IP data can leak via accidental inventory JSON encoding.
			b, _ := json.Marshal(inv)
			if strings.Contains(string(b), "198.51.100.77") || strings.Contains(string(b), "203.0.113.99") || strings.Contains(string(b), "eth0") {
				t.Fatal("namespace evidence serialized")
			}
		})
	}
}

func TestLXCRuntimeSeparateAllowlistMigrationAndOptionalFailure(t *testing.T) {
	var phase atomic.Int32
	var interfaces atomic.Int32
	responses := fixtureResponses()
	responses[nodePath+"/qemu"] = `[]`
	s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != authHeader {
			t.Error("unexpected method/auth")
			w.WriteHeader(500)
			return
		}
		var data string
		switch r.URL.RequestURI() {
		case nodePath + "/lxc":
			if phase.Load() == 2 {
				data = `[]`
			} else {
				data = `[{"vmid":101,"status":"running"}]`
			}
		case nodePath + "/lxc/101/config?current=1":
			data = lxcConfig
		case nodePath + "/lxc/101/status/current":
			data = `{"vmid":101,"status":"running","pid":42}`
		case nodePath + "/lxc/101/interfaces":
			interfaces.Add(1)
			switch phase.Load() {
			case 1:
				w.WriteHeader(403)
				return
			case 3:
				<-r.Context().Done()
				return
			}
			data = lxcModern
		default:
			var ok bool
			data, ok = responses[r.URL.RequestURI()]
			if !ok {
				t.Error("unexpected endpoint")
				w.WriteHeader(500)
				return
			}
		}
		fmt.Fprintf(w, `{"data":%s}`, data)
	})
	s.GuestIDs = nil
	s.LXCRuntime = &config.ProxmoxLXCRuntime{GuestIDs: []int{101, 900}}
	p.Timeout = 250 * time.Millisecond
	a, err := New("source", s, p)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	// Adapter must own its selection even if callers change their config.
	s.LXCRuntime.GuestIDs[0] = 999
	for _, step := range []struct {
		phase                int32
		match, guests, reads int
	}{{0, 1, 1, 1}, {1, 0, 1, 2}, {2, 0, 0, 2}, {3, 0, 1, 3}, {0, 1, 1, 4}} {
		phase.Store(step.phase)
		inv, err := a.Poll(t.Context())
		if err != nil || len(inv.Guests) != step.guests || int(interfaces.Load()) != step.reads {
			t.Fatal("optional outage/migration invalidated required inventory or queried out of scope")
		}
		n, _ := inv.LXCRuntimeCounts(time.Now(), p.Timeout)
		if n != step.match {
			t.Fatal("old evidence revived or valid sample not recovered")
		}
	}
	// Explicit strict source selection remains unchanged.
	s.LXCRuntime = nil
	s.GuestIDs = []int{900}
	b, err := New("source", s, p)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	if _, err := b.Poll(t.Context()); err != ErrIncomplete {
		t.Fatal("strict source guest_ids semantics changed")
	}
}

func TestLXCRuntimeConfigurationAllowlist(t *testing.T) {
	s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) { t.Fatal("local validation contacted network") })
	for _, ids := range [][]int{nil, {}, {99}, {101, 101}, {900}} {
		s.LXCRuntime = &config.ProxmoxLXCRuntime{GuestIDs: ids}
		if s.Validate(p) == nil {
			t.Fatal("invalid runtime allowlist accepted")
		}
	}
	s.LXCRuntime = &config.ProxmoxLXCRuntime{GuestIDs: []int{101}}
	if err := s.Validate(p); err != nil {
		t.Fatal(err)
	}
	s.GuestIDs = nil
	s.LXCRuntime.GuestIDs = []int{900}
	if err := s.Validate(p); err != nil {
		t.Fatal("separate runtime scope cannot include absent node members")
	}
}

func TestLXCRuntimeExcludedUnselectedAndDuplicateMAC(t *testing.T) {
	var calls atomic.Int32
	responses := fixtureResponses()
	responses[nodePath+"/lxc"] = `[{"vmid":101,"status":"running"}]`
	responses[nodePath+"/lxc/101/status/current"] = `{"vmid":101,"status":"running"}`
	responses[nodePath+"/lxc/101/config?current=1"] = strings.ReplaceAll(lxcConfig, "00:04", "00:01") // same as allowed QEMU port
	s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/interfaces") {
			calls.Add(1)
			t.Error("ambiguous or unselected runtime request")
			w.WriteHeader(500)
			return
		}
		raw, ok := responses[r.URL.RequestURI()]
		if !ok {
			t.Error("unexpected endpoint")
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, raw)
	})
	for _, ids := range [][]int{{100}, {101}} {
		s.LXCRuntime = &config.ProxmoxLXCRuntime{GuestIDs: ids}
		a, err := New("source", s, p)
		if err != nil {
			t.Fatal(err)
		}
		inv, err := a.Poll(t.Context())
		a.Close()
		if err != nil || inv.LXCEligibleNICs != 0 || calls.Load() != 0 {
			t.Fatal("runtime query escaped allowlist or duplicate MAC guard")
		}
	}
}

func TestLXCRuntimeDuplicateIPAcrossAllowedCTs(t *testing.T) {
	var calls atomic.Int32
	responses := fixtureResponses()
	responses[nodePath+"/qemu"] = `[]`
	responses[nodePath+"/lxc"] = `[{"vmid":101,"status":"running"},{"vmid":105,"status":"running"}]`
	responses[nodePath+"/lxc/101/status/current"] = `{"vmid":101,"status":"running","pid":42}`
	responses[nodePath+"/lxc/105/status/current"] = `{"vmid":105,"status":"running","pid":43}`
	responses[nodePath+"/lxc/101/config?current=1"] = lxcConfig
	responses[nodePath+"/lxc/105/config?current=1"] = strings.ReplaceAll(lxcConfig, "00:04", "00:06")
	responses[nodePath+"/lxc/101/interfaces"] = lxcLegacy
	responses[nodePath+"/lxc/105/interfaces"] = strings.ReplaceAll(lxcLegacy, "00:04", "00:06")
	s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if strings.HasSuffix(r.URL.Path, "/interfaces") {
			calls.Add(1)
		}
		value, ok := responses[r.URL.RequestURI()]
		if !ok {
			t.Error("unexpected endpoint")
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, value)
	})
	s.GuestIDs = nil
	s.LXCRuntime = &config.ProxmoxLXCRuntime{GuestIDs: []int{101, 105}}
	a, err := New("source", s, p)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	inv, err := a.Poll(t.Context())
	if err != nil || len(inv.Guests) != 2 || inv.LXCEligibleNICs != 2 || calls.Load() != 2 {
		t.Fatal("unexpected base scope")
	}
	matched, ips := inv.LXCRuntimeCounts(time.Now(), p.Timeout)
	if matched != 0 || ips != 0 {
		t.Fatal("duplicate runtime IP attribution accepted")
	}
}
