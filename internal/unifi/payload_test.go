package unifi

import (
	"bytes"
	"encoding/json"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"os"
	"path/filepath"
	"reflect"
	"strconv"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

func TestMeasuredInformSurvivesProvisioning(t *testing.T) {
	_, state := openTestState(t)
	if err := state.SaveSession(identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM}); err != nil {
		t.Fatal(err)
	}
	now := time.Unix(1000, 0)
	tracker := measurementFixture(t, now)
	ports := []config.Port{
		{Slot: 1, Role: "lan", CounterSource: "lan"},
		{Slot: 5, Role: "wan", CounterSource: "wan"},
		{Slot: 7, Role: "wan", CounterSource: "missing"},
	}
	client := NewWithTelemetry(state, ports, tracker.Snapshot)
	var before map[string]any
	for i := range 2 {
		client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
			defer req.Body.Close()
			frame, err := io.ReadAll(req.Body)
			if err != nil {
				t.Fatal(err)
			}
			packet, err := wire.Decode(frame, adoptedKey)
			if err != nil {
				t.Fatal(err)
			}
			fields := decodePayload(t, packet.Payload)
			if i == 0 {
				assertMappedMeasurements(t, fields)
				before = fields
				return response(http.StatusOK, makeReply(t, packet.MAC, adoptedKey, true, `{"_type":"setstate","cfgversion":"next","uptime":999,"port_table":[],"config_port_table":[],"if_table":[],"network_table":[],"sys_stats":{},"system-stats":{}}`)), nil
			}
			before["cfgversion"] = "next"
			if !reflect.DeepEqual(fields, before) {
				t.Fatal("provisioning changed outgoing fields other than the config version")
			}
			return response(http.StatusNoContent, nil), nil
		})
		if err := client.exchange(t.Context(), now); err != nil {
			t.Fatal(err)
		}
	}
}

// Exercise the gateway exchange over HTTP with one inform per observed poll.
// Counters keep increasing across the reboot so only uptime can invalidate rates.
func TestGatewayInformsRebaselineAfterRouterReboot(t *testing.T) {
	frames := make(chan []byte, 1)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/inform" {
			http.NotFound(w, r)
			return
		}
		frame, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			http.Error(w, "read failed", http.StatusBadRequest)
			return
		}
		frames <- frame
		w.WriteHeader(http.StatusNoContent)
	}))
	defer controller.Close()
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := identity.Open(dir, controller.URL+"/inform")
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if err := state.SaveSession(identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM}); err != nil {
		t.Fatal(err)
	}
	tracker, err := telemetry.NewTracker(10 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	client := NewWithTelemetry(state, []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}}, tracker.Snapshot)
	defer client.http.CloseIdleConnections()
	for i, step := range []struct {
		uptime         int
		rx, tx         uint64
		rates          bool
		rxRate, txRate int
	}{
		{100, 100, 200, false, 0, 0},
		{102, 120, 240, true, 10, 20},
		{1, 180, 320, false, 0, 0},
		{3, 194, 342, true, 7, 11},
	} {
		now := client.started.Add(time.Duration(i) * 2 * time.Second)
		tracker.Observe(telemetry.Sample{
			ObservedAt: now,
			Resources:  &telemetry.Resources{Uptime: time.Duration(step.uptime) * time.Second, MemoryTotalBytes: 1024},
			Interfaces: []telemetry.Interface{{Name: "wan", RXBytes: step.rx, TXBytes: step.tx}},
		})
		if err := client.exchange(t.Context(), now); err != nil {
			t.Fatal(err)
		}
		packet, err := wire.Decode(<-frames, adoptedKey)
		if err != nil {
			t.Fatal(err)
		}
		fields := decodePayload(t, packet.Payload)
		wan := fields["if_table"].([]any)[0].(map[string]any)
		port := fields["port_table"].([]any)[0].(map[string]any)
		if fields["uptime"] != json.Number(strconv.Itoa(step.uptime)) {
			t.Fatalf("poll %d: unexpected uptime %v", i, fields["uptime"])
		}
		for _, row := range []map[string]any{wan, port} {
			if row["rx_bytes"] != json.Number(strconv.FormatUint(step.rx, 10)) || row["tx_bytes"] != json.Number(strconv.FormatUint(step.tx, 10)) {
				t.Fatalf("poll %d: unexpected totals %v", i, row)
			}
		}
		for _, rate := range []struct {
			row  map[string]any
			key  string
			want int
		}{
			{wan, "rx_bytes-r", step.rxRate}, {wan, "tx_bytes-r", step.txRate},
			{wan, "bytes-r", step.rxRate + step.txRate},
			{port, "rx_rate", 8 * step.rxRate}, {port, "tx_rate", 8 * step.txRate},
		} {
			got, present := rate.row[rate.key]
			if present != step.rates || present && got != json.Number(strconv.Itoa(rate.want)) {
				t.Fatalf("poll %d: %s = %v (present %t), want %d (present %t)", i, rate.key, got, present, rate.want, step.rates)
			}
		}
	}
}

