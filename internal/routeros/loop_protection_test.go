package routeros

import (
	"bufio"
	"io"
	"net"
	"slices"
	"testing"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

func TestParseLoopProtection(t *testing.T) {
	for _, tt := range []struct {
		status, running, disabled string
		want                      bool
	}{
		{"disabled", "false", "false", true},
		{"disable", "no", "no", true},
		{"disabled", "true", "false", false},
		{"disabled", "false", "true", false},
		{"disabled", "false", "", false},
		{"disabled", "", "false", false},
		{"disabled", "false", "invalid", false},
		{"on", "false", "false", false},
		{"off", "false", "false", false},
		{"", "false", "false", false},
		{"3", "false", "false", false},
	} {
		if got := parseLoopProtection(map[string]string{"loop-protect": "on", "loop-protect-status": tt.status, "running": tt.running, "disabled": tt.disabled}); got != tt.want {
			t.Errorf("status=%q running=%q disabled=%q: got %t, want %t", tt.status, tt.running, tt.disabled, got, tt.want)
		}
	}
}

func TestPollLoopProtectionWithdrawalAndOptionalRejection(t *testing.T) {
	stages := []struct {
		name, status string
		healthReject bool
		bridgeReject bool
		member       bool
		routeUnknown bool
		want         bool
	}{
		{name: "active", status: "disabled", member: true, want: true},
		{name: "missing after active"},
		{name: "older spelling", status: "disable", member: true, want: true},
		{name: "inventory rejected after active", healthReject: true},
		{name: "not bridged", status: "disabled"},
		{name: "membership rejected", status: "disabled", bridgeReject: true},
		{name: "unresolved WAN", status: "disabled", routeUnknown: true},
		{name: "loop protection enabled only", status: "on"},
	}
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if !expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") || !replyWith(t, conn, "!done") {
			return
		}
		// Device temperature is independent of Loop Protect. Allow its
		// single exact optional read at the end of each completed poll.
		afterPoll := func() ([]string, error) {
			words, err := readSentence(reader)
			if err == nil && slices.Equal(words, []string{"/system/health/print", "=.proplist=name,value,type"}) {
				if !replyWith(t, conn, "!done") {
					return nil, io.ErrUnexpectedEOF
				}
				return readSentence(reader)
			}
			return words, err
		}
		resourceRead := []string{"/system/resource/print", resourceProjection + ",board-name"}
		if !expect(t, reader, resourceRead...) {
			return
		}
		for i, stage := range stages {
			if i > 0 {
				got, err := afterPoll()
				if err != nil || !slices.Equal(got, resourceRead) {
					t.Errorf("unexpected command before %s: %v, %v", stage.name, got, err)
					return
				}
			}
			if !replyWith(t, conn, "!re", "=uptime=1h", "=total-memory=4096", "=cpu-load=2", "=free-memory=2048", "=board-name=RB5009UG+S+IN") ||
				!replyWith(t, conn, "!done") ||
				!expect(t, reader, "/interface/print", "=stats=", interfaceProjection) ||
				!replyWith(t, conn, "!re", "=name=wan", "=running=true", "=rx-byte=4", "=tx-byte=5") ||
				!replyWith(t, conn, "!re", "=name=lan", "=disabled=false", "=running=false", "=rx-byte=11", "=tx-byte=23", "=rx-error=17") ||
				!replyWith(t, conn, "!done") ||
				!expect(t, reader, "/interface/ethernet/print", companionPortProjection) {
				return
			}
			if stage.healthReject {
				if !replyWith(t, conn, "!trap") || !replyWith(t, conn, "!done") ||
					!expect(t, reader, "/interface/ethernet/print", ethernetInventoryProjection) {
					return
				}
			}
			row := []string{"!re", "=.id=*2", "=name=lan", "=default-name=ether2", "=running=false", "=disabled=false"}
			if stage.status != "" {
				row = append(row, "=loop-protect-status="+stage.status)
			}
			if !replyWith(t, conn, "!re", "=.id=*1", "=name=wan", "=default-name=ether1", "=running=true", "=disabled=false") ||
				!replyWith(t, conn, row...) || !replyWith(t, conn, "!done") ||
				!expect(t, reader, "/ip/route/print", "?active=true", "?routing-table=main", "=.proplist=dst-address,active,routing-table,immediate-gw") {
				return
			}
			if !stage.routeUnknown &&
				!replyWith(t, conn, "!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw=192.0.2.1%wan") {
				return
			}
			if !replyWith(t, conn, "!done") {
				return
			}
			if stage.routeUnknown || (stage.status != "disabled" && stage.status != "disable") {
				continue
			}
			if !expect(t, reader, "/interface/bridge/port/print", "=.proplist=bridge,interface,disabled,invalid") {
				return
			}
			if stage.bridgeReject && !replyWith(t, conn, "!trap") {
				return
			}
			if stage.member && !replyWith(t, conn, "!re", "=bridge=bridge-test", "=interface=lan", "=invalid=false", "=disabled=false") {
				return
			}
			if !replyWith(t, conn, "!done") {
				return
			}
		}
		if words, err := afterPoll(); err == nil {
			t.Errorf("unexpected commands after last poll: %v", words)
		}
	})
	collector.ObserveCompanionLAN([]config.LANPort{{Slot: 2, CounterSource: "lan"}}, []config.Port{{Slot: 5, Role: "wan", CounterSource: "wan"}})
	for _, stage := range stages {
		sample, err := collector.Poll(t.Context())
		if err != nil || len(sample.Interfaces) != 2 || sample.Resources == nil || sample.CompanionLAN == nil || (*sample.CompanionLAN)[1] != "lan" {
			t.Fatalf("%s: ordinary telemetry was lost: %+v, %v", stage.name, sample, err)
		}
		port := sample.Interfaces[1]
		if port.Name != "lan" || port.LinkState != telemetry.LinkDown || port.RXBytes != 11 || port.RXErrors == nil ||
			*port.RXErrors != 17 || port.LoopProtected != stage.want || sample.Interfaces[0].LoopProtected {
			t.Fatalf("%s: unexpected loop protection/telemetry %+v, want fault %t", stage.name, port, stage.want)
		}
	}
}

