package identity

import (
	"bytes"
	"os"
	"path/filepath"
	"testing"
)

func TestAutomaticWANLayoutLifecycle(t *testing.T) {
	dir := privateStateDir(t)
	url := "http://192.0.2.10:8080/inform"
	open := func() *Store {
		t.Helper()
		store, err := Open(dir, url)
		if err != nil {
			t.Fatal(err)
		}
		return store
	}
	store := open()
	initial := store.Current()
	if slot, err := store.AutomaticWANSlot(5); err != nil || slot != 5 {
		t.Fatalf("fresh layout: %d, %v", slot, err)
	}
	if store.Current() != initial {
		t.Fatal("fresh virtual layout modified identity")
	}
	adopted := Session{Adopted: true, Key: "0123456789abcdef0123456789abcdef", Mode: GCM}
	if err := store.SaveSession(adopted); err != nil {
		t.Fatal(err)
	}
	prior, err := os.ReadFile(filepath.Join(dir, recordName))
	if err != nil {
		t.Fatal(err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}

	// Same identity can restart even when the controller did not send a
	// nondefault WAN assignment. identity.json stays readable by old code.
	store = open()
	if slot, err := store.AutomaticWANSlot(5); err != nil || slot != 5 {
		t.Fatalf("restart: %d, %v", slot, err)
	}
	after, err := os.ReadFile(filepath.Join(dir, recordName))
	if err != nil || !bytes.Equal(prior, after) {
		t.Fatal("restart rewrote identity record")
	}
	// An intervening manual run removes the proof. An old adopted record
	// cannot establish its prior WAN position just because slot 5 is default.
	if err := store.ClearAutomaticWANLayout(); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AutomaticWANSlot(5); err == nil {
		t.Fatal("guessed unknown adopted layout")
	}
	// A known controller-assigned slot always takes precedence.
	adopted.ConfigVersion, adopted.VirtualWANSlot = "v2", 7
	if err := store.SaveSession(adopted); err != nil {
		t.Fatal(err)
	}
	if slot, err := store.AutomaticWANSlot(5); err != nil || slot != 7 {
		t.Fatalf("known stored slot: %d, %v", slot, err)
	}
	if err := store.Close(); err != nil {
		t.Fatal(err)
	}
}

func TestAutomaticWANLayoutRejectsCorruptOrForeignProof(t *testing.T) {
	dir := privateStateDir(t)
	store, err := Open(dir, "http://192.0.2.10:8080/inform")
	if err != nil {
		t.Fatal(err)
	}
	defer store.Close()
	if err := os.WriteFile(filepath.Join(dir, autoLayoutName), []byte("v1\n02:00:00:00:00:01\n5\n"), 0600); err != nil {
		t.Fatal(err)
	}
	if _, err := store.AutomaticWANSlot(5); err == nil {
		t.Fatal("accepted proof from a different identity")
	}
}