func assertMappedMeasurements(t *testing.T, fields map[string]any) {
	t.Helper()
	if fields["uptime"] != json.Number("101") || fields["uplink"] != "eth4" || fields["netmask"] != nil {
		t.Fatal("incorrect measured gateway metadata")
	}
	summary := fields["system-stats"].(map[string]any)
	resources := fields["sys_stats"].(map[string]any)
	if summary["cpu"] != "7" || summary["uptime"] != "101" || summary["mem"] != "99" ||
		resources["mem_total"] != json.Number("18446744073709551615") || resources["mem_used"] != json.Number("18446744073709551614") {
		t.Fatalf("incorrect measured system statistics: %v, %v", summary, resources)
	}
	ports := fields["port_table"].([]any)
	lan, wan, missing := ports[0].(map[string]any), ports[1].(map[string]any), ports[2].(map[string]any)
	if lan["name"] != "lan" || lan["ifname"] != "eth0" || lan["is_uplink"] != false || lan["rx_bytes"] != json.Number("0") || lan["up"] != nil ||
		wan["name"] != "eth4" || wan["ifname"] != "eth4" || wan["port_idx"] != json.Number("5") || wan["is_uplink"] != true || wan["up"] != false ||
		wan["rx_bytes"] != json.Number("18446744073709551615") || wan["tx_bytes"] != json.Number("15") || missing["rx_bytes"] != nil || missing["up"] != nil ||
		missing["name"] != "eth6" || missing["ifname"] != "eth6" || missing["port_idx"] != json.Number("7") {
		t.Fatalf("incorrect measured port rows: %v", ports)
	}
	if lan["rx_rate"] != json.Number("0") || lan["tx_rate"] != json.Number("0") ||
		wan["rx_rate"] != json.Number("24") || wan["tx_rate"] != json.Number("20") ||
		missing["rx_rate"] != nil || missing["tx_rate"] != nil {
		t.Fatalf("incorrect port rates in bits per second: %v", ports)
	}
	interfaces := fields["if_table"].([]any)
	uplink := interfaces[0].(map[string]any)
	if len(interfaces) != 2 || uplink["name"] != "eth4" || !reflect.DeepEqual(uplink["physical_ports"], []any{json.Number("5")}) ||
		uplink["enable"] != false || uplink["rx_bytes-r"] != json.Number("3") || uplink["tx_bytes-r"] != json.Number("2.5") ||
		uplink["bytes-r"] != json.Number("5.5") || uplink["time_delta"] != nil || uplink["ip"] != nil {
		t.Fatalf("incorrect WAN rows: %v", interfaces)
	}
	wantGroups := []any{
		map[string]any{"ifname": "eth0", "name": "lan", "networkgroup": "LAN"},
		map[string]any{"ifname": "eth4", "name": "wan", "networkgroup": "WAN"},
		map[string]any{"ifname": "eth6", "name": "wan", "networkgroup": "WAN2"},
	}
	if !reflect.DeepEqual(fields["config_port_table"], wantGroups) {
		t.Fatalf("incorrect configured port roles: %v", fields["config_port_table"])
	}
	networks := fields["network_table"].([]any)
	lStats := networks[0].(map[string]any)["stats"].(map[string]any)
	wStats := networks[1].(map[string]any)["stats"].(map[string]any)
	if lStats["rx_rate"] != json.Number("0") || lStats["tx_rate"] != json.Number("0") || wStats["rx_rate"] != json.Number("3") || wStats["tx_rate"] != json.Number("2.5") {
		t.Fatalf("incorrect rate units or values: %v, %v", lStats, wStats)
	}
}

