package proxmox

import (
	"context"
	"encoding/pem"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"sync"
	"testing"
	"time"

	"statferry/internal/config"
)

const authHeader = "PVEAPIToken=statferry@pve!audit=12345678-1234-1234-1234-123456789abc"
const nodePath = "/api2/json/nodes/lab-node"

func fixture(t *testing.T, handler http.HandlerFunc) (config.Proxmox, config.Polling) {
	t.Helper()
	server := httptest.NewTLSServer(handler)
	t.Cleanup(server.Close)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		path := filepath.Join(dir, name)
		if err := os.WriteFile(path, data, 0600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	ca := write("ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	return config.Proxmox{Endpoint: server.URL, CAFile: ca, TokenIDFile: write("id", []byte("statferry@pve!audit\n")), TokenSecretFile: write("secret", []byte("12345678-1234-1234-1234-123456789abc\n")), Node: "lab-node", Cluster: "lab-cluster", Bridges: []string{"vmbr0"}, GuestIDs: []int{100, 101, 102, 103}}, config.Polling{Interval: time.Second, Timeout: time.Second}
}

func fixtureResponses() map[string]string {
	return map[string]string{
		"/api2/json/version":                    `{"version":"9.3.1"}`,
		"/api2/json/cluster/status":             `[{"type":"cluster","name":"lab-cluster","quorate":true},{"type":"node","name":"lab-node","online":true},{"type":"node","name":"other-node","online":1}]`,
		nodePath + "/network/vmbr0":             `{"iface":"vmbr0","type":"bridge","method":"static","cidr":"192.0.2.2/24","address":"192.0.2.2"}`,
		nodePath + "/status":                    `{"pveversion":"pve-manager/9.3.1/example"}`,
		nodePath + "/qemu":                      `[{"vmid":100,"status":"running"},{"vmid":102,"status":"running"},{"vmid":103,"status":"stopped","template":1},{"vmid":500,"status":"running"}]`,
		nodePath + "/lxc":                       `[{"vmid":101,"status":"stopped"}]`,
		nodePath + "/qemu/100/status/current":   `{"vmid":100,"status":"running","qmpstatus":"running"}`,
		nodePath + "/qemu/100/config?current=1": `{"net0":"virtio=02:00:00:00:00:01,bridge=vmbr0,tag=40,trunks=1;20-22","net2":"virtio=02:00:00:00:00:02,bridge=excluded","net3":"virtio=02:00:00:00:00:03,bridge=vmbr0,link_down=1","cipassword":"PRIVATE-RAW"}`,
		nodePath + "/qemu/102/status/current":   `{"vmid":102,"status":"running","qmpstatus":"paused"}`,
		nodePath + "/qemu/102/config?current=1": `{"net0":"virtio=02:00:00:00:00:05,bridge=vmbr0"}`,
		nodePath + "/lxc/101/status/current":    `{"vmid":101,"status":"stopped"}`,
		nodePath + "/lxc/101/config?current=1":  `{"net0":"name=eth0,bridge=vmbr0,hwaddr=02:00:00:00:00:04,ip=192.0.2.3/24,type=veth,tag=5"}`,
	}
}

func TestInventoryScopedAndReadOnly(t *testing.T) {
	responses := fixtureResponses()
	settings, polling := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" || r.Header.Get("Authorization") != authHeader {
			t.Error("unexpected method or token")
		}
		value, ok := responses[r.URL.RequestURI()]
		if !ok {
			t.Errorf("unapproved request %s", r.URL.RequestURI())
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, value)
	})
	settings.NativeVLAN = 20
	a, err := New("lab-source", settings, polling)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	got, err := a.Poll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	if got.ObservedAt.IsZero() || !got.VisibleOnly || got.Node != "lab-node" || len(got.Guests) != 3 || got.ManagementIPv4.Bridge != "vmbr0" || got.ManagementIPv4.Addr.String() != "192.0.2.2" {
		t.Fatalf("wrong selected inventory: %+v", got)
	}
	g := got.Guests
	if g[0].State != Running || g[1].State != Stopped || g[2].State != Unknown || len(g[0].NICs) != 2 || len(g[1].NICs) != 1 {
		t.Fatalf("wrong guest membership/state: %+v", g)
	}
	nic := g[0].NICs[0]
	if nic.NativeVLAN != 0 || g[0].NICs[1].NativeVLAN != 20 || g[1].NICs[0].NativeVLAN != 0 || g[2].NICs[0].NativeVLAN != 20 {
		t.Fatal("native VLAN leaked to a tagged or trunk declaration")
	}
	if nic.Key.String() != "lab-source/qemu/100/net0" || nic.VLAN != 40 || nic.MAC != "02:00:00:00:00:01" || !reflect.DeepEqual(nic.Trunks, []VLANRange{{1, 1}, {20, 22}}) || !g[0].NICs[1].AdministrativelyDown || g[1].NICs[0].VLAN != 5 || g[1].NICs[0].ConfiguredIPv4.String() != "192.0.2.3" {
		t.Fatalf("wrong NIC inventory: %+v", g)
	}
}

