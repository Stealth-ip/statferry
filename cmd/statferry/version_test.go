package main

import (
	"bytes"
	"context"
	"encoding/json"
	"runtime/debug"
	"strings"
	"testing"
)

func TestVersionFromBuildInfo(t *testing.T) {
	const revision = "0123456789abcdef0123456789abcdef01234567"
	const injected = "abcdef0123456789abcdef0123456789abcdef01"
	info := func(vcs, commit, modified string) *debug.BuildInfo {
		return &debug.BuildInfo{Settings: []debug.BuildSetting{
			{Key: "vcs", Value: vcs},
			{Key: "vcs.revision", Value: commit},
			{Key: "vcs.modified", Value: modified},
		}}
	}
	for _, tc := range []struct {
		name, linked string
		info         *debug.BuildInfo
		want         string
	}{
		{"exact image revision", injected, nil, "sha-" + injected},
		{"image revision takes precedence", injected, info("git", revision, "true"), "sha-" + injected},
		{"native clean", "", info("git", revision, "false"), "sha-" + revision},
		{"native dirty", "", info("git", revision, "true"), "sha-" + revision + "-dirty"},
		{"unknown", "", nil, "dev"},
		{"invalid link value", privateMarker, nil, "dev"},
		{"invalid VCS revision", "", info("git", privateMarker, "false"), "dev"},
		{"short revision", "", info("git", revision[:12], "false"), "dev"},
		{"unknown dirty state", "", info("git", revision, ""), "dev"},
		{"unknown VCS", "", info("other", revision, "false"), "dev"},
	} {
		t.Run(tc.name, func(t *testing.T) {
			if got := versionFromBuildInfo(tc.linked, tc.info); got != tc.want {
				t.Fatalf("version = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestVersionCommand(t *testing.T) {
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"-version"}, &stdout, &stderr); code != 0 ||
		stdout.String() != runningVersion()+"\n" || stderr.Len() != 0 {
		t.Fatal("version command did not return one version line without configuration")
	}
	stdout.Reset()
	if code := run(context.Background(), []string{"-version", "-config", privateMarker}, &stdout, &stderr); code != 2 ||
		stdout.Len() != 0 || strings.Contains(stderr.String(), privateMarker) {
		t.Fatal("version did not reject other arguments with a redacted error")
	}
}

// Check both lifecycle messages as JSON, not incidental text in another
// log entry. The same immutable version is reported through both modes.
func assertLifecycleVersion(t *testing.T, log, telemetryMode string) {
	t.Helper()
	var events []struct {
		Msg       string `json:"msg"`
		Version   string `json:"version"`
		Telemetry string `json:"telemetry"`
	}
	for _, line := range strings.Split(strings.TrimSpace(log), "\n") {
		var event struct {
			Msg       string `json:"msg"`
			Version   string `json:"version"`
			Telemetry string `json:"telemetry"`
		}
		if err := json.Unmarshal([]byte(line), &event); err != nil {
			t.Fatal("service log was not JSON")
		}
		if event.Msg == "service started" || event.Msg == "service stopped" {
			events = append(events, event)
		}
	}
	if len(events) != 2 || events[0].Msg != "service started" || events[0].Telemetry != telemetryMode ||
		events[1].Msg != "service stopped" || events[0].Version != runningVersion() ||
		events[1].Version != events[0].Version {
		t.Fatalf("unexpected lifecycle version records: %+v", events)
	}
}