func TestUnmeasuredInformOmitsValues(t *testing.T) {
	now := time.Unix(1000, 0)
	tracker := measurementFixture(t, now)
	record := identity.Record{Session: identity.Session{Adopted: true}}
	ports := []config.Port{{Slot: 1, Role: "lan", CounterSource: "lan"}, {Slot: 5, Role: "wan", CounterSource: "wan"}}
	for _, test := range []struct {
		name string
		at   time.Time
	}{
		{"future observation", now.Add(-time.Second)},
		{"stale observation", now.Add(6 * time.Second)},
	} {
		t.Run(test.name, func(t *testing.T) {
			payload, err := buildPayload(record, adoptedKey, ports, now, test.at, tracker.Snapshot, "")
			if err != nil {
				t.Fatal(err)
			}
			fields := decodePayload(t, payload)
			for _, field := range []string{"uptime", "sys_stats", "system-stats"} {
				if _, present := fields[field]; present {
					t.Fatalf("unavailable system measurement %s was emitted", field)
				}
			}
			for _, table := range []string{"port_table", "if_table", "network_table"} {
				for _, row := range fields[table].([]any) {
					for _, field := range []string{"rx_bytes", "tx_bytes", "up", "enable", "stats", "rx_rate", "tx_rate", "bytes-r", "rx_bytes-r", "tx_bytes-r"} {
						if _, present := row.(map[string]any)[field]; present {
							t.Fatalf("unavailable measurement %s was emitted in %s", field, table)
						}
					}
				}
			}
			if fields["uplink"] != "eth4" {
				t.Fatal("unavailable data changed the configured uplink")
			}
		})
	}
	single, err := telemetry.NewTracker(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	single.Observe(telemetry.Sample{ObservedAt: now, Interfaces: []telemetry.Interface{{Name: "lan"}, {Name: "other"}, {Name: "wan", LinkState: telemetry.LinkDown}}})
	ports = append(ports, config.Port{Slot: 2, Role: "lan", CounterSource: "other"})
	first, err := buildPayload(record, adoptedKey, ports, now, now, single.Snapshot, "")
	if err != nil {
		t.Fatal(err)
	}
	fields := decodePayload(t, first)
	networks := fields["network_table"].([]any)
	wan := fields["if_table"].([]any)[0].(map[string]any)
	if networks[0].(map[string]any)["stats"] != nil || networks[1].(map[string]any)["stats"].(map[string]any)["rx_rate"] != nil ||
		wan["rx_bytes-r"] != nil || wan["up"] != false || wan["enable"] != true || fields["system-stats"] != nil {
		t.Fatal("first observation invented a baseline, aggregate, or health value")
	}
	for _, row := range fields["port_table"].([]any) {
		port := row.(map[string]any)
		if port["rx_rate"] != nil || port["tx_rate"] != nil {
			t.Fatal("first observation reported a port rate without a baseline")
		}
	}
}

func TestSyntheticInformOmitsPortRates(t *testing.T) {
	now := time.Unix(1000, 0)
	record := identity.Record{Session: identity.Session{Adopted: true}}
	ports := []config.Port{{Slot: 1, Role: "lan"}, {Slot: 5, Role: "wan"}}
	payload, err := buildPayload(record, adoptedKey, ports, now.Add(-time.Second), now, nil, "")
	if err != nil {
		t.Fatal(err)
	}
	for _, row := range decodePayload(t, payload)["port_table"].([]any) {
		port := row.(map[string]any)
		if port["rx_rate"] != nil || port["tx_rate"] != nil {
			t.Fatal("synthetic sample reported port rates")
		}
	}
}

func measurementFixture(t *testing.T, now time.Time) *telemetry.Tracker {
	t.Helper()
	tracker, err := telemetry.NewTracker(5 * time.Second)
	if err != nil {
		t.Fatal(err)
	}
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(-2 * time.Second), Interfaces: []telemetry.Interface{{Name: "lan"}, {Name: "wan", RXBytes: math.MaxUint64 - 6, TXBytes: 10}}})
	tracker.Observe(telemetry.Sample{
		ObservedAt: now,
		Resources:  &telemetry.Resources{CPUPercent: 7, MemoryTotalBytes: math.MaxUint64, MemoryFreeBytes: 1, Uptime: 101 * time.Second},
		Interfaces: []telemetry.Interface{{Name: "lan"}, {Name: "wan", RXBytes: math.MaxUint64, TXBytes: 15, LinkState: telemetry.LinkDisabled}},
	})
	return tracker
}

