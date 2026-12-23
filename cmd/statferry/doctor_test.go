package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/x509"
	"fmt"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"os/exec"
	"path/filepath"
	"slices"
	"strings"
	"sync/atomic"
	"testing"
	"time"
)

func TestDoctorChecksMappingsWithoutWrites(t *testing.T) {
	for _, tc := range []struct {
		name, mode, routerProblem string
		fail                      bool
		want                      string
	}{
		{"manual", "manual", "", false, "Gateway lan counters: 1/1"},
		{"automatic", "auto", "", false, "Automatic RB5009 WAN and LAN bridge mapping resolved"},
		{"automatic companion", "companion", "", false, "Flex LAN counters: 1/1"},
		{"wrong source", "manual", "missing-counter", true, "FAIL Gateway wan counters: 0/1"},
		{"missing auto route", "auto", "missing-route", true, "FAIL Automatic mapping unresolved"},
		{"login denied", "manual", "login-denied", true, "FAIL RouterOS API login rejected"},
		{"read denied", "manual", "read-denied", true, "FAIL Required interface accounting read"},
		{"optional reads denied", "manual", "optional-denied", false, "WARN System resource readings unavailable"},
		{"timeout", "manual", "timeout", true, "FAIL RouterOS API-SSL"},
		{"incomplete interface read timeout", "manual", "read-timeout", true, "FAIL Required interface accounting read"},
		{"invalid certificate", "manual", "wrong-ca", true, "FAIL RouterOS API-SSL"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			dir, fixture := configFixture(t)
			router, ca := doctorRouterFixture(t, tc.routerProblem)
			if tc.routerProblem != "wrong-ca" {
				writeFixture(t, dir, "ca.pem", ca)
			}
			var requests atomic.Int32
			controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				requests.Add(1)
				t.Error("doctor sent an HTTP request to the controller")
				w.WriteHeader(http.StatusBadRequest)
			}))
			defer controller.Close()
			cfg := strings.Replace(fixture, privateMarker+".example:8729", router, 1)
			cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", controller.URL+"/inform", 1)
			if tc.mode != "manual" {
				cfg = withoutPortMappings(cfg)
			}
			stateDir := filepath.Join(dir, "state")
			identityFixture := writeFixture(t, stateDir, "identity.json", []byte(privateMarker))
			if tc.mode == "companion" {
				lanDir := filepath.Join(dir, "lan")
				if err := os.Mkdir(lanDir, 0700); err != nil {
					t.Fatal(err)
				}
				cfg += fmt.Sprintf("companion:\n  state_dir: %q\n  wired_clients: {untagged_vlan: 1}\n", lanDir)
				beforeLAN, err := os.Stat(lanDir)
				if err != nil {
					t.Fatal(err)
				}
				defer func() {
					after, err := os.Stat(lanDir)
					items, readErr := os.ReadDir(lanDir)
					if err != nil || readErr != nil || len(items) != 0 || !after.ModTime().Equal(beforeLAN.ModTime()) {
						t.Error("doctor changed companion state directory")
					}
				}()
			}
			if tc.routerProblem == "timeout" || tc.routerProblem == "read-timeout" {
				cfg += "polling: {interval: 1s, timeout: 100ms}\n"
			}
			path := writeFixture(t, dir, "doctor.yaml", []byte(cfg))
			before, err := os.Stat(stateDir)
			if err != nil {
				t.Fatal(err)
			}
			var stdout, stderr bytes.Buffer
			ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
			defer cancel()
			started := time.Now()
			code := invokeDoctorTest(ctx, []string{"-config", path, "-doctor"}, &stdout, &stderr)
			if (code != 0) != tc.fail || !strings.Contains(stdout.String(), tc.want) || stderr.Len() != 0 {
				t.Fatalf("unexpected doctor exit %d:\n%s\n%s", code, stdout.String(), stderr.String())
			}
			if (tc.routerProblem == "timeout" || tc.routerProblem == "read-timeout") && time.Since(started) > 2*time.Second {
				t.Fatal("doctor timeout was not bounded")
			}
			output := stdout.String() + stderr.String()
			for _, marker := range []string{privateMarker, router, controller.URL, dir, "wan-test", "lan-test", "renamed-lan", "198.51.100.7", "02:00:00:00:00:24"} {
				if strings.Contains(output, marker) {
					t.Fatalf("doctor leaked a private fixture value")
				}
			}
			if requests.Load() != 0 {
				t.Fatal("doctor sent HTTP requests")
			}
			if tc.routerProblem == "" {
				for _, evidence := range []string{"PASS Negotiated link speed observed", "PASS PoE inventory observed", "PASS Device board/CPU temperature sensor"} {
					if !strings.Contains(output, evidence) {
						t.Fatalf("missing measured optional sensor or port evidence: %s", evidence)
					}
				}
			}
			after, err := os.Stat(stateDir)
			items, readErr := os.ReadDir(stateDir)
			identityData, fileErr := os.ReadFile(identityFixture)
			if err != nil || readErr != nil || fileErr != nil || len(items) != 1 || !after.ModTime().Equal(before.ModTime()) || string(identityData) != privateMarker {
				t.Fatal("doctor mutated gateway identity volume")
			}
			if !strings.Contains(output, "account write permissions") || !strings.Contains(output, "controller inform/adoption support are not proven") {
				t.Fatal("doctor omitted diagnostic limits")
			}
		})
	}
}

