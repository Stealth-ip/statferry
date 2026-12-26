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