func TestObserveLoopProtectionRejectsAmbiguousOrUnmappedPorts(t *testing.T) {
	for _, tt := range []struct {
		name string
		edit func(*PhysicalPort, *[]PhysicalPort, map[string]int, *companionResolution, *telemetry.Interface)
		want bool
	}{
		{name: "current physical bridge port", want: true},
		{name: "mapping conflict", edit: func(_ *PhysicalPort, _ *[]PhysicalPort, _ map[string]int, m *companionResolution, _ *telemetry.Interface) {
			m.slots[2] = "lan"
		}},
		{name: "no bridge membership", edit: func(_ *PhysicalPort, _ *[]PhysicalPort, _ map[string]int, m *companionResolution, _ *telemetry.Interface) {
			m.members["lan"] = 0
		}},
		{name: "ambiguous bridge", edit: func(_ *PhysicalPort, _ *[]PhysicalPort, _ map[string]int, m *companionResolution, _ *telemetry.Interface) {
			m.members["lan"] = 2
		}},
		{name: "ambiguous ID", edit: func(p *PhysicalPort, _ *[]PhysicalPort, _ map[string]int, _ *companionResolution, _ *telemetry.Interface) {
			p.IdentityAmbiguous = true
		}},
		{name: "name collision", edit: func(_ *PhysicalPort, _ *[]PhysicalPort, n map[string]int, _ *companionResolution, _ *telemetry.Interface) {
			n["lan"] = 2
		}},
		{name: "alias collision", edit: func(_ *PhysicalPort, _ *[]PhysicalPort, n map[string]int, _ *companionResolution, _ *telemetry.Interface) {
			n["ether2"] = 1
		}},
		{name: "renamed to another factory port", edit: func(_ *PhysicalPort, inv *[]PhysicalPort, _ map[string]int, _ *companionResolution, _ *telemetry.Interface) {
			*inv = append(*inv, PhysicalPort{Name: "other", DefaultName: "lan"})
		}},
		{name: "link up disagreement", edit: func(_ *PhysicalPort, _ *[]PhysicalPort, _ map[string]int, _ *companionResolution, p *telemetry.Interface) {
			p.LinkState = telemetry.LinkUp
		}},
		{name: "admin-down disagreement", edit: func(_ *PhysicalPort, _ *[]PhysicalPort, _ map[string]int, _ *companionResolution, p *telemetry.Interface) {
			p.LinkState = telemetry.LinkDisabled
		}},
	} {
		t.Run(tt.name, func(t *testing.T) {
			inventory := []PhysicalPort{{Name: "lan", DefaultName: "ether2", LinkState: "down", loopProtected: true}}
			names := map[string]int{"lan": 1}
			mapping := companionResolution{slots: [8]string{1: "lan"}, wanResolved: true, members: map[string]int{"lan": 1}}
			interfaces := []telemetry.Interface{{Name: "lan", LinkState: telemetry.LinkDown}}
			if tt.edit != nil {
				tt.edit(&inventory[0], &inventory, names, &mapping, &interfaces[0])
			}
			(session{}).observeLoopProtection(t.Context(), interfaces, inventory, names, mapping, "bridge-test")
			if got := interfaces[0].LoopProtected; got != tt.want {
				t.Errorf("fault = %t, want %t", got, tt.want)
			}
		})
	}
}
