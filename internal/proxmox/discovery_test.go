package proxmox

import (
	"context"
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"statferry/internal/config"
	"strings"
	"sync"
	"testing"
	"time"
)

func discoveryConfig(t *testing.T, server *httptest.Server, selected string) *config.CompactConfig {
	t.Helper()
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	ca := write("ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw}))
	secret := write("secret", []byte("12345678-1234-1234-1234-123456789abc"))
	body := fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 1s, timeout: 1s}
controller: {inform_url: http://127.0.0.1:1234/inform}
sources:
  pve:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id: 'statferry@pve!audit', secret_file: %s}
%s`, filepath.Join(dir, "state"), server.URL, ca, secret, selected)
	path := write("config.yaml", []byte(body))
	c, err := config.LoadDoctor(path)
	if err != nil {
		t.Fatal(err)
	}
	return c.Compact
}
func TestCompactDiscoveryScopeAndPropagation(t *testing.T) {
	var mu sync.Mutex
	paths := map[string]int{}
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		paths[r.URL.Path+"?"+r.URL.RawQuery]++
		mu.Unlock()
		if r.Method != "GET" || r.Header.Get("Authorization") != authHeader {
			t.Error("unexpected method or token")
			w.WriteHeader(403)
			return
		}
		var payload string
		switch r.URL.Path {
		case "/api2/json/nodes":
			payload = `[{"node":"a","status":"online"},{"node":"b","status":"online"},{"node":"c","status":"online"},{"node":"d","status":"offline"},{"node":"e","status":"online"}]`
		case "/api2/json/access/permissions":
			if len(r.URL.Query()) != 1 {
				t.Error("not exact self ACL")
			}
			p := r.URL.Query().Get("path")
			switch p {
			case "/nodes/a":
				payload = `{"/nodes/a":{"Sys.Audit":0}}`
			case "/nodes/b":
				payload = `{"/nodes/b":{"Sys.Audit":false}}`
			case "/nodes/c":
				payload = `{"/nodes/c":{"VM.Audit":1}}`
			case "/nodes/e":
				payload = `{"/":{"Sys.Audit":1}}`
			default:
				t.Error("unexpected ACL path")
				w.WriteHeader(500)
				return
			}
		case "/api2/json/nodes/a/status", "/api2/json/nodes/b/status":
			payload = `{"pveversion":"pve-manager/9.3.1/example"}`
		default:
			t.Errorf("unexpected path %s", r.URL.Path)
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, payload)
	}))
	defer server.Close()
	c := discoveryConfig(t, server, "")
	result, err := Discover(t.Context(), c.Sources["pve"], c.Polling)
	if err != nil || !result.ValidList || len(result.Nodes) != 5 {
		t.Fatalf("discovery %+v %v", result, err)
	}
	for i, n := range result.Nodes {
		if n.Eligible != (i < 2) {
			t.Fatalf("incorrect scope %+v", n)
		}
	}
	mu.Lock()
	defer mu.Unlock()
	if len(paths) != 7 {
		t.Fatalf("unexpected request count %v", paths)
	}
}
func TestCompactDiscoveryMalformedAndFilter(t *testing.T) {
	for _, tt := range []struct {
		name, list, permission, selection string
		wantEligible                      bool
		wantList                          bool
	}{
		{"duplicate node", `[{"node":"a","status":"online"},{"node":"A","status":"online"}]`, "", "", false, false},
		{"duplicate keys", `[{"node":"a","node":"b","status":"online"}]`, "", "", false, false},
		{"alias", `[{"node":"localhost","status":"online"}]`, "", "", false, false},
		{"overflow", "[" + strings.Repeat(`{"node":"a","status":"online"},`, 64) + `{"node":"b","status":"online"}]`, "", "", false, false},
		{"wrong permission type", `[{"node":"a","status":"online"}]`, `{"/nodes/a":{"Sys.Audit":"false"}}`, "", false, true},
		{"duplicate permission", `[{"node":"a","status":"online"}]`, `{"/nodes/a":{"Sys.Audit":1,"Sys.Audit":0}}`, "", false, true},
		{"missing selected", `[{"node":"b","status":"online"}]`, "", "    nodes: [a]\n", false, true},
		{"explicit filter", `[{"node":"a","status":"online"},{"node":"b","status":"online"}]`, `{"/nodes/a":{"Sys.Audit":true}}`, "    nodes: [a]\n", true, true},
	} {
		t.Run(tt.name, func(t *testing.T) {
			server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
				var payload string
				switch r.URL.Path {
				case "/api2/json/nodes":
					payload = tt.list
				case "/api2/json/access/permissions":
					if r.URL.Query().Get("path") != "/nodes/a" || tt.permission == "" {
						t.Error("unapproved permission query")
					}
					payload = tt.permission
				case "/api2/json/nodes/a/status":
					if !tt.wantEligible {
						t.Error("unapproved status after invalid permission")
					}
					payload = `{"pveversion":"pve-manager/9.3.1/x"}`
				default:
					t.Error("unapproved API")
					w.WriteHeader(500)
					return
				}
				fmt.Fprintf(w, `{"data":%s}`, payload)
			}))
			defer server.Close()
			c := discoveryConfig(t, server, tt.selection)
			got, err := Discover(t.Context(), c.Sources["pve"], c.Polling)
			if got.ValidList != tt.wantList || (err == nil) != tt.wantList {
				t.Fatalf("discovery %+v %v", got, err)
			}
			if tt.wantList && (len(got.Nodes) != 1 || got.Nodes[0].Eligible != tt.wantEligible) {
				t.Fatalf("candidate %+v", got)
			}
		})
	}
}
func TestCompactPollRechecksACLBeforeAnyInventory(t *testing.T) {
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/api2/json/access/permissions" || r.URL.Query().Get("path") != "/nodes/a" {
			t.Error("guest or status read without ACL")
			w.WriteHeader(500)
			return
		}
		fmt.Fprint(w, `{"data":{"/nodes/a":{}}}`)
	}))
	defer server.Close()
	c := discoveryConfig(t, server, "")
	instance, err := c.PVEInstance("pve", "a")
	if err != nil {
		t.Fatal(err)
	}
	adapter, err := New(instance.Projection.Binding.SourceID, *instance.Proxmox, c.Polling)
	if err != nil {
		t.Fatal(err)
	}
	defer adapter.Close()
	ctx, cancel := context.WithTimeout(t.Context(), time.Second)
	defer cancel()
	if _, err = adapter.PollAuthorized(ctx); err != ErrDenied {
		t.Fatalf("wrong denial %v", err)
	}
}
