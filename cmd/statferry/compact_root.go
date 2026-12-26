package main

import (
	"errors"
	"os"
	"sync"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/projection"
)

var errCompactDeviceAdmission = errors.New("compact device identity temporarily unavailable")

// compactIdentityRoot is shared by all compiled-in compact sources. Only
// local state/identity work occurs under mu; API and inform I/O stays outside.
type compactIdentityRoot struct {
	config *config.CompactConfig
	coord  *projection.PVEMulti
	mu     sync.Mutex
	lock   *os.File
}

func (r *compactIdentityRoot) close() {
	r.mu.Lock()
	defer r.mu.Unlock()
	if r.lock != nil {
		r.lock.Close()
		r.lock = nil
	}
}
func (r *compactIdentityRoot) preflightLocked(extra []config.Config) (map[string]config.PVEInstanceMetadata, error) {
	meta, known, err := compactConfiguredPreflight(r.config)
	if err != nil {
		return nil, err
	}
	metadata, err := meta.PreflightInstances(append(known, extra...))
	if err != nil {
		return nil, err
	}
	r.coord.ReserveKnownMACs(meta.ReservedMACs())
	return metadata, nil
}
func (r *compactIdentityRoot) preflight(extra []config.Config) (map[string]config.PVEInstanceMetadata, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	return r.preflightLocked(extra)
}
func (r *compactIdentityRoot) ensureLocked() error {
	if r.lock != nil {
		return nil
	}
	var err error
	r.lock, err = r.config.LockCompactRoot()
	return err
}

// open validates every configured and current identity under one root lock,
// then commits only the selected projection. New saved MACs are globally
// validated/reserved before returning any informer-capable store.
func (r *compactIdentityRoot) open(settings config.Config, extras []config.Config, fresh func() bool) (*identity.Store, config.PVEInstanceMetadata, error) {
	r.mu.Lock()
	defer r.mu.Unlock()
	if fresh == nil || !fresh() {
		return nil, config.PVEInstanceMetadata{}, projection.ErrInventory
	}
	all := append(append([]config.Config(nil), extras...), settings)
	if _, err := r.preflightLocked(all); err != nil {
		return nil, config.PVEInstanceMetadata{}, err
	}
	if !fresh() {
		return nil, config.PVEInstanceMetadata{}, projection.ErrInventory
	}
	if err := r.ensureLocked(); err != nil {
		return nil, config.PVEInstanceMetadata{}, err
	}
	if _, err := r.preflightLocked(all); err != nil {
		return nil, config.PVEInstanceMetadata{}, err
	}
	if !fresh() {
		return nil, config.PVEInstanceMetadata{}, projection.ErrInventory
	}
	if err := r.config.PrepareStateDirectory(settings.UniFi.StateDir); err != nil {
		return nil, config.PVEInstanceMetadata{}, err
	}
	if !fresh() {
		return nil, config.PVEInstanceMetadata{}, projection.ErrInventory
	}
	p := settings.Projection
	explicit := p.Binding.BridgeMAC
	if !p.IsProxmox() {
		explicit = p.Binding.DeviceMAC
	}
	state, err := identity.OpenProjection(settings.UniFi.StateDir, settings.UniFi.InformURL, p.Model, explicit, p.Binding)
	if err != nil {
		// A binding/record mismatch is structural even after the root preflight;
		// a per-device lock or local persistence/access failure is isolated.
		if errors.Is(err, identity.ErrInvalid) || errors.Is(err, identity.ErrBound) || errors.Is(err, identity.ErrProjectionBound) {
			return nil, config.PVEInstanceMetadata{}, err
		}
		return nil, config.PVEInstanceMetadata{}, errors.Join(errCompactDeviceAdmission, err)
	}
	metadata, err := r.preflightLocked(all)
	if err != nil {
		state.Close()
		return nil, config.PVEInstanceMetadata{}, err
	}
	// A RouterOS primary must not start if its identity MAC is already a
	// current or potentially outstanding PVE logical guest association.
	if p.IsProxmox() {
		err = r.coord.ReservePVEDeviceMAC(state.Current().MAC, p.Binding)
	} else {
		err = r.coord.ReserveRouterDeviceMAC(state.Current().MAC, p.Binding)
	}
	if err != nil {
		state.Close()
		return nil, config.PVEInstanceMetadata{}, errors.Join(errCompactDeviceAdmission, err)
	}
	if !fresh() {
		state.Close()
		return nil, config.PVEInstanceMetadata{}, projection.ErrInventory
	}
	return state, metadata[p.Binding.SourceID], nil
}
