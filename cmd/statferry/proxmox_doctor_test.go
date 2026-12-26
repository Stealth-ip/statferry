package main

import (
	"bytes"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
)

func TestProxmoxDoctorCLI(t *testing.T) {
	var requests atomic.Int32
	var denied atomic.Bool
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		if r.Method != "GET" || r.Header.Get("Authorization") != "PVEAPIToken=example@pve!audit=12345678-1234-1234-1234-123456789abc" {
			t.Error("unexpected method or auth")
			w.WriteHeader(500)
			return
		}
		if denied.Load() {
			w.WriteHeader(403)
			fmt.Fprint(w, privateMarker)
			return
		}
		switch r.URL.RequestURI() {
		case "/api2/json/version":
			fmt.Fprint(w, `{"data":{"version":"9.3.1"}}`)
		case "/api2/json/nodes/example-node/status":
			fmt.Fprint(w, `{"data":{"pveversion":"pve-manager/9.3.1/example"}}`)
		case "/api2/json/nodes/example-node/qemu":
			fmt.Fprint(w, `{"data":[{"vmid":100,"status":"running"}]}`)
		case "/api2/json/nodes/example-node/lxc":
			fmt.Fprint(w, `{"data":[]}`)
		case "/api2/json/nodes/example-node/qemu/100/status/current":
			fmt.Fprint(w, `{"data":{"vmid":100,"status":"running","qmpstatus":"running"}}`)
		case "/api2/json/nodes/example-node/qemu/100/config?current=1":
			fmt.Fprint(w, `{"data":{"net0":"virtio=02:00:00:00:00:44,bridge=vmbr0","description":"redaction-marker"}}`)
		default:
			t.Errorf("unexpected endpoint %s", r.URL.RequestURI())
			w.WriteHeader(500)
		}
	}))
	defer server.Close()
	dir := t.TempDir()
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	id := writeFixture(t, dir, "token-id", []byte("example@pve!audit"))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	yaml := fmt.Sprintf(`version: 2
source:
  id: example-source
  kind: proxmox
  proxmox:
    endpoint: %s
    ca_file: %s
    token_id_file: %s
    token_secret_file: %s
    node: example-node
    bridges: [vmbr0]
    guest_ids: [100]
projection:
  id: example-projection
  profile: USL48
  inform_url: http://192.0.2.10:8080/inform
  state_dir: %s
`, server.URL, ca, id, secret, state)
	path := writeFixture(t, dir, "config.yaml", []byte(yaml))
	var out, log bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-check"}, &out, &log); code != 0 || requests.Load() != 0 {
		t.Fatalf("check: %d %s", code, log.String())
	}
	if code := run(t.Context(), []string{"-config", path, "-synthetic"}, &out, &log); code != 1 || requests.Load() != 0 || !strings.Contains(log.String(), "requires a RouterOS configuration") {
		t.Fatalf("startup: %d %s", code, log.String())
	}
	out.Reset()
	log.Reset()
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &log); code != 0 || requests.Load() != 6 || !strings.Contains(out.String(), "1 running, 0 stopped, 0 uncertain; 1 configured NICs") {
		t.Fatalf("doctor: %d %s %s", code, out.String(), log.String())
	}
	if strings.Contains(out.String(), privateMarker) || strings.Contains(out.String(), "02:00:00:00:00:44") || strings.Contains(out.String(), server.URL) {
		t.Fatal("doctor output contains private data")
	}
	// Explicit identity is local configuration, not a claim that the
	// real bridge/FDB was observed by the PVE API.
	bridgeCfg := strings.Replace(yaml, "  profile: USL48", "  profile: USL48\n  bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:77'}", 1)
	collision := strings.Replace(bridgeCfg, "00:00:5e:00:53:77", "02:00:00:00:00:44", 1)
	var informs atomic.Int32
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		informs.Add(1)
		w.WriteHeader(500)
	}))
	defer controller.Close()
	collision = strings.Replace(collision, "http://192.0.2.10:8080/inform", controller.URL+"/inform", 1)
	for _, tc := range []struct {
		flag, config string
		code         int
		message      string
	}{
		{"-check", bridgeCfg, 0, "validated"},
		{"-doctor", bridgeCfg, 0, "actual bridge MAC and parent FDB are operator-verified"},
		{"-doctor", collision, 1, "conflicts with a visible guest NIC"},
		{"", collision, 1, "conflicts with a visible guest NIC"},
	} {
		p := writeFixture(t, dir, "bridge.yaml", []byte(tc.config))
		out.Reset()
		log.Reset()
		before := requests.Load()
		args := []string{"-config", p}
		if tc.flag != "" {
			args = append(args, tc.flag)
		}
		if code := run(t.Context(), args, &out, &log); code != tc.code ||
			!strings.Contains(out.String()+log.String(), tc.message) {
			t.Fatalf("bridge identity %q: %d %s %s", tc.flag, code, out.String(), log.String())
		}
		if tc.flag == "-check" && requests.Load() != before {
			t.Fatal("bridge identity check made a network request")
		}
		if strings.Contains(out.String()+log.String(), "00:00:5e:00:53:77") || strings.Contains(out.String()+log.String(), "02:00:00:00:00:44") {
			t.Fatal("bridge diagnostics disclosed a MAC")
		}
		if entries, err := os.ReadDir(state); err != nil || len(entries) != 0 || informs.Load() != 0 {
			t.Fatal("bridge preflight created state or sent an inform")
		}
	}
	for _, invalid := range []string{
		strings.Replace(bridgeCfg, "mac: '00:00:5e:00:53:77'", "mac: '00:00:00:00:00:00'", 1),
		strings.Replace(bridgeCfg, "mac: '00:00:5e:00:53:77'", "mac: 'ff:ff:ff:ff:ff:ff'", 1),
		strings.Replace(bridgeCfg, "00:00:5e:00:53:77", "00:00:5E:00:53:77", 1),
		strings.Replace(bridgeCfg, "00:00:5e:00:53:77", "00-00-5e-00-53-77", 1),
		strings.Replace(bridgeCfg, "bridge: vmbr0", "bridge: vmbr1", 1),
		strings.Replace(bridgeCfg, "bridges: [vmbr0]", "bridges: [vmbr0,vmbr1]", 1),
		strings.Replace(bridgeCfg, "bridges: [vmbr0]", "bridges: [vmbr0,vmbr0]", 1),
		strings.Replace(bridgeCfg, "  bridge_identity:", "  uplink: {parent_mac: '00:00:5e:00:53:77', parent_port: 2}\n  bridge_identity:", 1),
		strings.Replace(bridgeCfg, "bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:77'}", "bridge_identity: {}", 1),
	} {
		path := writeFixture(t, dir, "bridge-invalid.yaml", []byte(invalid))
		out.Reset()
		log.Reset()
		before := requests.Load()
		if code := run(t.Context(), []string{"-config", path, "-check"}, &out, &log); code != 1 ||
			requests.Load() != before {
			t.Fatal("invalid declared bridge identity accepted or queried")
		}
	}
	denied.Store(true)
	out.Reset()
	log.Reset()
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &log); code != 1 || !strings.Contains(out.String(), "audit permission denied") || strings.Contains(out.String(), privateMarker) {
		t.Fatalf("denied: %d %s", code, out.String())
	}
	if files, err := os.ReadDir(state); err != nil || len(files) != 0 {
		t.Fatal("doctor modified identity state")
	}
	for _, invalid := range []string{
		strings.Replace(yaml, "https://", "http://", 1),
		strings.Replace(yaml, "node: example-node", "node: ../"+privateMarker, 1),
		strings.Replace(yaml, "bridges: [vmbr0]", "bridges: []", 1),
		strings.Replace(yaml, "guest_ids: [100]", "guest_ids: [100,100]", 1),
		strings.Replace(yaml, "guest_ids: [100]", "guest_ids: []", 1),
		strings.Replace(yaml, "kind: proxmox", "kind: routeros", 1),
	} {
		p := writeFixture(t, dir, "invalid.yaml", []byte(invalid))
		out.Reset()
		log.Reset()
		if code := run(t.Context(), []string{"-config", p, "-check"}, &out, &log); code != 1 || strings.Contains(log.String(), privateMarker) {
			t.Fatal("check accepted invalid source or disclosed private marker")
		}
	}
	if err := os.WriteFile(id, []byte("root@pam!audit"), 0600); err != nil {
		t.Fatal(err)
	}
	out.Reset()
	log.Reset()
	if code := run(t.Context(), []string{"-config", path, "-check"}, &out, &log); code != 1 || !strings.Contains(log.String(), "non-root") {
		t.Fatal("root token accepted")
	}
}
