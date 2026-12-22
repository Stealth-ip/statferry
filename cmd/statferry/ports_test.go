package main

import (
	"bytes"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"testing"

	"statferry/internal/routeros"
)

func TestPortInspectionRunsWithRouterOSOnly(t *testing.T) {
	dir, yaml := configFixture(t)
	endpoint, ca := routerTLSFixture(t, func(conn net.Conn) {
		physical := [][]string{{"!re", "=name=uplink", "=default-name=sfp-sfpplus1", "=running=yes"}}
		counters := [][]string{{"!re", "=name=uplink", "=rx-byte=9007199254740997", "=tx-byte=0"}}
		for n := 1; n <= 7; n++ {
			name := "ether" + strconv.Itoa(n)
			row := []string{"!re", "=name=" + name, "=default-name=" + name}
			switch n {
			case 6:
				row = append(row, "=running=no")
			case 7:
				row = append(row, "=running=true", "=disabled=yes")
			default:
				row = append(row, "=running=true")
			}
			physical = append(physical, row)
			if n < 7 {
				counters = append(counters, []string{"!re", "=name=" + name, "=rx-byte=" + strconv.Itoa(n), "=tx-byte=0"})
			}
		}
		serveRouterFixture(t, conn, []routerStep{
			{[]string{"/login", "=name=" + privateMarker, "=password=" + privateMarker}, [][]string{{"!done"}}},
			{[]string{"/interface/ethernet/print", "=.proplist=name,default-name,running,disabled"}, append(physical, []string{"!done"})},
			{[]string{"/interface/print", "=stats=", "=.proplist=name,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,rx-drop,tx-drop"}, append(counters, []string{"!done"})},
		})
	})
	writeFixture(t, dir, "ca.pem", ca)
	routerConfig, _, _ := strings.Cut(yaml, "unifi:")
	routerConfig = strings.Replace(routerConfig, privateMarker+".example:8729", endpoint, 1)
	path := writeFixture(t, dir, "config.yaml", []byte(routerConfig))
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-inspect-ports"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("inspection exit %d, stderr %q", code, stderr.String())
	}
	var got routeros.PortInventory
	if err := json.Unmarshal(stdout.Bytes(), &got); err != nil || got.ObservedAt.IsZero() || len(got.Ports) != 8 {
		t.Fatalf("invalid inventory response: %v", err)
	}
	if p := got.Ports[7]; p.Name != "uplink" || p.DefaultName != "sfp-sfpplus1" || p.LinkState != "up" || p.CounterStatus != "available" ||
		p.RXBytes == nil || *p.RXBytes != 9007199254740997 || p.TXBytes == nil || *p.TXBytes != 0 {
		t.Fatalf("invalid port observation: %+v", p)
	}
	for i, p := range got.Ports[:7] {
		name := "ether" + strconv.Itoa(i+1)
		wantLink := "up"
		switch i {
		case 5:
			wantLink = "down"
		case 6:
			wantLink = "disabled"
		}
		if p.Name != name || p.DefaultName != name || p.LinkState != wantLink {
			t.Fatalf("unexpected LAN port: %+v", p)
		}
		if i == 6 {
			if p.CounterStatus != "missing" || p.RXBytes != nil || p.TXBytes != nil {
				t.Fatalf("unobserved counters reported on %s: %+v", name, p)
			}
		} else if p.CounterStatus != "available" || p.RXBytes == nil || *p.RXBytes != uint64(i+1) || p.TXBytes == nil || *p.TXBytes != 0 {
			t.Fatalf("incorrect counters on %s: %+v", name, p)
		}
	}
	if strings.Contains(stdout.String(), privateMarker) || strings.Contains(stdout.String(), endpoint) || strings.Contains(stdout.String(), dir) {
		t.Fatal("inventory included private configuration")
	}
	if files, err := os.ReadDir(filepath.Join(dir, "state")); err != nil || len(files) != 0 {
		t.Fatalf("inspection touched adoption state: %v", err)
	}
	stdout.Reset()
	if code := run(t.Context(), []string{"-config", path, "-inspect-ports", "-check"}, &stdout, &stderr); code != 2 || stdout.Len() != 0 {
		t.Fatalf("conflicting mode exit %d or unexpected output", code)
	}
}

