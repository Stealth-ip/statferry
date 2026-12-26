package identity

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"statferry/internal/profile"
)

func pveTestBinding() Binding {
	return Binding{SourceKind: "proxmox", SourceID: "lab-source", ProjectionID: "node-a", Node: "node-a", Cluster: "lab", SourceEndpoint: "https://example.invalid:8006/api2/json"}
}
func TestPVESlotPersistenceAndImmutableNode(t *testing.T) {
	dir := privateStateDir(t)
	binding := pveTestBinding()
	open := func() *Store {
		t.Helper()
		s, err := OpenProjection(dir, informURL, profile.Switch48G2, "", binding)
		if err != nil {
			t.Fatal(err)
		}
		return s
	}
	s := open()
	if err := s.SaveSession(Session{Adopted: true, Mode: GCM, Key: testKey}); !errors.Is(err, ErrInvalid) {
		t.Fatal("adoption allowed before layout proof")
	}
	first := PVENICKey{"qemu", 100, 0}
	second := PVENICKey{"lxc", 101, 1}
	keys, overflow, err := s.EnsurePVESlots([]PVENICKey{second, first})
	if err != nil || overflow != 0 || len(keys) != 2 || keys[0] != first || keys[1] != second {
		t.Fatalf("first allocation %v", err)
	}
	session := Session{Adopted: true, Mode: GCM, Key: testKey, ConfigVersion: "saved"}
	if err := s.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, pveLayoutName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, change := range []func(*Binding){
		func(b *Binding) { b.Node = "node-b" }, func(b *Binding) { b.Cluster = "another" }, func(b *Binding) { b.SourceEndpoint = "https://another.invalid/api2/json" },
		func(b *Binding) { b.SourceID = "other-source" }, func(b *Binding) { b.ProjectionID = "other-projection" },
	} {
		other := binding
		change(&other)
		if err := CheckProjection(dir, informURL, profile.Switch48G2, "", other); !errors.Is(err, ErrProjectionBound) {
			t.Fatalf("changed scope accepted: %v", err)
		}
	}
	if err := CheckProjection(dir, "http://192.0.2.11/inform", profile.Switch48G2, "", binding); !errors.Is(err, ErrBound) {
		t.Fatal("changed controller accepted")
	}
	s = open()
	if s.Current().Session != session {
		t.Fatal("readoption after restart")
	}
	key, _, err := s.EnsurePVESlots([]PVENICKey{second})
	if err != nil || len(key) != 2 || key[0] != first {
		t.Fatal("absent key freed")
	}
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("unchanged layout rewritten")
	}
	for i := 0; i < 60; i++ {
		key = append(key, PVENICKey{"qemu", 200 + i, 0})
	}
	keys, overflow, err = s.EnsurePVESlots(key)
	if err != nil || overflow != 15 || len(keys) != PVECapacity || keys[0] != first || keys[1] != second {
		t.Fatalf("capacity: %d %d %v", len(keys), overflow, err)
	}
	if err := s.Close(); err != nil {
		t.Fatal(err)
	}
	if info, err := os.Stat(path); err != nil || info.Mode().Perm() != 0600 {
		t.Fatal("slot proof not private")
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	if err := CheckProjection(dir, informURL, profile.Switch48G2, "", binding); !errors.Is(err, ErrInvalid) {
		t.Fatal("missing adopted layout accepted")
	}
	s = open()
	defer s.Close()
	if _, _, err := s.EnsurePVESlots(nil); !errors.Is(err, ErrInvalid) {
		t.Fatal("lost adopted layout recreated")
	}
	if _, err := os.Stat(path); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("layout was replaced")
	}
}

func TestPVELayoutRejectsCorruptAndCrossIdentity(t *testing.T) {
	dir := privateStateDir(t)
	binding := pveTestBinding()
	s, err := OpenProjection(dir, informURL, profile.Switch48G2, "", binding)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err = s.EnsurePVESlots([]PVENICKey{{"qemu", 100, 0}}); err != nil {
		t.Fatal(err)
	}
	s.Close()
	path := filepath.Join(dir, pveLayoutName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, bad := range [][]byte{
		[]byte(`{"version":1,"slots":[]}`),
		bytes.Replace(before, []byte("qemu"), []byte("wrong-kind"), 1),
		bytes.Replace(before, []byte("node-a"), []byte("node-b"), 1),
		append(slicesClone(before), []byte(`{}`)...),
	} {
		if err := os.WriteFile(path, bad, 0600); err != nil {
			t.Fatal(err)
		}
		if err := CheckProjection(dir, informURL, profile.Switch48G2, "", binding); !errors.Is(err, ErrInvalid) {
			t.Fatal("corrupt layout accepted")
		}
	}
	if err := os.WriteFile(path, before, 0644); err != nil {
		t.Fatal(err)
	}
	if err := os.Chmod(path, 0644); err != nil {
		t.Fatal(err)
	}
	if err := CheckProjection(dir, informURL, profile.Switch48G2, "", binding); err == nil {
		t.Fatal("insecure layout accepted")
	}
}
func slicesClone(b []byte) []byte { return append([]byte(nil), b...) }
