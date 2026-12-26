package config

import (
	"errors"
	"path/filepath"
	"time"

	"go.yaml.in/yaml/v3"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/source"
)

// Proxmox uses its own versioned projection.
const ProxmoxSource = source.Proxmox

type Projection struct {
	Model   string
	Binding identity.Binding
	Uplink  *PVEUplink
}

func (p Projection) IsProxmox() bool { return p.Binding.SourceKind == string(ProxmoxSource) }

// PVEBridgeIdentity is explicitly operator-verified, not acquisition data.
type PVEBridgeIdentity struct {
	Bridge string `yaml:"bridge"`
	MAC    string `yaml:"mac"`
}

// PVEUplink is an optional operator-confirmed logical parent hint, not link telemetry.
type PVEUplink struct {
	ParentMAC  string `yaml:"parent_mac"`
	ParentPort int    `yaml:"parent_port"`
}

type versionedConfig struct {
	Version    int                 `yaml:"version"`
	Source     versionedSource     `yaml:"source"`
	Projection versionedProjection `yaml:"projection"`
	Polling    Polling             `yaml:"polling"`
}

type versionedSource struct {
	Kind     source.Kind `yaml:"kind"`
	ID       string      `yaml:"id"`
	RouterOS *RouterOS   `yaml:"routeros"`
	Proxmox  *Proxmox    `yaml:"proxmox"`
}

type versionedProjection struct {
	ID             string             `yaml:"id"`
	Profile        string             `yaml:"profile"`
	InformURL      string             `yaml:"inform_url"`
	InformInterval time.Duration      `yaml:"inform_interval"`
	StateDir       string             `yaml:"state_dir"`
	Switch         *SwitchSettings    `yaml:"switch"`
	Uplink         *PVEUplink         `yaml:"uplink"`
	BridgeIdentity *PVEBridgeIdentity `yaml:"bridge_identity"`
}

func (v versionedConfig) translate() (Config, error) {
	binding := identity.Binding{SourceKind: string(v.Source.Kind), SourceID: v.Source.ID, ProjectionID: v.Projection.ID}
	if !binding.Valid() {
		return Config{}, errors.New("source.kind, source.id and projection.id must be lowercase identifiers")
	}
	projected := v.Projection
	if _, known := profile.Lookup(projected.Profile); !known {
		return Config{}, errors.New("projection.profile must be a built-in UniFi profile")
	}
	settings := Config{
		Projection: &Projection{Model: projected.Profile, Binding: binding},
		UniFi:      UniFi{InformURL: projected.InformURL, InformInterval: projected.InformInterval, StateDir: projected.StateDir},
		Polling:    v.Polling,
	}
	switch v.Source.Kind {
	case source.RouterOS:
		if v.Source.RouterOS == nil || v.Source.Proxmox != nil || projected.Uplink != nil || projected.BridgeIdentity != nil {
			return Config{}, errors.New("a RouterOS source requires source.routeros and excludes source.proxmox")
		}
		settings.RouterOS = *v.Source.RouterOS
		switch projected.Profile {
		case profile.GatewayFiber:
			if projected.Switch != nil {
				return Config{}, errors.New("projection.switch requires the USWED37 profile")
			}
			settings.Mode = "gateway"
		case profile.Flex25G8PoE:
			settings.Mode = ModeSwitchOnly
			settings.Switch = projected.Switch
		default:
			return Config{}, errors.New("projection.profile is not supported for a RouterOS source")
		}
	case ProxmoxSource:
		settings.Proxmox = v.Source.Proxmox
		if settings.Proxmox != nil {
			origin, err := settings.Proxmox.APIURL()
			if err != nil {
				return Config{}, err
			}
			settings.Projection.Binding.Node = settings.Proxmox.Node
			settings.Projection.Binding.Cluster = settings.Proxmox.Cluster
			settings.Projection.Binding.SourceEndpoint = origin.String()
			if !settings.Projection.Binding.Valid() {
				return Config{}, errors.New("invalid Proxmox node binding")
			}
		}
		if projected.Uplink != nil {
			// Initially only a known Flex parent copper access port is supported.
			flex, _ := profile.Lookup(profile.Flex25G8PoE)
			port, ok := flex.Port(projected.Uplink.ParentPort)
			if settings.Proxmox == nil || !identity.ValidCompanionMAC(projected.Uplink.ParentMAC) || !ok || port.Role != profile.Access {
				return Config{}, errors.New("projection.uplink requires a canonical parent MAC and USWED37 access port")
			}
			settings.Projection.Uplink = projected.Uplink
		}
		if declared := projected.BridgeIdentity; declared != nil {
			if settings.Proxmox == nil || len(settings.Proxmox.Bridges) != 1 ||
				declared.Bridge != settings.Proxmox.Bridges[0] || !pveName.MatchString(declared.Bridge) ||
				!identity.ValidCompanionMAC(declared.MAC) {
				return Config{}, errors.New("projection.bridge_identity requires the sole allowed Proxmox bridge and a canonical nonzero unicast MAC")
			}
			if projected.Uplink != nil && declared.MAC == projected.Uplink.ParentMAC {
				return Config{}, errors.New("projection.bridge_identity conflicts with the configured parent MAC")
			}
			settings.Projection.Binding.Bridge = declared.Bridge
			settings.Projection.Binding.BridgeMAC = declared.MAC
			if !settings.Projection.Binding.Valid() {
				return Config{}, errors.New("invalid Proxmox bridge identity binding")
			}
		}
		if projected.Profile != profile.Switch48G2 || v.Source.RouterOS != nil || projected.Switch != nil {
			return Config{}, errors.New("a Proxmox source requires the USL48 profile and no RouterOS settings")
		}
	default:
		return Config{}, errors.New("source.kind must be a built-in source")
	}
	return settings, nil
}

