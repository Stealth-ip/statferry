package main

import (
	"bytes"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
)

var testProjectionBinding = identity.Binding{SourceKind: "routeros", SourceID: "lab-router", ProjectionID: "lab-device"}

// Compose a v2 equivalent of the shared loopback RouterOS fixture. Only
// credential mount names and test endpoints are carried into the new schema.
func versionedRouterFixture(legacy, model, switchOptions string) string {
	kind := "routeros:\n"
	index := strings.Index(legacy, kind)
	router, _, _ := strings.Cut(legacy[index+len(kind):], "unifi:\n")
	unifi := legacy[strings.Index(legacy, "unifi:\n")+len("unifi:\n"):]
	var output strings.Builder
	output.WriteString("version: 2\nsource:\n  kind: routeros\n  id: lab-router\n  routeros:\n")
	for _, line := range strings.Split(strings.TrimSpace(router), "\n") {
		fmt.Fprintf(&output, "    %s\n", strings.TrimSpace(line))
	}
	fmt.Fprintf(&output, "projection:\n  id: lab-device\n  profile: %s\n%s", model, switchOptions)
	for _, line := range strings.Split(unifi, "\n") {
		switch {
		case strings.HasPrefix(line, "  inform_"), strings.HasPrefix(line, "  state_dir:"),
			strings.HasPrefix(line, "polling:"):
			output.WriteString(line + "\n")
		}
	}
	return output.String()
}

func TestVersionedRouterOSProjectionUsesExistingMeasuredPath(t *testing.T) {
	t.Parallel()
	checkSwitchOnlyMeasured(t, "ether1", "ether1", false, 1, true)
}

func TestVersionedRouterOSGatewayCheck(t *testing.T) {
	dir, legacy := configFixture(t)
	path := writeFixture(t, dir, "versioned.yaml", []byte(versionedRouterFixture(legacy, profile.GatewayFiber, "")))
	var out, log bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-check"}, &out, &log); code != 0 {
		t.Fatalf("gateway check: %d %s", code, log.String())
	}
	settings, err := config.Load(path)
	if err != nil || settings.Mode != "gateway" || settings.Projection.Binding != testProjectionBinding ||
		settings.Projection.Model != profile.GatewayFiber || len(settings.Ports) != 0 {
		t.Fatalf("unexpected v2 gateway translation: %v", err)
	}
	state, err := openGatewayState(settings)
	if err != nil {
		t.Fatal(err)
	}
	defer state.Close()
	if record := state.Current(); record.Version != 2 || record.Model != profile.GatewayFiber || record.Binding != testProjectionBinding {
		t.Fatal("gateway did not bind its v2 identity")
	}
}

func TestVersionedUSL48CheckIsOfflineOnly(t *testing.T) {
	dir := filepath.Join(t.TempDir(), "state")
	if err := os.Mkdir(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	cfg := fmt.Sprintf(`version: 2
source: {kind: proxmox, id: lab-cluster}
projection:
  id: lab-node
  profile: USL48
  inform_url: http://192.0.2.10:8080/inform
  state_dir: %s
`, dir)
	path := writeFixture(t, t.TempDir(), "versioned.yaml", []byte(cfg))
	for _, tt := range []struct {
		flag, want string
		code       int
	}{
		{"-check", "offline-only", 0},
		{"-doctor", "Live Proxmox diagnostics are not available", 1},
		{"-inspect-ports", "require unversioned configuration", 1},
		{"", "live Proxmox support is not available", 1},
	} {
		t.Run(tt.flag, func(t *testing.T) {
			var out, log bytes.Buffer
			args := []string{"-config", path}
			if tt.flag != "" {
				args = append(args, tt.flag)
			}
			if code := run(t.Context(), args, &out, &log); code != tt.code ||
				!strings.Contains(out.String()+log.String(), tt.want) {
				t.Fatalf("exit %d, stdout %q, stderr %q", code, out.String(), log.String())
			}
		})
	}
	if files, err := os.ReadDir(dir); err != nil || len(files) != 0 {
		t.Fatalf("offline configuration created state: %v %v", files, err)
	}
}

func TestVersionedConfigRejectsInvalidShapesWithoutDisclosure(t *testing.T) {
	dir, legacy := configFixture(t)
	base := versionedRouterFixture(legacy, profile.Flex25G8PoE, "")
	for _, tt := range []struct {
		name, bad string
	}{
		{"other version", strings.Replace(base, "version: 2", "version: 3", 1)},
		{"string version", strings.Replace(base, "version: 2", "version: '2'", 1)},
		{"duplicate version", base + "version: 2\n"},
		{"mixed legacy", base + "unifi: {}\n"},
		{"mixed legacy null", base + "ports: null\n"},
		{"unknown scope", base + privateMarker + ": true\n"},
		{"unknown nested option", strings.Replace(base, "projection:\n", "projection:\n  "+privateMarker+": true\n", 1)},
		{"explicit alias", strings.Replace(base, "source:\n", "source: &x\n", 1)},
		{"explicit merge", strings.Replace(base, "  kind: routeros", "  <<: {kind: routeros}", 1)},
		{"second document", base + "---\nversion: 2\n"},
		{"unknown source", strings.Replace(base, "kind: routeros", "kind: docker", 1)},
		{"wrong source/model", strings.Replace(base, "USWED37", "USL48", 1)},
		{"missing source options", strings.Replace(base, "kind: routeros", "kind: proxmox", 1)},
		{"unknown model", strings.Replace(base, "USWED37", privateMarker, 1)},
		{"invalid projection id", strings.Replace(base, "id: lab-device", "id: /"+privateMarker, 1)},
		{"conflicting projection identity", strings.Replace(base, "projection:\n", "projection:\n  id: duplicate\n", 1)},
		{"Proxmox bridge identity on RouterOS", strings.Replace(base, "projection:\n", "projection:\n  bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:77'}\n", 1)},
		{"invalid switch MAC", strings.Replace(base, "projection:\n", "projection:\n  switch: {mac: 'ff:ff:ff:ff:ff:ff'}\n", 1)},
	} {
		t.Run(tt.name, func(t *testing.T) {
			path := writeFixture(t, dir, "invalid.yaml", []byte(tt.bad))
			var stdout, stderr bytes.Buffer
			if code := run(t.Context(), []string{"-config", path, "-check"}, &stdout, &stderr); code != 1 ||
				stdout.Len() != 0 || strings.Contains(stderr.String(), privateMarker) || strings.Contains(stderr.String(), dir) {
				t.Fatalf("accepted or exposed invalid configuration: %d %q %q", code, stdout.String(), stderr.String())
			}
		})
	}
}

func TestVersionedCheckRejectsLegacyStateBeforeStartup(t *testing.T) {
	dir, legacy := configFixture(t)
	stateDir := filepath.Join(dir, "state")
	const url = "http://192.0.2.10:8080/inform"
	state, err := identity.OpenCompanion(stateDir, url)
	if err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	conf := versionedRouterFixture(legacy, profile.Flex25G8PoE, "")
	path := writeFixture(t, dir, "versioned.yaml", []byte(conf))
	for _, flag := range []string{"-check", "-doctor", ""} {
		args := []string{"-config", path}
		if flag != "" {
			args = append(args, flag)
		}
		var out, log bytes.Buffer
		if code := run(t.Context(), args, &out, &log); code != 1 ||
			!strings.Contains(out.String()+log.String(), "identity state is invalid or unsupported") {
			t.Fatalf("expected redacted state rejection: %d %q %q", code, out.String(), log.String())
		}
	}
}