func TestPortInspectionReportsOptionalPoE(t *testing.T) {
	dir, yaml := configFixture(t)
	endpoint, ca := routerTLSFixture(t, func(conn net.Conn) {
		serveRouterFixture(t, conn, []routerStep{
			{[]string{"/login", "=name=" + privateMarker, "=password=" + privateMarker}, [][]string{{"!done"}}},
			{[]string{"/interface/ethernet/print", "=.proplist=name,default-name,running,disabled"}, [][]string{
				{"!re", "=name=ether1", "=running=yes"}, {"!re", "=name=ether2", "=running=no"}, {"!re", "=name=ether3"}, {"!re", "=name=ether4"}, {"!re", "=name=ether5"}, {"!re", "=name=ether6"}, {"!re", "=name=ether7"}, {"!done"},
			}},
			{[]string{"/interface/print", "=stats=", "=.proplist=name,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,rx-drop,tx-drop"}, [][]string{{"!done"}}},
			{[]string{"/interface/ethernet/poe/print", "=.proplist=.id,name,poe-out"}, [][]string{
				{"!re", "=.id=*1", "=name=ether1", "=poe-out=auto-on"}, {"!re", "=.id=*2", "=name=ether2", "=poe-out=off"}, {"!re", "=.id=*3", "=name=ether3", "=poe-out=forced-on"}, {"!re", "=.id=*A", "=name=ether5"}, {"!re", "=.id=*a", "=name=ether6"}, {"!re", "=.id=*7", "=name=ether7"}, {"!done"},
			}},
			{[]string{"/interface/ethernet/poe/monitor", "=numbers=*1,*2,*3,*7", "=once=", "=.proplist=name,poe-out-status,poe-out-power"}, [][]string{
				{"!re", "=name=ether1", "=poe-out-status=powered-on", "=poe-out-power=1.6"},
				{"!re", "=name=ether2", "=poe-out-status=off", "=poe-out-power=0W"},
				{"!re", "=name=ether3", "=poe-out-status=controller_error", "=poe-out-power=unavailable"},
				{"!re", "=name=ether4", "=poe-out-status=powered-on", "=poe-out-power=10W"},
				{"!re", "=name=ether7", "=poe-out-status=waiting-for-load"}, {"!done"},
			}},
		})
	})
	writeFixture(t, dir, "ca.pem", ca)
	cfg, _, _ := strings.Cut(yaml, "unifi:")
	cfg = strings.Replace(cfg, privateMarker+".example:8729", endpoint, 1)
	cfg = strings.Replace(cfg, "routeros:\n", "routeros:\n  poe_inventory: true\n", 1)
	path := writeFixture(t, dir, "config.yaml", []byte(cfg))
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-inspect-ports"}, &stdout, &stderr); code != 0 {
		t.Fatalf("inspection exit %d, stderr %q", code, stderr.String())
	}
	var report routeros.PortInventory
	if err := json.Unmarshal(stdout.Bytes(), &report); err != nil || len(report.Ports) != 7 {
		t.Fatalf("invalid PoE inventory: %v", err)
	}
	for i, want := range []string{`{"configured_mode":"auto-on","delivering":true,"watts":1.6}`, `{"configured_mode":"off","delivering":false,"watts":0}`, `{"configured_mode":"forced-on"}`, `null`, `null`, `null`, `{"delivering":false}`} {
		data, err := json.Marshal(report.Ports[i].PoE)
		if err != nil || string(data) != want {
			t.Errorf("port %d PoE = %s, want %s, error %v", i+1, data, want, err)
		}
	}
}
