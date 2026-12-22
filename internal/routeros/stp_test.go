package routeros

import (
	"bufio"
	"io"
	"net"
	"testing"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

func TestParseSTPState(t *testing.T) {
	for _, tc := range []struct {
		name, status, role, learn, forward string
		want                               telemetry.STPState
	}{
		{"forwarding", "in-bridge", "root-port", "true", "true", telemetry.STPForwarding},
		{"forwarding with MAC learning disabled", "in-bridge", "designated-port", "no", "yes", telemetry.STPForwarding},
		{"learning", "in-bridge", "designated-port", "yes", "no", telemetry.STPLearning},
		{"alternate", "in-bridge", "alternate-port", "false", "false", telemetry.STPDiscarding},
		{"backup", "in-bridge", "backup-port", "no", "no", telemetry.STPDiscarding},
		{"non-forwarding by itself", "in-bridge", "designated-port", "no", "no", telemetry.STPUnknown},
		{"inactive", "inactive", "alternate-port", "no", "no", telemetry.STPUnknown},
		{"disabled role", "in-bridge", "disabled-port", "no", "no", telemetry.STPUnknown},
		{"unknown status", "", "backup-port", "no", "no", telemetry.STPUnknown},
		{"unknown role", "in-bridge", "unexpected", "no", "no", telemetry.STPUnknown},
		{"inconsistent alternate", "in-bridge", "alternate-port", "yes", "no", telemetry.STPUnknown},
		{"inconsistent backup", "in-bridge", "backup-port", "no", "yes", telemetry.STPUnknown},
		{"missing learning", "in-bridge", "alternate-port", "", "no", telemetry.STPUnknown},
		{"malformed forwarding", "in-bridge", "backup-port", "no", "0", telemetry.STPUnknown},
	} {
		t.Run(tc.name, func(t *testing.T) {
			row := map[string]string{"status": tc.status, "role": tc.role, "learning": tc.learn, "forwarding": tc.forward}
			if got := parseSTPState(row); got != tc.want {
				t.Fatalf("STP state %v, want %v", got, tc.want)
			}
		})
	}
}

func TestOptionalSTPPollPreservesOtherTelemetry(t *testing.T) {
	for _, phase := range []string{
		"mapped", "rejected", "incomplete", "duplicate monitor", "malformed monitor",
		"duplicate membership", "duplicate ID", "malformed member", "disabled member",
		"duplicate bridge", "no STP", "not physical", "alias conflict", "down",
	} {
		t.Run(phase, func(t *testing.T) {
			up := "true"
			if phase == "down" {
				up = "false"
			}
			collector := fixtureCollector(t, true, func(conn net.Conn) {
				r := bufio.NewReader(conn)
				if !expect(t, r, "/login", "=name=monitor", "=password=fixture value  ") ||
					!replyWith(t, conn, "!done") ||
					!expect(t, r, "/system/resource/print", resourceProjection) ||
					!replyWith(t, conn, "!re", "=uptime=1m", "=total-memory=100", "=free-memory=80", "=cpu-load=1") ||
					!replyWith(t, conn, "!done") ||
					!expect(t, r, "/interface/print", "=stats=", interfaceProjection) ||
					!replyWith(t, conn, "!re", "=name=edge,west", "=running="+up, "=rx-byte=4", "=tx-byte=6") ||
					!replyWith(t, conn, "!re", "=name=routed", "=running=true", "=rx-byte=1", "=tx-byte=2") ||
					!replyWith(t, conn, "!done") {
					return
				}
				if phase == "down" {
					if _, err := r.ReadByte(); err != io.EOF {
						t.Errorf("unexpected command for down mapped bridge ports: %v", err)
					}
					return
				}
				if !expect(t, r, "/interface/bridge/port/print", stpPortsProjection) {
					return
				}
				member := []string{"!re", "=.id=*A", "=interface=edge,west", "=bridge=fixture-bridge"}
				switch phase {
				case "duplicate membership":
					replyWith(t, conn, "!re", "=.id=*B", "=interface=edge,west", "=bridge=another-bridge")
				case "duplicate ID":
					replyWith(t, conn, "!re", "=.id=*a", "=interface=unmapped", "=bridge=fixture-bridge")
				case "malformed member":
					member[1] = "=.id=*A,*Z"
				case "disabled member":
					member = append(member, "=disabled=true")
				}
				replyWith(t, conn, member...)
				replyWith(t, conn, "!done")
				switch phase {
				case "duplicate membership", "duplicate ID", "malformed member", "disabled member":
					return
				}
				if !expect(t, r, "/interface/bridge/print", stpBridgesProjection) {
					return
				}
				mode := "rstp"
				if phase == "no STP" {
					mode = "none"
				}
				if phase == "duplicate bridge" {
					replyWith(t, conn, "!re", "=name=fixture-bridge", "=protocol-mode=none")
				}
				replyWith(t, conn, "!re", "=name=fixture-bridge", "=protocol-mode="+mode)
				replyWith(t, conn, "!done")
				if phase == "duplicate bridge" {
					return
				}
				if !expect(t, r, "/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled") {
					return
				}
				if phase != "not physical" {
					replyWith(t, conn, "!re", "=.id=*1", "=name=edge,west", "=default-name=ether1", "=running=true")
				}
				replyWith(t, conn, "!done")
				if phase == "not physical" || phase == "alias conflict" || phase == "no STP" {
					return
				}
				if !expect(t, r, "/interface/bridge/port/monitor", "=numbers=*A", "=once=", stpMonitorProjection) {
					return
				}
				replyWith(t, conn, "!re", "=interface=edge,west", "=status=in-bridge", "=role=alternate-port", "=learning=false", "=forwarding=false")
				switch phase {
				case "rejected":
					replyWith(t, conn, "!trap", "=message=fixture unavailable")
				case "incomplete":
					return
				case "duplicate monitor":
					replyWith(t, conn, "!re", "=interface=edge,west", "=status=in-bridge", "=role=designated-port", "=learning=true", "=forwarding=true")
				case "malformed monitor":
					replyWith(t, conn, "!re", "=interface=edge,west", "=role=alternate-port", "=role=designated-port")
				}
				replyWith(t, conn, "!re", "=interface=routed", "=status=in-bridge", "=role=backup-port", "=learning=false", "=forwarding=false")
				replyWith(t, conn, "!done")
			})
			ports := []config.Port{{Role: "lan", Slot: 1, CounterSource: "edge,west"}, {Role: "lan", Slot: 2, CounterSource: "routed"}}
			if phase == "down" {
				ports = ports[:1]
			}
			if phase == "alias conflict" {
				ports = append(ports, config.Port{Role: "wan", Slot: 5, CounterSource: "ether1"})
			}
			collector.ObserveSTPOn(ports)
			sample, err := collector.Poll(t.Context())
			defer collector.Close()
			if err != nil || len(sample.Interfaces) != 2 || sample.Resources == nil || sample.Interfaces[0].RXBytes != 4 {
				t.Fatalf("normal poll: %v %+v", err, sample)
			}
			want := telemetry.STPUnknown
			if phase == "mapped" {
				want = telemetry.STPDiscarding
			}
			if sample.Interfaces[0].STP != want || sample.Interfaces[1].STP != telemetry.STPUnknown {
				t.Fatalf("unexpected STP data: %+v", sample.Interfaces)
			}
		})
	}
}
