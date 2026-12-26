package identity

import (
	"bytes"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"statferry/internal/profile"
)

func TestProjectionBindingIsImmutableAcrossRestart(t *testing.T) {
	dir := privateStateDir(t)
	binding := Binding{SourceKind: "proxmox", SourceID: "lab-cluster", ProjectionID: "lab-node"}
	check := func(url, model string, b Binding) error { return CheckProjection(dir, url, model, "", b) }
	if err := check(informURL, profile.Switch48G2, binding); err != nil {
		t.Fatal(err)
	}
	if entries, err := os.ReadDir(dir); err != nil || len(entries) != 0 {
		t.Fatal("checking the binding created files")
	}
	state, err := OpenProjection(dir, informURL, profile.Switch48G2, "", binding)
	if err != nil {
		t.Fatal(err)
	}
	initial := state.Current()
	if initial.Version != projectionVersion || initial.Binding != binding || initial.Model != profile.Switch48G2 {
		t.Fatal("versioned state did not save the selected binding")
	}
	if _, err := OpenProjection(dir, informURL, profile.Switch48G2, "", binding); !errors.Is(err, ErrInUse) {
		t.Fatalf("projection lock: %v", err)
	}
	session := Session{Adopted: true, Key: testKey, Mode: GCM, ConfigVersion: "test"}
	changed := session
	changed.VirtualWANSlot = 5
	if err := state.SaveSession(changed); !errors.Is(err, ErrInvalid) {
		t.Fatalf("switch accepted a WAN slot: %v", err)
	}
	if err := state.SaveSession(session); err != nil {
		t.Fatal(err)
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, recordName)
	before, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	for _, tt := range []struct {
		name, url, model string
		binding          Binding
		want             error
	}{
		{"model", informURL, profile.Flex25G8PoE, binding, ErrInvalid},
		{"controller", "https://other.example.invalid/inform", profile.Switch48G2, binding, ErrBound},
		{"projection id", informURL, profile.Switch48G2, Binding{SourceKind: "proxmox", SourceID: "lab-cluster", ProjectionID: "other-node"}, ErrProjectionBound},
		{"source id", informURL, profile.Switch48G2, Binding{SourceKind: "proxmox", SourceID: "other-cluster", ProjectionID: "lab-node"}, ErrProjectionBound},
		{"source kind", informURL, profile.Switch48G2, Binding{SourceKind: "routeros", SourceID: "lab-cluster", ProjectionID: "lab-node"}, ErrProjectionBound},
	} {
		t.Run(tt.name, func(t *testing.T) {
			if err := check(tt.url, tt.model, tt.binding); !errors.Is(err, tt.want) {
				t.Fatalf("check: got %v, want %v", err, tt.want)
			}
			if got, err := OpenProjection(dir, tt.url, tt.model, "", tt.binding); got != nil || !errors.Is(err, tt.want) {
				t.Fatalf("open: got %v, want %v", err, tt.want)
			}
		})
	}
	reopened, err := OpenProjection(dir, informURL, profile.Switch48G2, "", binding)
	if err != nil {
		t.Fatal(err)
	}
	defer reopened.Close()
	initial.Session = session
	after, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(before, after) || reopened.Current() != initial {
		t.Fatal("a mismatched binding or restart rewrote the identity")
	}
}

func TestLegacyAndVersionedStateNeverConvert(t *testing.T) {
	binding := Binding{SourceKind: "routeros", SourceID: "lab-router", ProjectionID: "lab-switch"}
	for _, versioned := range []bool{false, true} {
		dir := privateStateDir(t)
		var state *Store
		var err error
		if versioned {
			state, err = OpenProjection(dir, informURL, profile.Flex25G8PoE, "", binding)
		} else {
			state, err = OpenCompanion(dir, informURL)
		}
		if err != nil {
			t.Fatal(err)
		}
		if err := state.Close(); err != nil {
			t.Fatal(err)
		}
		path := filepath.Join(dir, recordName)
		before, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		if versioned {
			if state, err = OpenCompanion(dir, informURL); state != nil || !errors.Is(err, ErrInvalid) {
				t.Fatalf("legacy open against a v2 state = %v", err)
			}
		} else {
			if bytes.Contains(before, []byte("binding")) {
				t.Fatal("v1 state acquired a v2 key")
			}
			if err := CheckProjection(dir, informURL, profile.Flex25G8PoE, "", binding); !errors.Is(err, ErrInvalid) {
				t.Fatalf("v2 check against a legacy state = %v", err)
			}
			if state, err = OpenProjection(dir, informURL, profile.Flex25G8PoE, "", binding); state != nil || !errors.Is(err, ErrInvalid) {
				t.Fatalf("v2 open against a legacy state = %v", err)
			}
		}
		after, err := os.ReadFile(path)
		if err != nil || !bytes.Equal(before, after) {
			t.Fatal("wrong schema rewrote existing identity")
		}
	}
}
