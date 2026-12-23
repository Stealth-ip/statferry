package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/x509"
	"encoding/pem"
	"fmt"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"statferry/internal/config"
)

const privateMarker = "redaction-marker"

func TestStartupAndConfigCheck(t *testing.T) {
	dir, fixture := configFixture(t)
	path := writeFixture(t, dir, "config.yaml", []byte(fixture))
	parsed, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	if parsed.Polling.Interval != 15*time.Second || parsed.Polling.Timeout != 5*time.Second || len(parsed.Ports) != 2 {
		t.Fatal("unexpected polling defaults or mappings")
	}
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if code := run(ctx, []string{"-config", path, "-check"}, &stdout, &stderr); code != 0 || stderr.Len() != 0 {
		t.Fatalf("config check exit %d, stderr %q", code, stderr.String())
	}
	if !strings.Contains(stdout.String(), "local mounts are valid") {
		t.Fatalf("missing config check result: %q", stdout.String())
	}
	if entries, err := os.ReadDir(filepath.Join(dir, "state")); err != nil || len(entries) != 0 {
		t.Fatalf("configuration check left state files: %v, %v", entries, err)
	}
	stdout.Reset()
	cancel()
	if code := run(ctx, []string{"-config", path}, &stdout, &stderr); code != 0 {
		t.Fatalf("service exit %d, stderr %q", code, stderr.String())
	}
	log := stderr.String()
	assertLifecycleVersion(t, log, "measured")
	for _, entry := range []string{"service started", `"telemetry":"measured"`, "service stopped"} {
		if !strings.Contains(log, entry) {
			t.Errorf("missing lifecycle log %q in %q", entry, log)
		}
	}
	if strings.Contains(log, privateMarker) {
		t.Fatal("private configuration leaked in lifecycle logs")
	}
	statePath := filepath.Join(dir, "state", "identity.json")
	first, err := os.ReadFile(statePath)
	if err != nil {
		t.Fatal("normal startup did not persist the identity")
	}
	stderr.Reset()
	if code := run(ctx, []string{"-config", path, "-synthetic"}, &stdout, &stderr); code != 0 {
		t.Fatalf("restart exit %d, stderr %q", code, stderr.String())
	}
	assertLifecycleVersion(t, stderr.String(), "synthetic")
	if !strings.Contains(stderr.String(), `"telemetry":"synthetic"`) {
		t.Fatal("synthetic mode was not selected explicitly")
	}
	second, err := os.ReadFile(statePath)
	if err != nil || !bytes.Equal(first, second) {
		t.Fatal("restart replaced the persisted identity")
	}
}

func TestCorruptIdentityFailsNormalStartupWithRedactedError(t *testing.T) {
	dir, fixture := configFixture(t)
	path := writeFixture(t, dir, "config.yaml", []byte(fixture))
	writeFixture(t, filepath.Join(dir, "state"), "identity.json", []byte(privateMarker))
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithCancel(context.Background())
	defer cancel()
	if code := run(ctx, []string{"-config", path, "-check"}, &stdout, &stderr); code != 0 {
		t.Fatal("configuration-only check inspected persisted identity")
	}
	cancel()
	if code := run(ctx, []string{"-config", path}, &stdout, &stderr); code != 1 {
		t.Fatal("normal startup did not fail closed on corrupt identity")
	}
	log := stderr.String()
	if !strings.Contains(log, "identity state rejected") || strings.Contains(log, privateMarker) ||
		strings.Contains(log, dir) || strings.Contains(log, "service started") {
		t.Fatal("corrupt state startup did not emit a redacted rejection")
	}
}

