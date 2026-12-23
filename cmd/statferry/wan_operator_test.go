package main

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"maps"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"strconv"
	"strings"
	"sync/atomic"
	"syscall"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/identity"
)

func TestMeasuredWANOperatorLifecycle(t *testing.T) {
	t.Parallel()
	const key = "0123456789abcdef0123456789abcdef"
	type fixture struct {
		name, address, provider  string
		asn                      uint32
		wan2                     bool
		secondRoute, secondLease bool
		trap                     bool
	}
	stages := []fixture{
		{name: "Partner", address: "2.52.0.42/24", provider: "PARTNER-AS Partner Communications Ltd.", asn: 12400},
		{name: "changed address", address: "1.1.1.15/24", provider: "CLOUDFLARENET - Cloudflare, Inc.", asn: 13335},
		{name: "active route moved to WAN2", address: "2.52.0.42/24", provider: "PARTNER-AS Partner Communications Ltd.", asn: 12400, wan2: true},
		{name: "CGNAT", address: "100.64.0.42/24"},
		{name: "private address", address: "10.0.0.42/24"},
		{name: "unrouted public address", address: "1.0.1.42/24"},
		{name: "ambiguous default", address: "2.52.0.42/24", secondRoute: true},
		{name: "ambiguous lease", address: "2.52.0.42/24", secondLease: true},
		{name: "rejected lease read", trap: true},
		{name: "recovered", address: "2.52.0.42/24", provider: "PARTNER-AS Partner Communications Ltd.", asn: 12400},
	}
	dir, cfg := configFixture(t)
	var phase atomic.Int32
	router, ca := routerPollingFixture(t, func() []routerStep {
		index := int(phase.Load())
		stage := stages[index]
		source := "wan-test"
		if stage.wan2 {
			source = "other-wan"
		}
		rows := [][]string{{"!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw=192.0.2.254%" + source}}
		if stage.secondRoute {
			rows = append(rows, []string{"!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw=198.51.100.1%other-wan"})
		}
		steps := measuredPollSteps(strconv.Itoa(index + 1))[1:]
		stats := &steps[1]
		stats.replies = append(stats.replies[:2],
			[]string{"!re", "=name=other-wan", "=running=true", "=rx-byte=302", "=tx-byte=203"}, []string{"!done"})
		steps = append(steps, activeRoutesStep(rows))
		if stage.secondRoute {
			return steps
		}
		steps = append(steps, routerStep{
			[]string{"/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled"},
			[][]string{{"!done"}},
		})
		lease := [][]string{{"!re", "=interface=" + source, "=status=bound", "=disabled=false", "=address=" + stage.address}}
		if stage.secondLease {
			lease = append(lease, []string{"!re", "=interface=wan-test", "=status=bound", "=disabled=false", "=address=1.1.1.15/24"})
		}
		if stage.trap {
			lease = [][]string{{"!trap", "=message=fixture rejected DHCP read"}}
		}
		return append(steps, routerStep{
			[]string{"/ip/dhcp-client/print", "=.proplist=interface,status,disabled,address", "?interface=" + source},
			append(lease, []string{"!done"}),
		})
	})

	type inform struct {
		GeoInfo map[string]map[string]json.RawMessage `json:"geo_info"`
		WAN     []map[string]json.RawMessage          `json:"if_table"`
		Ports   []struct {
			TX uint64 `json:"tx_bytes"`
		} `json:"port_table"`
		Networks []map[string]json.RawMessage `json:"network_table"`
	}
	informs := make(chan inform, 4)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		packet, err := wire.Decode(body, key)
		if err != nil {
			t.Error(err)
			return
		}
		var message inform
		if err := json.Unmarshal(packet.Payload, &message); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		select {
		case informs <- message:
		case <-r.Context().Done():
		}
	}))
	defer controller.Close()

	url := controller.URL + "/inform"
	writeFixture(t, dir, "ca.pem", ca)
	cfg = strings.Replace(cfg, privateMarker+".example:8729", router, 1)
	cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", url, 1)
	cfg = strings.Replace(cfg, "unifi:\n", "unifi:\n  inform_interval: 5s\n", 1)
	cfg += "  - {slot: 6, role: wan, counter_source: other-wan}\npolling: {interval: 1s, timeout: 500ms}\n"
	path := writeFixture(t, dir, "wan-operator.yaml", []byte(cfg))
	state, err := identity.Open(filepath.Join(dir, "state"), url)
	if err != nil {
		t.Fatal(err)
	}
	saveErr := state.SaveSession(identity.Session{Adopted: true, Key: key, Mode: identity.GCM})
	if closeErr := state.Close(); saveErr != nil || closeErr != nil {
		t.Fatalf("prepare adopted gateway: save %v, close %v", saveErr, closeErr)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 65*time.Second)
	exit := make(chan int, 1)
	go func() {
		if binary := os.Getenv("STATFERRY_TEST_BINARY"); binary != "" {
			cmd := exec.CommandContext(ctx, binary, "-config", path)
			cmd.Cancel = func() error { return cmd.Process.Signal(syscall.SIGTERM) }
			cmd.WaitDelay = 3 * time.Second
			output, err := cmd.CombinedOutput()
			if err != nil && ctx.Err() == nil {
				t.Errorf("binary failed: %v\n%s", err, output)
				exit <- 1
				return
			}
			exit <- 0
			return
		}
		exit <- run(ctx, []string{"-config", path}, io.Discard, io.Discard)
	}()
	defer func() {
		cancel()
		if code := <-exit; code != 0 {
			t.Errorf("service exit %d", code)
		}
	}()

	for index, stage := range stages {
		phase.Store(int32(index))
		for {
			select {
			case message := <-informs:
				if len(message.Ports) < 2 || message.Ports[1].TX != uint64(index+1) {
					continue
				}
				group, otherGroup := "WAN", "WAN2"
				if stage.wan2 {
					group, otherGroup = otherGroup, group
				}
				want := map[string]json.RawMessage(nil)
				wantGroups := 0
				if stage.provider != "" {
					name, _ := json.Marshal(stage.provider)
					want = map[string]json.RawMessage{"isp_name": name, "asn": json.RawMessage(strconv.FormatUint(uint64(stage.asn), 10))}
					wantGroups = 1
				}
				if !maps.EqualFunc(message.GeoInfo[group], want, func(a, b json.RawMessage) bool { return bytes.Equal(a, b) }) || len(message.GeoInfo) != wantGroups ||
					message.GeoInfo[otherGroup] != nil {
					t.Errorf("%s: geo_info = %v, want %s %v", stage.name, message.GeoInfo, group, want)
				}
				if len(message.WAN) != 2 || string(message.WAN[0]["rx_bytes"]) != "9007199254740997" ||
					string(message.WAN[0]["tx_bytes"]) != "13" || string(message.WAN[1]["tx_bytes"]) != "203" {
					t.Fatalf("%s: lost WAN counters", stage.name)
				}
				for _, wan := range message.WAN {
					if wan["ip"] != nil || wan["netmask"] != nil {
						t.Errorf("%s: sent the address used for the local lookup", stage.name)
					}
				}
				for _, network := range message.Networks {
					if network["addresses"] != nil {
						t.Errorf("%s: sent network addresses used for the local lookup", stage.name)
					}
				}
			case <-ctx.Done():
				t.Fatalf("no measured inform for %s", stage.name)
			}
			break
		}
	}
}
