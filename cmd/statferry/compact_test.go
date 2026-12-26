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

func TestCompactV3CLIUnsupportedOwnershipIsLocalCheckOnly(t *testing.T) {
	var requests atomic.Int32
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		requests.Add(1)
		t.Error("compact v3 attempted any network request")
		w.WriteHeader(500)
	}))
	defer server.Close()
	dir := t.TempDir()
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	state := filepath.Join(dir, "state-not-created")
	body := fmt.Sprintf(`version: 3
state_root: %s
controller: {inform_url: %s/inform, client_ownership: pve-preferred}
sources:
  routeros:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: %s
    auth: {id: statferry, secret_file: %s}
    mode: switch
  proxmox:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id: 'PRIVATE-USER@pve!audit', secret_file: %s}
`, state, server.URL, ca, secret, server.URL, ca, secret)
	cfg := writeFixture(t, dir, "compact.yaml", []byte(body))
	for _, mode := range []string{"-check", "", "-doctor", "-inspect-ports", "-init-companion", "-synthetic", "-compare-snmp", "-report-wan-media", "-trace-port-speed"} {
		t.Run(mode, func(t *testing.T) {
			args := []string{"-config", cfg}
			if mode != "" {
				args = append(args, mode)
			}
			var out, log bytes.Buffer
			code := run(t.Context(), args, &out, &log)
			if mode == "-check" {
				if code != 0 || !strings.Contains(out.String(), "run -doctor") {
					t.Fatalf("check: %d %s %s", code, out.String(), log.String())
				}
			} else if code != 1 || !strings.Contains(out.String()+log.String(), "configuration") && !strings.Contains(out.String()+log.String(), "client ownership policy") && !strings.Contains(out.String()+log.String(), "use -check") {
				t.Fatalf("unsupported mode result %d %s %s", code, out.String(), log.String())
			}
			for _, private := range []string{"PRIVATE-USER", "12345678-1234-1234-1234-123456789abc", server.URL, dir} {
				if strings.Contains(out.String()+log.String(), private) {
					t.Fatal("compact CLI leaked private path or credential")
				}
			}
			if requests.Load() != 0 {
				t.Fatal("unexpected network contact")
			}
			if _, err := os.Stat(state); !os.IsNotExist(err) {
				t.Fatal("offline check or unsupported command created state directory")
			}
		})
	}
}