func decodePayload(t *testing.T, payload []byte) map[string]any {
	t.Helper()
	decoder := json.NewDecoder(bytes.NewReader(payload))
	decoder.UseNumber()
	var fields map[string]any
	if err := decoder.Decode(&fields); err != nil {
		t.Fatal(err)
	}
	return fields
}

func TestWANLeaseInformLifecycle(t *testing.T) {
	now := time.Unix(1000, 0)
	tracker, err := telemetry.NewTracker(time.Second)
	if err != nil {
		t.Fatal(err)
	}
	lease := netip.MustParsePrefix("100.64.1.2/24")
	wan := telemetry.Interface{Name: "wan", LinkState: telemetry.LinkUp, WANLease: lease}
	lan := telemetry.Interface{Name: "lan", LinkState: telemetry.LinkUp, WANLease: netip.MustParsePrefix("192.0.2.9/24")}
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}, {Slot: 1, Role: "lan", CounterSource: "lan"}}
	record := identity.Record{Session: identity.Session{Adopted: true}}
	check := func(at time.Time, wantLease, wantDHCP bool) {
		t.Helper()
		payload, err := buildPayload(record, "", ports, now, at, tracker.Snapshot, "")
		if err != nil {
			t.Fatal(err)
		}
		if bytes.Contains(payload, []byte("192.0.2.9")) {
			t.Fatal("LAN address leaked")
		}
		var fields struct {
			IP         string
			WANConfig  map[string]string              `json:"config_network_wan"`
			Interfaces []struct{ IP, Netmask string } `json:"if_table"`
			Networks   []struct{ Addresses []string } `json:"network_table"`
		}
		if err := json.Unmarshal(payload, &fields); err != nil {
			t.Fatal(err)
		}
		if fields.IP != syntheticIP || len(fields.Interfaces) != len(ports)-1 || len(fields.Networks) < 2 {
			t.Fatal("gateway identity or table layout changed")
		}
		if wantDHCP {
			if len(fields.WANConfig) != 1 || fields.WANConfig["type"] != "dhcp" {
				t.Fatalf("expected DHCP WAN configuration, got %v", fields.WANConfig)
			}
		} else if fields.WANConfig == nil || len(fields.WANConfig) != 0 {
			t.Fatalf("expected empty WAN configuration, got %v", fields.WANConfig)
		}
		row := fields.Interfaces[0]
		addresses := fields.Networks[1].Addresses
		if wantLease {
			if row.IP != lease.Addr().String() || row.Netmask != "255.255.255.0" || len(addresses) != 1 || addresses[0] != lease.String() {
				t.Fatal("assigned WAN lease missing from inform")
			}
		} else if row.IP != "" || row.Netmask != "" || len(addresses) != 0 {
			t.Fatal("unexpected WAN lease in inform")
		}
	}
	tracker.Observe(telemetry.Sample{ObservedAt: now, Interfaces: []telemetry.Interface{wan, lan}})
	check(now, true, true)
	ports = append(ports, config.Port{Slot: 4, Role: "wan", CounterSource: "other-wan"})
	check(now, true, false)
	ports = ports[:2]
	check(now.Add(2*time.Second), false, false)
	wan.WANLease = netip.Prefix{}
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(time.Second), Interfaces: []telemetry.Interface{wan, lan}})
	check(now.Add(time.Second), false, false)

	wan.WANLease = netip.MustParsePrefix("2001:db8::8/64")
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(2 * time.Second), Interfaces: []telemetry.Interface{wan, lan}})
	check(now.Add(2*time.Second), false, false)

	wan.WANLease = lease
	wan.LinkState = telemetry.LinkDown
	tracker.Observe(telemetry.Sample{ObservedAt: now.Add(3 * time.Second), Interfaces: []telemetry.Interface{wan, lan}})
	check(now.Add(3*time.Second), false, false)
}

