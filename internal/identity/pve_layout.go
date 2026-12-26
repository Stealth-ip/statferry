package identity

import (
	"bytes"
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"syscall"

	"statferry/internal/profile"
)

const pveLayoutName = "pve-slots.json"
const PVECapacity = 47
const pveLayoutLimit = 16 << 10

// PVENICKey uses the enclosing persisted source namespace, cluster and node
// binding. Its MAC, labels, status and measurements are deliberately absent.
type PVENICKey struct {
	Kind  string `json:"kind"`
	VMID  int    `json:"vmid"`
	Index int    `json:"net"`
}

func (k PVENICKey) valid() bool {
	return (k.Kind == "qemu" || k.Kind == "lxc") && k.VMID >= 100 && k.VMID <= 999999999 && k.Index >= 0 && k.Index <= 255
}

type pveLayout struct {
	Version int     `json:"version"`
	MAC     string  `json:"identity_mac"`
	Binding Binding `json:"binding"`
	// Each index plus one is a port; append-only. Empty slots are not saved.
	Keys []PVENICKey `json:"slots"`
}

func readPVELayout(dir string, r Record) (pveLayout, error) {
	file, err := openPrivate(filepath.Join(dir, pveLayoutName), syscall.O_RDONLY)
	if err != nil {
		return pveLayout{}, err
	}
	defer file.Close()
	body, err := io.ReadAll(io.LimitReader(file, pveLayoutLimit+1))
	if err != nil || len(body) > pveLayoutLimit {
		return pveLayout{}, ErrInvalid
	}
	var layout pveLayout
	d := json.NewDecoder(bytes.NewReader(body))
	d.DisallowUnknownFields()
	if d.Decode(&layout) != nil || layout.Version != 1 || layout.MAC != r.MAC || layout.Binding != r.Binding ||
		layout.Keys == nil || len(layout.Keys) > PVECapacity {
		return pveLayout{}, ErrInvalid
	}
	var extra json.RawMessage
	if d.Decode(&extra) != io.EOF {
		return pveLayout{}, ErrInvalid
	}
	seen := map[PVENICKey]bool{}
	for _, key := range layout.Keys {
		if !key.valid() || seen[key] {
			return pveLayout{}, ErrInvalid
		}
		seen[key] = true
	}
	return layout, nil
}

// EnsurePVESlots establishes the protected layout before any inform. New keys
// are assigned deterministically to previously unused slots. Existing slots,
// including absent/retired keys, are never freed or renumbered automatically.
func (s *Store) EnsurePVESlots(requested []PVENICKey) ([]PVENICKey, int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.data.Model != profile.Switch48G2 || s.data.Binding.Node == "" {
		return nil, 0, ErrInvalid
	}
	keys := slices.Clone(requested)
	seen := map[PVENICKey]bool{}
	for _, key := range keys {
		if !key.valid() || seen[key] {
			return nil, 0, ErrInvalid
		}
		seen[key] = true
	}
	if s.pveLayout == nil {
		layout, err := readPVELayout(s.dir.Name(), s.data)
		if errors.Is(err, os.ErrNotExist) && !s.data.Session.Adopted {
			layout = pveLayout{Version: 1, MAC: s.data.MAC, Binding: s.data.Binding, Keys: []PVENICKey{}}
			if err = s.replacePVELayout(layout); err != nil {
				return nil, 0, err
			}
		} else if err != nil {
			return nil, 0, ErrInvalid
		}
		s.pveLayout = &layout
	}
	slices.SortFunc(keys, func(a, b PVENICKey) int {
		if a.VMID != b.VMID {
			return a.VMID - b.VMID
		}
		if a.Kind != b.Kind {
			return strings.Compare(a.Kind, b.Kind)
		}
		return a.Index - b.Index
	})
	next := *s.pveLayout
	next.Keys = slices.Clone(next.Keys)
	overflow := 0
	for _, key := range keys {
		if slices.Contains(next.Keys, key) {
			continue
		}
		if len(next.Keys) >= PVECapacity {
			overflow++
			continue
		}
		next.Keys = append(next.Keys, key)
	}
	if len(next.Keys) != len(s.pveLayout.Keys) {
		if err := s.replacePVELayout(next); err != nil {
			return nil, 0, err
		}
		s.pveLayout = &next
	}
	return slices.Clone(s.pveLayout.Keys), overflow, nil
}

func (s *Store) replacePVELayout(layout pveLayout) error {
	dir := s.dir.Name()
	tmp, err := os.CreateTemp(dir, ".pve-layout-*")
	if err != nil {
		return ErrCommit
	}
	defer os.Remove(tmp.Name())
	writeErr := json.NewEncoder(tmp).Encode(layout)
	if writeErr == nil {
		writeErr = tmp.Sync()
	}
	closeErr := tmp.Close()
	if writeErr != nil || closeErr != nil || os.Rename(tmp.Name(), filepath.Join(dir, pveLayoutName)) != nil {
		return ErrCommit
	}
	if s.dir.Sync() != nil {
		return ErrDurability
	}
	return nil
}