// explicitVersion finds only an explicit top-level version key. Legacy
// YAML decoding retains its previous KnownFields behavior.
func explicitVersion(document yaml.Node) *yaml.Node {
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return nil
	}
	root := document.Content[0]
	for i := 0; i < len(root.Content); i += 2 {
		if key := root.Content[i]; key.Kind == yaml.ScalarNode && key.Value == "version" {
			return root.Content[i+1]
		}
	}
	return nil
}

// Versioned settings are explicit: aliases and YAML merge keys cannot
// import another document shape or mask the selected source and model.
func directYAML(node *yaml.Node) bool {
	if node.Kind == yaml.AliasNode || (node.Tag == "!!merge" || node.Tag == "!!null") || node.Anchor != "" {
		return false
	}
	for _, child := range node.Content {
		if !directYAML(child) {
			return false
		}
	}
	return true
}

func (c Config) validateProjectionMount(directoryCheck func(string) bool) error {
	if !validInformURL(c.UniFi.InformURL) || len(c.UniFi.InformURL) > 2048 {
		return errors.New("projection.inform_url must be an HTTP or HTTPS URL ending in /inform with no credentials, query or fragment")
	}
	if c.UniFi.InformInterval < 5*time.Second || c.UniFi.InformInterval > time.Minute {
		return errors.New("projection.inform_interval must be between 5s and 1m")
	}
	if !filepath.IsAbs(c.UniFi.StateDir) || filepath.Clean(c.UniFi.StateDir) == string(filepath.Separator) {
		return errors.New("projection.state_dir must be an absolute path to a dedicated directory")
	}
	if !accessibleStateDirectory(c.UniFi.StateDir) || !directoryCheck(c.UniFi.StateDir) {
		return errors.New("projection.state_dir must be an owner-controlled, existing writable directory")
	}
	if c.Polling.Interval < time.Second || c.Polling.Interval > time.Hour ||
		c.Polling.Timeout < 100*time.Millisecond || c.Polling.Timeout > c.Polling.Interval {
		return errors.New("polling must use an interval of 1s to 1h and a timeout of 100ms to that interval")
	}
	explicitMAC := c.Projection.Binding.BridgeMAC
	if c.Switch != nil {
		explicitMAC = c.Switch.MAC
	}
	return identity.CheckProjection(c.UniFi.StateDir, c.UniFi.InformURL, c.Projection.Model, explicitMAC, c.Projection.Binding)
}