func TestInventoryFailsClosedAndRecovers(t *testing.T) {
	for _, tt := range []struct {
		name, path, body string
		status           int
		want             error
	}{
		{"forbidden", nodePath + "/qemu/100/config?current=1", "PRIVATE-RAW", 403, ErrDenied},
		{"unauthenticated", "/api2/json/version", "PRIVATE-RAW", 401, ErrDenied},
		{"migration", nodePath + "/qemu/100/status/current", "PRIVATE-RAW", 404, ErrUnavailable},
		{"oversized", nodePath + "/lxc/101/config?current=1", strings.Repeat("x", maxResponse+1), 200, ErrResponse},
		{"bad envelope", nodePath + "/qemu", "{\"data\":null}", 200, ErrResponse},
		{"malformed NIC", nodePath + "/qemu/100/config?current=1", `{"data":{"net0":"virtio=bad,bridge=vmbr0"}}`, 200, ErrResponse},
		{"conflict", nodePath + "/lxc", `{"data":[{"vmid":100,"status":"stopped"}]}`, 200, ErrIncomplete},
		{"hidden member", nodePath + "/lxc", `{"data":[]}`, 200, ErrIncomplete},
		{"wrong cluster", "/api2/json/cluster/status", `{"data":[]}`, 200, ErrScope},
		{"wrong version", "/api2/json/version", `{"data":{"version":"7.4"}}`, 200, ErrVersion},
		{"redirect", nodePath + "/qemu", "", 302, ErrUnavailable},
	} {
		t.Run(tt.name, func(t *testing.T) {
			var mu sync.Mutex
			fail := true
			responses := fixtureResponses()
			s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				mu.Lock()
				bad := fail && r.URL.RequestURI() == tt.path
				mu.Unlock()
				if bad {
					if tt.status == 302 {
						w.Header().Set("Location", "/unexpected")
					}
					w.WriteHeader(tt.status)
					fmt.Fprint(w, tt.body)
					return
				}
				value, ok := responses[r.URL.RequestURI()]
				if !ok {
					t.Errorf("unexpected request %s", r.URL.RequestURI())
					w.WriteHeader(500)
					return
				}
				fmt.Fprintf(w, `{"data":%s}`, value)
			})
			a, err := New("lab-source", s, p)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			got, err := a.Poll(t.Context())
			if !errors.Is(err, tt.want) || !got.ObservedAt.IsZero() || len(got.Guests) != 0 || strings.Contains(fmt.Sprint(err), "PRIVATE-RAW") {
				t.Fatalf("failure exposed inventory or wrong error: %v", err)
			}
			mu.Lock()
			fail = false
			mu.Unlock()
			if got, err := a.Poll(t.Context()); err != nil || len(got.Guests) != 3 {
				t.Fatalf("recovery: %v", err)
			}
		})
	}
}

func TestInventoryDeadlineAndCancellation(t *testing.T) {
	s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) { <-r.Context().Done() })
	p.Timeout = 100 * time.Millisecond
	a, err := New("lab-source", s, p)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	start := time.Now()
	_, err = a.Poll(t.Context())
	if err == nil || time.Since(start) > time.Second {
		t.Fatalf("deadline not enforced: %v", err)
	}
	ctx, cancel := context.WithCancel(t.Context())
	cancel()
	if _, err = a.Poll(ctx); !errors.Is(err, context.Canceled) {
		t.Fatalf("cancel: %v", err)
	}
}

func TestInventoryEmptyAndTLSMismatch(t *testing.T) {
	s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if value, ok := fixtureResponses()[r.URL.RequestURI()]; ok && (r.URL.Path == "/api2/json/version" || r.URL.Path == nodePath+"/status") {
			fmt.Fprintf(w, `{"data":%s}`, value)
			return
		}
		fmt.Fprint(w, `{"data":[]}`)
	})
	s.GuestIDs = nil
	s.Cluster = ""
	a, err := New("lab-source", s, p)
	if err != nil {
		t.Fatal(err)
	}
	got, err := a.Poll(t.Context())
	a.Close()
	if err != nil || !got.VisibleOnly || got.ObservedAt.IsZero() || len(got.Guests) != 0 {
		t.Fatalf("empty visible inventory: %v", err)
	}
	// The test server's CA matches the origin. A different hostname must not
	// be accepted even though the same CA file is used.
	s.Endpoint = strings.Replace(s.Endpoint, "127.0.0.1", "localhost", 1)
	a, err = New("lab-source", s, p)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	if _, err = a.Poll(t.Context()); !errors.Is(err, ErrTransport) {
		t.Fatalf("hostname mismatch: %v", err)
	}
}

func TestOptionalProxmoxNodeUptime(t *testing.T) {
	for _, tc := range []struct {
		raw   string
		want  uint64
		valid bool
	}{
		{"86421", 86421, true},
		{"0", 0, true},
		{"", 0, false},
		{"null", 0, false},
		{"-1", 0, false},
		{"1.25", 0, false},
		{`"20"`, 0, false},
		{"9007199254740992", 0, false},
	} {
		got := parseNodeUptime([]byte(tc.raw))
		if (got != nil) != tc.valid || (got != nil && *got != tc.want) {
			t.Errorf("parseNodeUptime(%q) = %v, wanted %d (present=%v)", tc.raw, got, tc.want, tc.valid)
		}
	}
}
