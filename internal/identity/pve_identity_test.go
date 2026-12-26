package identity

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"statferry/internal/profile"
)

func TestPVEIdentityOnlyAdoptionAndImmutableScope(t *testing.T) {
	dir := privateStateDir(t)
	binding := Binding{SourceKind: "proxmox", SourceID: "lab-source", ProjectionID: "node-a", Node: "node-a", Cluster: "lab", SourceEndpoint: "https://example.invalid:8006/api2/json"}
	open := func() *Store {
		t.Helper()
		s, err := OpenProjection(dir, informURL, profile.Switch48G2, "", binding)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	session := Session{Adopted: true, Mode: GCM, Key: testKey, ConfigVersion: "saved"}
	if err := s.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	record := s.Current()
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	legacyPath := filepath.Join(dir, "pve-slots.json")
	if _, err := os.Lstat(legacyPath); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("new adoption persisted slot positions")
	}
	for _, change := range []func(*Binding){
		func(b *Binding) { b.Node = "node-b" }, func(b *Binding) { b.Cluster = "another" }, func(b *Binding) { b.SourceEndpoint = "https://another.invalid/api2/json" }, func(b *Binding) { b.SourceID = "other-source" }, func(b *Binding) { b.ProjectionID = "other-projection" },
	} {
		other := binding
		change(&other)
		if err := CheckProjection(dir, informURL, profile.Switch48G2, "", other); !errors.Is(err, ErrProjectionBound) {
			t.Fatal("changed scope accepted")
		}
	}
	if err := CheckProjection(dir, "http://192.0.2.11/inform", profile.Switch48G2, "", binding); !errors.Is(err, ErrBound) {
		t.Fatal("changed controller accepted")
	}
	// Missing or arbitrary legacy layout must not affect identity. An existing
	// artifact (even invalid as a layout) is neither read nor changed.
	if err := CheckProjection(dir, informURL, profile.Switch48G2, "", binding); err != nil {
		t.Fatal("adopted identity incorrectly required slot artifact")
	}
	legacy := []byte("old append-only artifact intentionally not parsed")
	if err := os.WriteFile(legacyPath, legacy, 0600); err != nil {
		t.Fatal(err)
	}
	beforeInfo, err := os.Stat(legacyPath)
	if err != nil {
		t.Fatal(err)
	}
	if err := CheckProjection(dir, informURL, profile.Switch48G2, "", binding); err != nil {
		t.Fatal("check opened legacy artifact")
	}
	s = open()
	if s.Current() != record {
		t.Fatal("identity/session changed across restart")
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	after, err := os.ReadFile(legacyPath)
	if err != nil || !bytes.Equal(legacy, after) {
		t.Fatal("legacy file was rewritten")
	}
	afterInfo, err := os.Stat(legacyPath)
	if err != nil || !beforeInfo.ModTime().Equal(afterInfo.ModTime()) || beforeInfo.Mode() != afterInfo.Mode() {
		t.Fatal("legacy artifact attributes changed")
	}
}