func TestInvalidConfigurationIsRedacted(t *testing.T) {
	dir, fixture := configFixture(t)
	cases := []struct {
		name string
		yaml string
		want string
	}{
		{"unknown field", fixture + privateMarker + ": true\n", "known fields"},
		{"duplicate section", fixture + "unifi: {}\n", "known fields"},
		{"second document", fixture + "---\nunifi: {}\n", "one YAML document"},
		{"bad router port", strings.Replace(fixture, ":8729", ":70000", 1), "routeros.endpoint"},
		{"bad router host", strings.Replace(fixture, privateMarker+".example", "-router.example", 1), "routeros.endpoint"},
		{"controller URL with secret", strings.Replace(fixture, "http://", "http://user:"+privateMarker+"@", 1), "unifi.inform_url"},
		{"controller URL with query", strings.Replace(fixture, "/inform", "/inform?"+privateMarker, 1), "unifi.inform_url"},
		{"missing secret file", strings.Replace(fixture, "/password", "/missing-"+privateMarker, 1), "routeros.password_file"},
		{"invalid CA", strings.Replace(fixture, "/ca.pem", "/password", 1), "routeros.ca_file"},
		{"missing state directory", strings.Replace(fixture, "/state", "/missing-state", 1), "unifi.state_dir"},
		{"duplicate port", strings.Replace(fixture, "slot: 1", "slot: 5", 1), "ports.slot"},
		{"duplicate source", strings.Replace(fixture, "lan-test", "wan-test", 1), "ports.counter_source"},
		{"missing LAN role", strings.Replace(fixture, "role: lan", "role: wan", 1), "one LAN"},
		{"inform interval too short", strings.Replace(fixture, "unifi:\n", "unifi:\n  inform_interval: 4s\n", 1), "unifi.inform_interval"},
		{"inform interval too long", strings.Replace(fixture, "unifi:\n", "unifi:\n  inform_interval: 61s\n", 1), "unifi.inform_interval"},
		{"timeout exceeds interval", fixture + "polling: {interval: 1s, timeout: 2s}\n", "polling.timeout"},
	}
	for _, testcase := range cases {
		t.Run(testcase.name, func(t *testing.T) {
			path := writeFixture(t, dir, "bad.yaml", []byte(testcase.yaml))
			var stdout, stderr bytes.Buffer
			code := run(context.Background(), []string{"-config", path, "-check"}, &stdout, &stderr)
			if code != 1 || stdout.Len() != 0 || !strings.Contains(stderr.String(), testcase.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
			}
			if strings.Contains(stderr.String(), privateMarker) || strings.Contains(stderr.String(), dir) {
				t.Fatal("private configuration leaked in configuration error")
			}
		})
	}
}

func TestBadArgumentsAreRedacted(t *testing.T) {
	var stdout, stderr bytes.Buffer
	code := run(context.Background(), []string{"-" + privateMarker}, &stdout, &stderr)
	if code != 2 || !strings.Contains(stderr.String(), "Usage") || strings.Contains(stderr.String(), privateMarker) {
		t.Fatalf("unexpected argument diagnostic %d: %q", code, stderr.String())
	}
}

func configFixture(t *testing.T) (string, string) {
	t.Helper()
	dir := t.TempDir()
	publicKey, privateKey, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	certificate := &x509.Certificate{
		SerialNumber:          big.NewInt(1),
		BasicConstraintsValid: true,
		IsCA:                  true,
	}
	der, err := x509.CreateCertificate(rand.Reader, certificate, certificate, publicKey, privateKey)
	if err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca.pem", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}))
	username := writeFixture(t, dir, "username", []byte(privateMarker))
	password := writeFixture(t, dir, "password", []byte(privateMarker))
	state := filepath.Join(dir, "state")
	if err := os.Mkdir(state, 0o700); err != nil {
		t.Fatal(err)
	}
	return dir, fmt.Sprintf(`routeros:
  endpoint: %s.example:8729
  ca_file: %q
  username_file: %q
  password_file: %q
unifi:
  inform_url: http://192.0.2.10:8080/inform
  state_dir: %q
ports:
  - {slot: 5, role: wan, counter_source: wan-test}
  - {slot: 1, role: lan, counter_source: lan-test}
`, privateMarker, ca, username, password, state)
}

func writeFixture(t *testing.T, dir, name string, data []byte) string {
	t.Helper()
	path := filepath.Join(dir, name)
	if err := os.WriteFile(path, data, 0o600); err != nil {
		t.Fatal(err)
	}
	return path
}