func TestWANMediaDoesNotChangeWANHistory(t *testing.T) {
	now := time.Unix(5000, 0)
	ports := []config.Port{{Slot: 5, Role: "wan", CounterSource: "physical-wan"}}
	payload := func(media telemetry.PortMedia, ispName string, operator telemetry.WANOperator) map[string]any {
		ports[0].ISPName = ispName
		tracker, err := telemetry.NewTracker(time.Minute)
		if err != nil {
			t.Fatal(err)
		}
		for i := 0; i < 2; i++ {
			tracker.Observe(telemetry.Sample{
				ObservedAt: now.Add(time.Duration(i-1) * time.Second),
				Interfaces: []telemetry.Interface{{
					Name: "physical-wan", RXBytes: uint64(100 + 10*i), TXBytes: uint64(200 + 20*i),
					LinkState: telemetry.LinkUp, LinkSpeedMbps: 1000, LinkDuplex: telemetry.DuplexFull,
					WANMedia: media, WANMediaRequested: true,
					WANLease: netip.MustParsePrefix("192.0.2.2/24"), WANOperator: operator,
				}},
			})
		}
		record := identity.Record{Session: identity.Session{Adopted: true}}
		body, err := buildPayload(record, "", ports, now.Add(-time.Minute), now, tracker.Snapshot, "")
		if err != nil {
			t.Fatal(err)
		}
		return decodePayload(t, body)
	}
	ethernet := payload(telemetry.PortMediaEthernet, "", telemetry.WANOperator{})
	unknown := payload(telemetry.PortMediaUnknown, "", telemetry.WANOperator{})
	unknownRow := unknown["port_table"].([]any)[0].(map[string]any)
	for _, key := range []string{"media", "up", "speed", "full_duplex", "sfp_rxpower", "sfp_txpower", "sfp_temperature", "sfp_vendor"} {
		if _, exists := unknownRow[key]; exists {
			t.Errorf("unresolved physical port reported %s", key)
		}
	}
	ethernetRow := ethernet["port_table"].([]any)[0].(map[string]any)
	if ethernetRow["media"] != "GE" || ethernetRow["up"] != true || ethernetRow["full_duplex"] != true ||
		ethernetRow["speed"] != json.Number("1000") {
		t.Fatalf("unexpected RJ45 observation: %v", ethernetRow)
	}
	for _, key := range []string{"up", "speed", "full_duplex", "media"} {
		delete(ethernetRow, key)
	}
	if !reflect.DeepEqual(unknown, ethernet) {
		t.Fatal("physical port evidence changed WAN history or unrelated inform fields")
	}
	sfpPlus := payload(telemetry.PortMediaSFPPlus, "", telemetry.WANOperator{})
	if _, exists := sfpPlus["geo_info"]; exists {
		t.Fatal("unset ISP name reported provider information")
	}
	withProvider := payload(telemetry.PortMediaSFPPlus, "Example ISP", telemetry.WANOperator{
		ASN: 64496, ASDescription: "Example network operator",
	})
	wantProvider := map[string]any{"WAN": map[string]any{"isp_name": "Example ISP"}}
	if !reflect.DeepEqual(withProvider["geo_info"], wantProvider) {
		t.Fatalf("provider information = %v, want %v", withProvider["geo_info"], wantProvider)
	}
	delete(withProvider, "geo_info")
	if !reflect.DeepEqual(withProvider, sfpPlus) {
		t.Fatal("reporting the provider changed other inform fields")
	}
	rows := sfpPlus["port_table"].([]any)
	if len(rows) != 1 {
		t.Fatalf("port count = %d, want 1", len(rows))
	}
	row := rows[0].(map[string]any)
	if row["media"] != "SFP+" || row["speed"] != json.Number("1000") || row["ifname"] != "eth4" || row["port_idx"] != json.Number("5") {
		t.Fatalf("expected SFP+ at 1 Gb/s on the existing WAN slot: %v", row)
	}
	for _, key := range []string{"up", "speed", "full_duplex", "media"} {
		delete(row, key)
	}
	if !reflect.DeepEqual(ethernet, sfpPlus) {
		t.Fatalf("media changed other inform fields: %v", sfpPlus)
	}
}

