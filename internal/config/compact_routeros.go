package config

import (
	"errors"
	"path/filepath"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/source"
)

func (c CompactConfig) SupportsCompactRuntime() bool {
	if len(c.Sources) == 0 || c.Controller.ClientOwnership != nil && *c.Controller.ClientOwnership != "pve-preferred" {
		return false
	}
	hasPVE, hasRouter := false, false
	for _, s := range c.Sources {
		switch s.Kind {
		case source.Proxmox:
			hasPVE = true
		case source.RouterOS:
			hasRouter = true
		default:
			return false
		}
	}
	return c.Controller.ClientOwnership == nil || hasPVE && hasRouter
}
func (c CompactConfig) RouterOSSourceIDs() []string {
	var out []string
	for _, id := range compactSortedKeys(c.Sources) {
		if c.Sources[id].Kind == source.RouterOS {
			out = append(out, id)
		}
	}
	return out
}

// RouterOSInstance uses the existing v2 automatic mapping and profile path.
// The compact primary is one device only. Wired clients require explicit opt-in;
// other optional reads and companion are not silently enabled.
func (c CompactConfig) RouterOSInstance(id string) (Config, error) {
	s, ok := c.Sources[id]
	if !ok || s.Kind != source.RouterOS || s.Mode == nil {
		return Config{}, errors.New("compact RouterOS source is outside configured scope")
	}
	r := RouterOS{Endpoint: string(s.Endpoint), CAFile: string(s.CAFile), PasswordFile: string(s.Auth.SecretFile)}
	if s.PortSpeed != nil {
		r.PortSpeed = bool(*s.PortSpeed)
	}
	if s.PoEInventory != nil {
		r.PoEInventory = bool(*s.PoEInventory)
	}
	if s.PoECapabilityProfile != nil {
		r.PoECapabilityProfile = string(*s.PoECapabilityProfile)
	}

	if s.Auth.ID != nil {
		r.inlineUsername = string(*s.Auth.ID)
	}
	if s.Auth.IDFile != nil {
		r.UsernameFile = string(*s.Auth.IDFile)
	}
	origin, err := compactRouterOrigin(r)
	if err != nil {
		return Config{}, err
	}
	var model string
	switch *s.Mode {
	case "switch":
		model = profile.Flex25G8PoE
	case "gateway":
		model = profile.GatewayFiber
	default:
		return Config{}, errors.New("compact RouterOS mode unsupported")
	}
	dir := filepath.Join(string(c.StateRoot), "sources", id, "routeros", "primary")
	if !compactPath(dir) {
		return Config{}, ErrCompactState
	}
	var switched *SwitchSettings
	if s.IdentityMAC != nil || s.Uplink != nil {
		switched = &SwitchSettings{}
		if s.IdentityMAC != nil {
			switched.MAC = string(*s.IdentityMAC)
		}
		if s.Uplink != nil {
			switched.Uplink = string(*s.Uplink)
		}
	}
	if s.WiredClients != nil && s.WiredClients.enabled {
		copy := s.WiredClients.settings
		if switched == nil {
			switched = &SwitchSettings{}
		}
		switched.WiredClients = &copy
	}
	instance, err := (versionedConfig{Version: 2, Source: versionedSource{Kind: source.RouterOS, ID: compactDerivedID("router", id, "primary"), RouterOS: &r},
		Projection: versionedProjection{ID: compactDerivedID("primary", id, "routeros"), Profile: model, Switch: switched, InformURL: string(c.Controller.InformURL), InformInterval: c.Controller.InformInterval, StateDir: dir}, Polling: c.Polling}).translate()
	if err != nil {
		return Config{}, err
	}
	// Compact gateway mode describes the actual WAN, including a uniquely
	// measured bound DHCP lease. Existing legacy defaults and switch mode
	// stay unchanged. Missing/denied reads remain unavailable, not invented.
	instance.ReportWANLease = model == profile.GatewayFiber
	if s.ClientAccounting != nil {
		instance.ClientAccounting = string(*s.ClientAccounting)
		if c.Controller.API != nil {
			a := c.Controller.API.Settings()
			instance.ControllerAPI = &a
		}
	}
	instance.Projection.Binding.SourceEndpoint = "routeros+tls://" + origin
	if s.IdentityMAC != nil {
		instance.Projection.Binding.DeviceMAC = string(*s.IdentityMAC)
	}
	if !instance.Projection.Binding.Valid() {
		return Config{}, errors.New("compact RouterOS origin binding invalid")
	}
	if s.Companion != nil {
		if model != profile.GatewayFiber {
			return Config{}, errors.New("compact companion requires gateway")
		}
		companion, err := c.RouterOSCompanionInstance(id, instance)
		if err != nil {
			return Config{}, err
		}
		instance.Companion = &Companion{MAC: companion.Projection.Binding.DeviceMAC, StateDir: companion.UniFi.StateDir}
		if s.Companion.WiredClients != nil && s.Companion.WiredClients.enabled {
			copy := s.Companion.WiredClients.settings
			instance.Companion.WiredClients = &copy
		}
	}
	return instance, nil
}

// RouterOSCompanionInstance creates a second immutable projection of the
// same measured source; the existing primary IDs and binding never change.
func (c CompactConfig) RouterOSCompanionInstance(id string, primary Config) (Config, error) {
	s, ok := c.Sources[id]
	if !ok || s.Kind != source.RouterOS || s.Companion == nil || primary.Projection == nil || primary.Projection.Model != profile.GatewayFiber {
		return Config{}, errors.New("compact companion unavailable")
	}
	b := primary.Projection.Binding
	b.SourceID = compactDerivedID("router", id, "companion")
	b.ProjectionID = compactDerivedID("companion", id, "routeros")
	b.DeviceMAC = string(s.Companion.IdentityMAC)
	dir := filepath.Join(string(c.StateRoot), "sources", id, "routeros", "companion")
	if !b.Valid() || !identity.ValidCompanionMAC(b.DeviceMAC) || !compactPath(dir) {
		return Config{}, ErrCompactState
	}
	out := primary
	out.Companion, out.Switch = nil, nil
	out.ClientAccounting = ""
	out.ControllerAPI = nil
	out.Mode = ModeSwitchOnly
	out.Projection = &Projection{Model: profile.Flex25G8PoE, Binding: b}
	out.UniFi.StateDir = dir
	return out, nil
}

func (c CompactConfig) ConfiguredInstances() ([]Config, error) {
	out, err := c.ConfiguredPVEInstances()
	if err != nil {
		return nil, err
	}
	for _, id := range c.RouterOSSourceIDs() {
		r, err := c.RouterOSInstance(id)
		if err != nil {
			return nil, err
		}
		out = append(out, r)
		if r.Companion != nil {
			companion, err := c.RouterOSCompanionInstance(id, r)
			if err != nil {
				return nil, err
			}
			out = append(out, companion)
		}
	}
	return out, nil
}

func (c CompactConfig) PreferPVEClients() bool {
	return c.Controller.ClientOwnership != nil && *c.Controller.ClientOwnership == "pve-preferred"
}
