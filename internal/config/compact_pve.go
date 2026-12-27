package config

import (
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"path/filepath"
	"strings"

	"statferry/internal/profile"
	"statferry/internal/source"
)

func ValidPVENode(name string) bool {
	return pveName.MatchString(name) && !strings.EqualFold(name, "localhost")
}

func (c CompactConfig) PVESourceIDs() []string {
	var out []string
	for _, id := range compactSortedKeys(c.Sources) {
		if c.Sources[id].Kind == source.Proxmox {
			out = append(out, id)
		}
	}
	return out
}

func (s CompactSource) PVEConnection() Proxmox {
	p := Proxmox{Endpoint: string(s.Endpoint), CAFile: string(s.CAFile), TokenSecretFile: string(s.Auth.SecretFile)}
	if s.Auth.ID != nil {
		p.inlineTokenID = string(*s.Auth.ID)
	}
	if s.Auth.IDFile != nil {
		p.TokenIDFile = string(*s.Auth.IDFile)
	}
	return p
}

func (s CompactSource) PVEFilter() []string {
	var out []string
	for _, node := range s.Nodes {
		out = append(out, string(node))
	}
	return out
}

func compactDerivedID(domain, sourceID, node string) string {
	sum := sha256.Sum256([]byte(domain + "\x00" + sourceID + "\x00" + node))
	return domain + "-" + hex.EncodeToString(sum[:16])
}

// PVEInstance translates one exact discovered, admitted node into the
// existing v2 binding, without creating directories or contacting an API.
func (c CompactConfig) PVEInstance(sourceID, node string) (Config, error) {
	s, ok := c.Sources[sourceID]
	if !ok || s.Kind != source.Proxmox || !ValidPVENode(node) || s.Nodes != nil && !compactContains(s.Nodes, compactText(node)) {
		return Config{}, errors.New("compact Proxmox node is outside configured scope")
	}
	p := s.PVEConnection()
	p.Node = node
	o := s.NodeOverrides[node]
	bridges := s.Bridges
	if o.Bridges != nil {
		bridges = o.Bridges
	}
	for _, b := range bridges {
		p.Bridges = append(p.Bridges, string(b))
	}
	if o.NativeVLAN != nil {
		p.NativeVLAN = *o.NativeVLAN
	} else if s.NativeVLAN != nil && len(s.Bridges) == 1 && len(bridges) == 1 && s.Bridges[0] == bridges[0] {
		// A scope-changing node override must confirm its own mapping.
		p.NativeVLAN = *s.NativeVLAN
	}
	p.GuestIDs = o.GuestIDs
	p.LXCRuntime = o.LXCRuntime
	var declared *PVEBridgeIdentity
	if o.BridgeIdentity != nil {
		declared = &PVEBridgeIdentity{Bridge: string(o.BridgeIdentity.Bridge), MAC: string(o.BridgeIdentity.MAC)}
	}
	derived := compactDerivedID("pve", sourceID, node)
	stateDir := filepath.Join(string(c.StateRoot), "sources", sourceID, "nodes", derived)
	if !compactPath(stateDir) {
		return Config{}, errors.New("compact derived state path exceeds supported bounds")
	}
	cfg, err := (versionedConfig{Version: 2, Source: versionedSource{Kind: source.Proxmox, ID: derived, Proxmox: &p},
		Projection: versionedProjection{ID: compactDerivedID("switch", sourceID, node), Profile: profile.Switch48G2, InformURL: string(c.Controller.InformURL), InformInterval: c.Controller.InformInterval, StateDir: stateDir, Uplink: o.Uplink, BridgeIdentity: declared}, Polling: c.Polling}).translate()
	if err == nil && o.LLDP != nil {
		observer := o.LLDP.settings()
		cfg.PVELLDP = &observer
	}
	return cfg, err
}

// ConfiguredPVEInstances includes explicit selectors and overrides even
// before discovery, for local state/identity conflict checks. Overrides
// are not a filter and never authorize a node by themselves.
func (c CompactConfig) ConfiguredPVEInstances() ([]Config, error) {
	var out []Config
	for _, id := range c.PVESourceIDs() {
		s := c.Sources[id]
		if s.Kind != source.Proxmox {
			continue
		}
		names := map[string]bool{}
		for _, n := range s.Nodes {
			names[string(n)] = true
		}
		for n := range s.NodeOverrides {
			names[n] = true
		}
		for _, n := range compactSortedKeys(names) {
			instance, err := c.PVEInstance(id, n)
			if err != nil {
				return nil, err
			}
			out = append(out, instance)
		}
	}
	return out, nil
}