func TestDoctorControllerReachabilityOnlyAndHTTPS(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Error("unexpected controller HTTP request")
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	roots := x509.NewCertPool()
	roots.AddCert(server.Certificate())
	if https, ok := probeController(t.Context(), server.URL+"/inform", time.Second, roots); !https || !ok {
		t.Fatal("trusted HTTPS reachability failed")
	}
	if https, ok := probeController(t.Context(), server.URL+"/inform", time.Second, x509.NewCertPool()); !https || ok {
		t.Fatal("untrusted HTTPS certificate was accepted")
	}
	if requests.Load() != 0 {
		t.Fatal("probe sent HTTP requests")
	}
}

func TestDoctorIsExclusiveAndCheckStaysOffline(t *testing.T) {
	d, f := configFixture(t)
	var calls atomic.Int32
	server := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		calls.Add(1)
		w.WriteHeader(http.StatusBadRequest)
	}))
	defer server.Close()
	f = strings.Replace(f, "http://192.0.2.10:8080/inform", server.URL+"/inform", 1)
	p := writeFixture(t, d, "config.yaml", []byte(f))
	for _, mode := range []string{"-check", "-inspect-ports", "-synthetic", "-init-companion", "-compare-snmp", "-trace-port-speed", "-report-wan-media"} {
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), []string{"-config", p, "-doctor", mode}, &stdout, &stderr); code != 2 {
			t.Fatalf("doctor combined with %s: %d", mode, code)
		}
	}
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"-config", p, "-check"}, &stdout, &stderr); code != 0 || calls.Load() != 0 {
		t.Fatal("offline check failed or touched network")
	}
}

func TestDoctorControllerUnreachableIsFatal(t *testing.T) {
	dir, fixture := configFixture(t)
	router, ca := doctorRouterFixture(t, "")
	writeFixture(t, dir, "ca.pem", ca)
	listener, err := net.Listen("tcp4", "127.0.0.1:0")
	if err != nil {
		t.Fatal(err)
	}
	deadURL := "http://" + listener.Addr().String() + "/inform"
	_ = listener.Close()
	cfg := strings.Replace(fixture, privateMarker+".example:8729", router, 1)
	cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", deadURL, 1)
	path := writeFixture(t, dir, "doctor.yaml", []byte(cfg))
	var stdout, stderr bytes.Buffer
	if code := invokeDoctorTest(t.Context(), []string{"-config", path, "-doctor"}, &stdout, &stderr); code != 1 || !strings.Contains(stdout.String(), "FAIL UniFi controller TCP") || strings.Contains(stdout.String(), deadURL) {
		t.Fatalf("unexpected unreachable result %d: %s", code, stdout.String())
	}
}

