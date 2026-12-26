package config

import (
	"encoding/pem"
	"fmt"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
)

type multiFixture struct {
	root, endpoint, ca, id, secret string
	states                         []string
}

func newMultiFixture(t *testing.T) multiFixture {
	t.Helper()
	server := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		t.Error("config attempted a network request")
		w.WriteHeader(500)
	}))
	t.Cleanup(server.Close)
	dir := t.TempDir()
	write := func(name string, data []byte) string {
		p := filepath.Join(dir, name)
		if err := os.WriteFile(p, data, 0600); err != nil {
			t.Fatal(err)
		}
		return p
	}
	f := multiFixture{root: dir, endpoint: server.URL, ca: write("ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: server.Certificate().Raw})), id: write("id", []byte("lab@pve!audit")), secret: write("secret", []byte("12345678-1234-1234-1234-123456789abc"))}
	for i := 0; i < 9; i++ {
		p := filepath.Join(dir, fmt.Sprintf("state%d", i))
		if err := os.Mkdir(p, 0700); err != nil {
			t.Fatal(err)
		}
		f.states = append(f.states, p)
	}
	return f
}
func (f multiFixture) instance(i int) string {
	return fmt.Sprintf(`  - source:
      kind: proxmox
      id: source-%d
      proxmox:
        endpoint: %s
        ca_file: %s
        token_id_file: %s
        token_secret_file: %s
        node: node-%d
        bridges: [vmbr0]
    projection:
      id: projection-%d
      profile: USL48
      inform_url: http://192.0.2.10:8080/inform
      state_dir: %s
`, i, f.endpoint, f.ca, f.id, f.secret, i, i, f.states[i])
}
func (f multiFixture) config(instances ...string) string {
	return "version: 3\ninstances:\n" + strings.Join(instances, "")
}
func (f multiFixture) write(t *testing.T, body string) string {
	t.Helper()
	p := filepath.Join(f.root, "multi.yaml")
	if err := os.WriteFile(p, []byte(body), 0600); err != nil {
		t.Fatal(err)
	}
	return p
}
func TestMultiPVEConfigStrictAndV2Defaults(t *testing.T) {
	f := newMultiFixture(t)
	first, second := f.instance(0), f.instance(1)
	second = strings.Replace(second, "      profile: USL48", "      profile: USL48\n      inform_interval: 5s", 1) + "    polling: {interval: 30s, timeout: 10s}\n"
	path := f.write(t, f.config(first, second))
	s, err := LoadDoctor(path)
	if err != nil || len(s.Instances) != 2 || s.Projection != nil || s.Proxmox != nil {
		t.Fatalf("valid v3 config: %v", err)
	}
	if s.Instances[0].Polling.Interval != 15*time.Second || s.Instances[0].Polling.Timeout != 5*time.Second || s.Instances[0].UniFi.InformInterval != 10*time.Second || s.Instances[1].Polling.Interval != 30*time.Second || s.Instances[1].Polling.Timeout != 10*time.Second || s.Instances[1].UniFi.InformInterval != 5*time.Second {
		t.Fatal("per-instance defaults or explicitly configured durations lost")
	}
	if s.Instances[0].Projection.Binding.SourceEndpoint != f.endpoint+"/api2/json" {
		t.Fatal("exact v2 binding changed")
	}
	for _, dir := range f.states[:2] {
		if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
			t.Fatal("doctor wrote identity")
		}
	}
	if _, _, err := LoadRouterOS(path); err == nil {
		t.Fatal("legacy diagnostic accepted multi config")
	}
	for name, body := range map[string]string{
		"empty":                  "version: 3\ninstances: []\n",
		"missing":                "version: 3\n",
		"mixed":                  f.config(first) + "routeros: {}\n",
		"unknown nested":         f.config(strings.Replace(first, "        node: node-0", "        node: node-0\n        unknown: true", 1)),
		"nested version":         f.config(first + "    version: 2\n"),
		"wrong kind":             f.config(strings.Replace(first, "kind: proxmox", "kind: routeros", 1)),
		"unknown projection":     f.config(strings.Replace(first, "profile: USL48", "profile: USWED37", 1)),
		"explicit zero interval": f.config(first + "    polling: {interval: 0s, timeout: 5s}\n"),
		"explicit zero inform":   f.config(strings.Replace(first, "      profile: USL48", "      profile: USL48\n      inform_interval: 0s", 1)),
		"alias":                  f.config(strings.Replace(first, "      kind: proxmox", "      kind: &source proxmox", 1)),
		"null":                   f.config(strings.Replace(first, "      profile: USL48", "      profile: null", 1)),
		"duplicate":              f.config(strings.Replace(first, "      profile: USL48", "      profile: USL48\n      profile: USL48", 1)),
		"second document":        f.config(first) + "---\nversion: 2\n",
		"too many":               f.config(f.instance(0), f.instance(1), f.instance(2), f.instance(3), f.instance(4), f.instance(5), f.instance(6), f.instance(7), f.instance(8)),
	} {
		t.Run(name, func(t *testing.T) {
			if _, err := LoadDoctor(f.write(t, body)); err == nil {
				t.Fatal("invalid v3 accepted")
			}
		})
	}
}
func TestMultiPVECrossConflictsBeforeAnyWriteProbe(t *testing.T) {
	f := newMultiFixture(t)
	first, second := f.instance(0), f.instance(1)
	alias := filepath.Join(f.root, "state-alias")
	if err := os.Symlink(f.states[0], alias); err != nil {
		t.Fatal(err)
	}
	nested := filepath.Join(f.states[0], "nested")
	if err := os.Mkdir(nested, 0700); err != nil {
		t.Fatal(err)
	}
	parent := "      uplink: {parent_mac: '02:00:00:00:00:ee', parent_port: 2}\n"
	explicit := "      bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:ec'}\n"
	// A pre-existing v2 identity must be reusable and checked read-only.
	binding := identity.Binding{SourceKind: "proxmox", SourceID: "source-0", ProjectionID: "projection-0", Node: "node-0", SourceEndpoint: f.endpoint + "/api2/json"}
	state, err := identity.OpenProjection(f.states[0], "http://192.0.2.10:8080/inform", profile.Switch48G2, "", binding)
	if err != nil {
		t.Fatal(err)
	}
	known := state.Current().MAC
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	// Use first state without identity for explicit duplicate fixture.
	cleanFirst := strings.Replace(first, f.states[0], f.states[2], 1)
	for name, body := range map[string]string{
		"source id":                   f.config(first, strings.Replace(second, "id: source-1", "id: source-0", 1)),
		"projection id":               f.config(first, strings.Replace(second, "id: projection-1", "id: projection-0", 1)),
		"origin/node":                 f.config(first, strings.Replace(second, "node: node-1", "node: node-0", 1)),
		"state identical":             f.config(first, strings.Replace(second, f.states[1], f.states[0], 1)),
		"state alias":                 f.config(first, strings.Replace(second, f.states[1], alias, 1)),
		"state nested":                f.config(first, strings.Replace(second, f.states[1], nested, 1)),
		"parent slot":                 f.config(first+parent, second+parent),
		"explicit MAC duplicate":      f.config(cleanFirst+explicit, second+explicit),
		"existing identity conflict":  f.config(first, second+"      bridge_identity: {bridge: vmbr0, mac: '"+known+"'}\n"),
		"existing identity vs parent": f.config(first, second+"      uplink: {parent_mac: '"+known+"', parent_port: 2}\n"),
	} {
		t.Run(name, func(t *testing.T) {
			probes := 0
			if _, err := loadWithDirectoryCheck(f.write(t, body), func(string) bool { probes++; return true }); err == nil || probes != 0 {
				t.Fatal("cross-instance conflict accepted or probed writes before structural validation")
			}
		})
	}
	probes := 0
	if _, err := loadWithDirectoryCheck(f.write(t, f.config(first, second)), func(string) bool { probes++; return true }); err != nil || probes != 2 {
		t.Fatalf("existing v2 identity failed v3 reuse: %v", err)
	}
}
func TestCanonicalPVEOriginPreservesExactBinding(t *testing.T) {
	for _, endpoint := range []string{"https://PVE.Example.invalid", "https://pve.example.invalid:443", "https://pve.example.invalid:0443/"} {
		p := Proxmox{Endpoint: endpoint}
		got, err := p.CanonicalOrigin()
		if err != nil || got != "https://pve.example.invalid:443" {
			t.Fatalf("origin %q %v", got, err)
		}
	}
}
