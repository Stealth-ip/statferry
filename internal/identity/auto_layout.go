package identity

import (
	"bytes"
	"errors"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"syscall"
)

const autoLayoutName = ".automatic-wan-layout"

// AutomaticWANSlot returns the controller-confirmed slot, or the default
// layout established before a fresh auto-mode adoption. The proof is separate
// from identity.json so older releases can continue reading the identity.
// Only the synthetic identity and virtual slot are stored, never RouterOS
// interface names or discovered topology. Call before sending any informs.
func (s *Store) AutomaticWANSlot(defaultSlot int) (int, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil || s.data.Model != Model || defaultSlot < 1 || defaultSlot > 7 {
		return 0, ErrInvalid
	}
	if slot := s.data.Session.VirtualWANSlot; slot != 0 {
		return slot, nil
	}
	want := []byte("v1\n" + s.data.MAC + "\n" + strconv.Itoa(defaultSlot) + "\n")
	path := filepath.Join(s.dir.Name(), autoLayoutName)
	file, err := openPrivate(path, syscall.O_RDONLY)
	if err == nil {
		data, readErr := io.ReadAll(io.LimitReader(file, 256))
		closeErr := file.Close()
		if readErr != nil || closeErr != nil || !bytes.Equal(data, want) {
			return 0, errors.New("automatic WAN layout proof is invalid; retain explicit ports")
		}
		return defaultSlot, nil
	}
	if !errors.Is(err, os.ErrNotExist) {
		return 0, errors.New("automatic WAN layout proof is unavailable; retain explicit ports")
	}
	if s.data.Session.Adopted {
		return 0, errors.New("adopted identity has no confirmed WAN slot or automatic layout; retain explicit ports")
	}
	// This runs with the existing directory lock, before fresh adoption.
	tmp, err := os.CreateTemp(s.dir.Name(), ".auto-layout-*")
	if err != nil {
		return 0, ErrCommit
	}
	defer os.Remove(tmp.Name())
	_, writeErr := tmp.Write(want)
	syncErr := tmp.Sync()
	closeErr := tmp.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil || os.Rename(tmp.Name(), path) != nil {
		return 0, ErrCommit
	}
	if err := s.dir.Sync(); err != nil {
		return 0, ErrDurability
	}
	return defaultSlot, nil
}

// ClearAutomaticWANLayout invalidates proof of the default layout before
// starting explicit/manual mode. The actual controller slot in Session is
// not modified. This prevents a later auto-mode restart assuming that an
// intervening manual configuration kept the default slot.
func (s *Store) ClearAutomaticWANLayout() error {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.lock == nil {
		return errUnavailable
	}
	err := os.Remove(filepath.Join(s.dir.Name(), autoLayoutName))
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return ErrCommit
	}
	if err := s.dir.Sync(); err != nil {
		return ErrDurability
	}
	return nil
}

// CheckCompanionWANLayout refuses an adopted unknown or conflicting slot
// without changing proof/session state. Fresh stores may use default slot 5.
func CheckCompanionWANLayout(dir, informURL string, binding Binding) error {
	if err := validateProjectionRequest(Model, "", binding); err != nil {
		return err
	}
	r, err := readRecord(filepath.Join(dir, recordName), false)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	if err = matchRecord(r, informURL, Model, "", binding); err != nil {
		return err
	}
	slot := r.Session.VirtualWANSlot
	if slot == 6 {
		return errors.New("saved WAN slot overlaps compact companion logical uplink")
	}
	if slot != 0 {
		return nil
	}
	want := []byte("v1\n" + r.MAC + "\n5\n")
	f, err := openPrivate(filepath.Join(dir, autoLayoutName), syscall.O_RDONLY)
	if errors.Is(err, os.ErrNotExist) && !r.Session.Adopted {
		return nil
	}
	if err != nil {
		return errors.New("compact companion requires confirmed automatic WAN layout")
	}
	data, re := io.ReadAll(io.LimitReader(f, 256))
	ce := f.Close()
	if re != nil || ce != nil || !bytes.Equal(data, want) {
		return errors.New("compact companion automatic WAN layout proof invalid")
	}
	return nil
}