// Every accepted statement is an exact bounded read-only projection. The
// fixture refuses any other command, including a hypothetical permission
// probe using a RouterOS mutation.
func doctorRouterFixture(t *testing.T, problem string) (string, []byte) {
	t.Helper()
	return routerTLSFixture(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		login := measuredPollSteps("")[:1]
		if problem == "login-denied" {
			login[0].replies = [][]string{{"!trap", "=message=" + privateMarker}, {"!done"}}
		}
		if problem == "timeout" {
			if _, err := readFixtureSentence(reader); err == nil {
				time.Sleep(300 * time.Millisecond)
			}
			return
		}
		if !serveRouterSteps(t, conn, reader, login) || problem == "login-denied" {
			return
		}
		for {
			req, err := readFixtureSentence(reader)
			if err != nil {
				return
			}
			rows := [][]string{
				{"!re", "=name=wan-test", "=running=true", "=rx-byte=12", "=tx-byte=13"},
				{"!re", "=name=lan-test", "=running=true", "=rx-byte=15", "=tx-byte=17"},
				{"!re", "=name=renamed-lan", "=running=true", "=rx-byte=20", "=tx-byte=27"},
				{"!done"},
			}
			if problem == "missing-counter" {
				rows = rows[1:]
			}
			if problem == "read-denied" {
				rows = [][]string{{"!trap", "=message=" + privateMarker}, {"!done"}}
			}
			if problem == "read-timeout" {
				rows = rows[:1] // valid row, no !done: no complete accounting result
			}
			steps := []routerStep{
				{[]string{"/system/resource/print", "=.proplist=cpu-load,total-memory,free-memory,uptime,board-name"}, [][]string{{"!re", "=cpu-load=41", "=total-memory=2048", "=free-memory=512", "=uptime=2m53s", "=board-name=RB5009UPr+S+IN"}, {"!done"}}},
				{[]string{"/interface/print", "=stats=", "=.proplist=name,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,rx-drop,tx-drop"}, rows},
				{[]string{"/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled"}, [][]string{
					{"!re", "=.id=*1", "=name=wan-test", "=default-name=ether1", "=running=true"},
					{"!re", "=.id=*2", "=name=renamed-lan", "=default-name=ether2", "=running=true"},
					{"!done"},
				}},
				{[]string{"/interface/bridge/port/print", "=.proplist=bridge,interface,disabled,invalid"}, [][]string{{"!re", "=bridge=lan-test", "=interface=renamed-lan"}, {"!done"}}},
				{[]string{"/interface/bridge/print", "=.proplist=name,disabled,invalid"}, [][]string{{"!re", "=name=lan-test", "=disabled=false"}, {"!done"}}},
				{[]string{"/interface/ethernet/monitor", "=numbers=*1", "=once=", "=.proplist=name,status,rate,full-duplex"}, [][]string{{"!re", "=name=wan-test", "=status=link-ok", "=rate=1Gbps", "=full-duplex=true"}, {"!done"}}},
				{[]string{"/interface/ethernet/monitor", "=numbers=*2,*1", "=once=", "=.proplist=name,status,rate,full-duplex"}, [][]string{{"!re", "=name=wan-test", "=status=link-ok", "=rate=1Gbps", "=full-duplex=true"}, {"!re", "=name=renamed-lan", "=status=link-ok", "=rate=2.5Gbps", "=full-duplex=true"}, {"!done"}}},
				{[]string{"/interface/ethernet/poe/print", "=.proplist=.id,name,poe-out"}, [][]string{{"!re", "=.id=*B", "=name=renamed-lan", "=poe-out=auto-on"}, {"!done"}}},
				{[]string{"/interface/ethernet/poe/monitor", "=numbers=*B", "=once=", "=.proplist=name,poe-out-status,poe-out-power"}, [][]string{{"!re", "=name=renamed-lan", "=poe-out-status=powered-on", "=poe-out-power=3.2W"}, {"!done"}}},
				{[]string{"/system/health/print", "=.proplist=name,value,type"}, [][]string{{"!re", "=name=board-temperature", "=value=42", "=type=C"}, {"!done"}}},
			}
			var routes [][]string
			if problem != "missing-route" {
				routes = [][]string{{"!re", "=dst-address=0.0.0.0/0", "=routing-table=main", "=active=true", "=immediate-gw=198.51.100.7%wan-test"}}
			}
			steps = append(steps, activeRoutesStep(routes))
			i := slices.IndexFunc(steps, func(step routerStep) bool { return slices.Equal(step.request, req) })
			if i < 0 {
				t.Errorf("unexpected RouterOS command in doctor: %v", req)
				return
			}
			replies := steps[i].replies
			if problem == "optional-denied" && req[0] != "/interface/print" {
				replies = [][]string{{"!trap", "=message=" + privateMarker}, {"!done"}}
			}
			for _, row := range replies {
				var encoded []byte
				for _, word := range row {
					encoded = append(append(encoded, byte(len(word))), word...)
				}
				encoded = append(encoded, 0)
				if _, err := conn.Write(encoded); err != nil {
					return
				}
			}
			if problem == "read-timeout" && req[0] == "/interface/print" {
				time.Sleep(300 * time.Millisecond)
				return
			}
		}
	})
}

func invokeDoctorTest(ctx context.Context, args []string, stdout, stderr *bytes.Buffer) int {
	if binary := os.Getenv("STATFERRY_TEST_BINARY"); binary != "" {
		cmd := exec.CommandContext(ctx, binary, args...)
		cmd.Stdout, cmd.Stderr = stdout, stderr
		if err := cmd.Run(); err != nil {
			if processErr, ok := err.(*exec.ExitError); ok {
				return processErr.ExitCode()
			}
			return -1
		}
		return 0
	}
	return run(ctx, args, stdout, stderr)
}