func TestWANOperatorASNRequiresFreshAutomaticEvidence(t *testing.T) {
	now := time.Unix(6000, 0)
	port := config.Port{Slot: 5, Role: "wan", CounterSource: "wan"}
	operator := telemetry.WANOperator{ASN: 24940, ASDescription: "HETZNER-AS Hetzner Online GmbH"}
	for _, test := range []struct {
		name     string
		operator telemetry.WANOperator
		link     telemetry.LinkState
		manual   string
		age      time.Duration
		want     map[string]any
	}{
		{"fresh", operator, telemetry.LinkUp, "", 0, map[string]any{"isp_name": operator.ASDescription, "asn": json.Number("24940")}},
		{"stale", operator, telemetry.LinkUp, "", 2 * time.Minute, nil},
		{"down", operator, telemetry.LinkDown, "", 0, nil},
		{"unknown", telemetry.WANOperator{}, telemetry.LinkUp, "", 0, nil},
		{"no ASN", telemetry.WANOperator{ASDescription: "Unknown network"}, telemetry.LinkUp, "", 0, map[string]any{"isp_name": "Unknown network"}},
		{"manual overrides", operator, telemetry.LinkUp, "My provider", 0, map[string]any{"isp_name": "My provider"}},
		{"manual survives stale", operator, telemetry.LinkUp, "My provider", 2 * time.Minute, map[string]any{"isp_name": "My provider"}},
	} {
		t.Run(test.name, func(t *testing.T) {
			tracker, err := telemetry.NewTracker(time.Minute)
			if err != nil {
				t.Fatal(err)
			}
			tracker.Observe(telemetry.Sample{ObservedAt: now, Interfaces: []telemetry.Interface{
				{Name: "wan", LinkState: test.link, WANOperator: test.operator},
			}})
			configured := port
			configured.ISPName = test.manual
			record := identity.Record{Session: identity.Session{Adopted: true}}
			body, err := buildPayload(record, "", []config.Port{configured}, now.Add(-time.Minute), now.Add(test.age), tracker.Snapshot, "")
			if err != nil {
				t.Fatal(err)
			}
			fields := decodePayload(t, body)
			var want any
			if test.want != nil {
				want = map[string]any{"WAN": test.want}
			}
			if !reflect.DeepEqual(fields["geo_info"], want) {
				t.Fatalf("geo_info: got %v, want %v", fields["geo_info"], want)
			}
		})
	}
}
