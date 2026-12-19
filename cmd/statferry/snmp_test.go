package main

import (
	"bytes"
	"context"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/snmp"
	"statferry/internal/telemetry"
)

func TestSNMPComparisonDoesNotOpenIdentity(t *testing.T) {
	dir, fixture := configFixture(t)
	path := writeFixture(t, dir, "config.yaml", []byte(fixture))
	var stdout, stderr bytes.Buffer
	if code := run(context.Background(), []string{"-config", path, "-compare-snmp"}, &stdout, &stderr); code != 1 ||
		stdout.Len() != 0 || !strings.Contains(stderr.String(), "requires an snmp configuration section") {
		t.Fatalf("exit %d, stdout %q, stderr %q", code, stdout.String(), stderr.String())
	}
	entries, err := os.ReadDir(filepath.Join(dir, "state"))
	if err != nil || len(entries) != 0 {
		t.Fatal("diagnostic touched UniFi identity state")
	}
}

func TestSNMPComparisonMappingAndRedaction(t *testing.T) {
	dir, fixture := configFixture(t)
	username := writeFixture(t, dir, "snmp-user", []byte("test-user"))
	auth := writeFixture(t, dir, "snmp-auth", []byte("test-auth-password"))
	privacy := writeFixture(t, dir, "snmp-privacy", []byte("test-priv-password"))
	optional := "\nsnmp:\n  endpoint: '192.0.2.10:161'\n  username_file: " + username + "\n  auth_protocol: sha1\n  auth_password_file: " + auth +
		"\n  privacy_password_file: " + privacy + "\n  interface_indices: {wan-test: 42, lan-test: 43}\n"
	if _, err := config.Load(writeFixture(t, dir, "snmp.yaml", []byte(fixture+optional))); err != nil {
		t.Fatalf("SNMP comparison config rejected: %v", err)
	}
	for _, test := range []struct {
		old, replacement, reason string
	}{
		{"192.0.2.10:161", privateMarker + ".example:161", "snmp.endpoint"},
		{"lan-test: 43", privateMarker + ": 43", "snmp.interface_indices"},
		{"lan-test: 43", "lan-test: 42", "snmp.interface_indices"},
		{"lan-test: 43", "lan-test: 0", "snmp.interface_indices"},
		{"auth_protocol: sha1", "auth_protocol: md5", "snmp.auth_protocol"},
		{privacy, auth, "snmp.privacy_password_file"},
	} {
		yaml := strings.Replace(optional, test.old, test.replacement, 1)
		_, err := config.Load(writeFixture(t, dir, "snmp-invalid.yaml", []byte(fixture+yaml)))
		if err == nil || !strings.Contains(err.Error(), test.reason) || strings.Contains(err.Error(), privateMarker) || strings.Contains(err.Error(), dir) {
			t.Fatalf("invalid or revealing configuration error: %v", err)
		}
	}
}

func TestSNMPComparisonBracketsEachDirection(t *testing.T) {
	now := time.Now()
	ports := []config.Port{{Slot: 1, CounterSource: "lan"}, {Slot: 5, CounterSource: "wan"}}
	before := telemetry.Sample{ObservedAt: now, Resources: &telemetry.Resources{Uptime: time.Minute}, Interfaces: []telemetry.Interface{
		{Name: "wan", RXBytes: 1000, TXBytes: 2000},
	}}
	between := snmp.Observation{ObservedAt: now.Add(time.Second), Interfaces: map[string]snmp.Counters{
		"wan": {RXBytes: 1001, TXBytes: 2000},
	}}
	after := telemetry.Sample{ObservedAt: now.Add(2 * time.Second), Resources: &telemetry.Resources{Uptime: 62 * time.Second}, Interfaces: []telemetry.Interface{
		{Name: "wan", RXBytes: 1001, TXBytes: 2010},
	}}
	result, ok, err := compareCounters(ports, before, between, after)
	if err != nil || !ok || len(result.Ports) != 1 || result.Ports[0].Slot != 5 {
		t.Fatalf("unexpected comparison %v, %v, %v", result, ok, err)
	}
	between.Interfaces["wan"] = snmp.Counters{RXBytes: 999, TXBytes: 2010}
	result, ok, err = compareCounters(ports, before, between, after)
	if err != nil || ok || len(result.Ports) != 1 || result.Ports[0].RXInBracket || !result.Ports[0].TXInBracket {
		t.Fatalf("expected a separate RX mismatch, got %v, %v, %v", result, ok, err)
	}
	duplicate := after
	duplicate.Interfaces = append(duplicate.Interfaces, duplicate.Interfaces[0])
	for _, invalid := range []telemetry.Sample{
		duplicate,
		{ObservedAt: after.ObservedAt, Resources: after.Resources},
		{ObservedAt: after.ObservedAt, Resources: &telemetry.Resources{Uptime: time.Second}, Interfaces: after.Interfaces},
	} {
		if _, ok, err := compareCounters(ports, before, between, invalid); ok || err == nil {
			t.Fatal("accepted missing, ambiguous, or reset API observations")
		}
	}
}
