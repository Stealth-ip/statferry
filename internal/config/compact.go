package config

import (
	"errors"
	"net"
	"net/netip"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/source"
)

// CompactConfig is the separately validated compact v3 schema.
type CompactConfig struct {
	Version    int                      `yaml:"version"`
	Controller CompactController        `yaml:"controller"`
	StateRoot  compactText              `yaml:"state_root"`
	Polling    Polling                  `yaml:"polling"`
	Sources    map[string]CompactSource `yaml:"sources"`
}
type CompactController struct {
	API             *CompactControllerAPI `yaml:"api"`
	InformURL       compactText           `yaml:"inform_url"`
	InformInterval  time.Duration         `yaml:"inform_interval"`
	ClientOwnership *compactText          `yaml:"client_ownership"`
}
type CompactAuth struct {
	ID         *compactText `yaml:"id"`
	IDFile     *compactText `yaml:"id_file"`
	SecretFile compactText  `yaml:"secret_file"`
}
type CompactSource struct {
	Kind                 source.Kind                    `yaml:"kind"`
	Endpoint             compactText                    `yaml:"endpoint"`
	CAFile               compactText                    `yaml:"ca_file"`
	Auth                 CompactAuth                    `yaml:"auth"`
	Uplink               *compactText                   `yaml:"uplink"`
	PortSpeed            *compactBool                   `yaml:"port_speed"`
	PoEInventory         *compactBool                   `yaml:"poe_inventory"`
	PoECapabilityProfile *compactText                   `yaml:"poe_capability_profile"`
	IdentityMAC          *compactText                   `yaml:"identity_mac"`
	Companion            *CompactCompanion              `yaml:"companion"`
	WiredClients         *CompactWiredClients           `yaml:"wired_clients"`
	ClientAccounting     *compactText                   `yaml:"client_accounting"`
	Mode                 *compactText                   `yaml:"mode"`
	Bridges              []compactText                  `yaml:"bridges"`
	Nodes                []compactText                  `yaml:"nodes"`
	NativeVLAN           *int                           `yaml:"native_vlan"`
	NodeOverrides        map[string]CompactNodeOverride `yaml:"node_overrides"`
}

// CompactCompanion explicitly pairs the gateway with a separate LAN projection.
type CompactCompanion struct {
	IdentityMAC  compactText          `yaml:"identity_mac"`
	WiredClients *CompactWiredClients `yaml:"wired_clients"`
}
type CompactNodeOverride struct {
	Bridges        []compactText          `yaml:"bridges"`
	NativeVLAN     *int                   `yaml:"native_vlan"`
	BridgeIdentity *compactBridgeIdentity `yaml:"bridge_identity"`
	GuestIDs       []int                  `yaml:"guest_ids"`
	LXCRuntime     *ProxmoxLXCRuntime     `yaml:"lxc_runtime"`
	Uplink         *PVEUplink             `yaml:"uplink"`
	LLDP           *compactPVELLDP        `yaml:"lldp"`
}
type compactBridgeIdentity struct {
	Bridge compactText `yaml:"bridge"`
	MAC    compactText `yaml:"mac"`
}

// Prevent YAML scalar coercion (numeric username, boolean node name,
// numeric path), without modifying legacy decoding.
type compactBool bool

func (v *compactBool) UnmarshalYAML(n *yaml.Node) error {
	if n.Kind != yaml.ScalarNode || n.Tag != "!!bool" || (n.Value != "true" && n.Value != "false") {
		return errors.New("compact measurement option requires a boolean")
	}
	*v = compactBool(n.Value == "true")
	return nil
}

type compactText string

func (v *compactText) UnmarshalYAML(node *yaml.Node) error {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!str" {
		return errors.New("compact configuration requires string fields")
	}
	*v = compactText(node.Value)
	return nil
}

const MaxCompactSources = 8
const defaultCompactStateRoot = "/var/lib/statferry"

func compactShape(document yaml.Node) bool {
	if len(document.Content) != 1 || document.Content[0].Kind != yaml.MappingNode {
		return false
	}
	root := document.Content[0]
	for i := 0; i < len(root.Content); i += 2 {
		if key := root.Content[i].Value; key == "controller" || key == "sources" {
			return true
		}
	}
	return false
}

func compactMappingKeys(node *yaml.Node, path []string) bool {
	if node.Kind == yaml.MappingNode {
		seen := map[string]bool{}
		// Only check typed fields within their schema object. Source IDs and
		// node override names are dynamic map keys, even if they happen to
		// match a field name (e.g. a node named guest_ids).
		polling := len(path) == 1 && path[0] == "polling"
		controller := len(path) == 1 && path[0] == "controller"
		sourceBlock := len(path) == 2 && path[0] == "sources"
		override := len(path) == 4 && path[0] == "sources" && path[2] == "node_overrides"
		lxc := len(path) == 5 && path[0] == "sources" && path[2] == "node_overrides" && path[4] == "lxc_runtime"
		uplink := len(path) == 5 && path[0] == "sources" && path[2] == "node_overrides" && path[4] == "uplink"
		for i := 0; i < len(node.Content); i += 2 {
			key, value := node.Content[i], node.Content[i+1]
			if key.Kind != yaml.ScalarNode || key.Tag != "!!str" || seen[key.Value] {
				return false
			}
			seen[key.Value] = true
			if (uplink && key.Value == "parent_port" || (sourceBlock || override) && key.Value == "native_vlan") && !compactDecimal(value) {
				return false
			}
			if (override || lxc) && key.Value == "guest_ids" {
				if value.Kind != yaml.SequenceNode {
					return false
				}
				for _, item := range value.Content {
					if !compactDecimal(item) {
						return false
					}
				}
			}
			if (polling && (key.Value == "interval" || key.Value == "timeout") || controller && key.Value == "inform_interval") &&
				(value.Kind != yaml.ScalarNode || value.Tag != "!!str") {
				return false
			}
			if !compactMappingKeys(value, append(path, key.Value)) {
				return false
			}
		}
		return true
	}
	for _, child := range node.Content {
		if !compactMappingKeys(child, path) {
			return false
		}
	}
	return true
}
func compactDecimal(node *yaml.Node) bool {
	if node.Kind != yaml.ScalarNode || node.Tag != "!!int" {
		return false
	}
	n, err := strconv.Atoi(node.Value)
	return err == nil && n >= 0 && strconv.Itoa(n) == node.Value
}
func compactSortedKeys[V any](m map[string]V) []string {
	keys := make([]string, 0, len(m))
	for k := range m {
		keys = append(keys, k)
	}
	sort.Strings(keys)
	return keys
}
func readCompactConfig(dec *yaml.Decoder, document yaml.Node) (Config, error) {
	if !compactMappingKeys(&document, nil) {
		return Config{}, errors.New("compact configuration requires distinct string keys and properly typed fields")
	}
	c := CompactConfig{
		Controller: CompactController{InformInterval: 5 * time.Second},
		StateRoot:  defaultCompactStateRoot,
		Polling:    Polling{Interval: 30 * time.Second, Timeout: 15 * time.Second},
	}
	if err := dec.Decode(&c); err != nil {
		return Config{}, errors.New("compact version 3 must use known controller and sources fields and cannot mix instances or legacy settings")
	}
	if c.Version != 3 {
		return Config{}, errors.New("compact configuration requires version 3")
	}
	// Preserve omission vs explicit empty lists. Fill only omitted bridges.
	for name, s := range c.Sources {
		if s.Kind == source.Proxmox && s.Bridges == nil {
			s.Bridges = []compactText{"vmbr0"}
			c.Sources[name] = s
		}
	}
	return Config{Compact: &c}, nil
}
func compactID(id string) bool {
	return (identity.Binding{SourceKind: "proxmox", SourceID: id, ProjectionID: id}).Valid()
}
func compactPath(path string) bool {
	return len(path) > 0 && len(path) <= 4096 && filepath.IsAbs(path) &&
		filepath.Clean(path) == path && path != "/" && !strings.ContainsFunc(path, unicode.IsControl)
}
func compactCredentials(a CompactAuth, kind source.Kind) error {
	_, _, err := a.credentials(kind)
	return err
}

func (a CompactAuth) credentials(kind source.Kind) (string, string, error) {
	if (a.ID == nil) == (a.IDFile == nil) || !compactPath(string(a.SecretFile)) {
		return "", "", errors.New("compact auth requires exactly one id or id_file and an absolute secret_file")
	}
	var id string
	if a.ID != nil {
		id = string(*a.ID)
	} else {
		if !compactPath(string(*a.IDFile)) || string(*a.IDFile) == string(a.SecretFile) {
			return "", "", errors.New("compact auth.id_file must be a distinct absolute file path")
		}
		value, ok := readSecretFile(string(*a.IDFile))
		if !ok {
			return "", "", errors.New("compact auth.id_file must contain a readable nonempty ID")
		}
		id = value
	}
	if id == "" || len(id) > 255 || strings.TrimSpace(id) != id || strings.ContainsFunc(id, unicode.IsControl) {
		return "", "", errors.New("compact auth ID must be nonempty and free of control characters or surrounding whitespace")
	}
	if kind == source.Proxmox && (!tokenID.MatchString(id) || strings.HasPrefix(strings.ToLower(id), "root@")) {
		return "", "", errors.New("compact Proxmox auth requires a non-root API token ID")
	}
	secret, ok := readSecretFile(string(a.SecretFile))
	if !ok {
		return "", "", errors.New("compact auth.secret_file must contain a readable nonempty secret")
	}
	if kind == source.Proxmox && !tokenSecret.MatchString(secret) {
		return "", "", errors.New("compact Proxmox auth.secret_file must contain a valid API token secret")
	}
	return id, secret, nil
}
func compactNames(names []compactText, max int) bool {
	if len(names) == 0 || len(names) > max {
		return false
	}
	seen := map[compactText]bool{}
	for _, n := range names {
		if !pveName.MatchString(string(n)) || seen[n] {
			return false
		}
		seen[n] = true
	}
	return true
}
func compactGuestIDs(ids []int) bool {
	if ids == nil {
		return true
	}
	if len(ids) == 0 || len(ids) > 256 {
		return false
	}
	seen := map[int]bool{}
	for _, id := range ids {
		if id < 100 || id > 999999999 || seen[id] {
			return false
		}
		seen[id] = true
	}
	return true
}
func compactContains(list []compactText, item compactText) bool {
	for _, n := range list {
		if n == item {
			return true
		}
	}
	return false
}
func compactRouterOrigin(r RouterOS) (string, error) {
	host, err := r.ServerName()
	if err != nil {
		return "", err
	}
	_, port, _ := net.SplitHostPort(r.Endpoint)
	host = strings.ToLower(strings.TrimSuffix(host, "."))
	if ip, e := netip.ParseAddr(host); e == nil {
		host = ip.String()
	}
	n, e := strconv.Atoi(port)
	if e != nil {
		return "", errors.New("invalid compact RouterOS port")
	}
	return net.JoinHostPort(host, strconv.Itoa(n)), nil
}
func (c CompactConfig) validate() error {
	if len(c.Sources) == 0 || len(c.Sources) > MaxCompactSources {
		return errors.New("compact version 3 requires 1 to 8 named sources")
	}
	if len(c.Controller.InformURL) > 2048 || !validInformURL(string(c.Controller.InformURL)) {
		return errors.New("compact controller.inform_url must be an HTTP or HTTPS URL ending in /inform without credentials, query or fragment")
	}
	if c.Controller.InformInterval < 5*time.Second || c.Controller.InformInterval > time.Minute {
		return errors.New("compact controller.inform_interval must be between 5s and 1m")
	}
	if c.Controller.ClientOwnership != nil && *c.Controller.ClientOwnership != "pve-preferred" {
		return errors.New("compact controller.client_ownership must be omitted or pve-preferred")
	}
	if !compactPath(string(c.StateRoot)) {
		return errors.New("compact state_root must be a clean absolute non-root directory path")
	}
	if c.Polling.Interval < time.Second || c.Polling.Interval > time.Hour || c.Polling.Timeout < 100*time.Millisecond || c.Polling.Timeout > c.Polling.Interval {
		return errors.New("compact polling requires interval 1s to 1h and timeout 100ms to interval")
	}
	// Stable order and path components are validated without creating
	// directories, resolving DNS, opening a controller or discovering PVE.
	endpoints := map[string]bool{}
	bridgeMACs := map[string]bool{}
	parents := map[struct {
		MAC  string
		Port int
	}]bool{}
	knownNodes := 0
	hasPVE, hasRouterOS := false, false
	gatewayCount, accountingCount := 0, 0
	for _, id := range compactSortedKeys(c.Sources) {
		s := c.Sources[id]
		if !compactID(id) {
			return errors.New("compact source names must be lowercase stable identifiers")
		}
		if len(s.Endpoint) == 0 || len(s.Endpoint) > 512 || !compactPath(string(s.CAFile)) {
			return errors.New("compact source requires endpoint and absolute ca_file")
		}
		var origin string
		switch s.Kind {
		case source.RouterOS:
			hasRouterOS = true
			if s.Mode == nil || (*s.Mode != "switch" && *s.Mode != "gateway") || s.Bridges != nil || s.Nodes != nil || s.NodeOverrides != nil || s.NativeVLAN != nil {
				return errors.New("compact RouterOS source requires mode switch or gateway and excludes Proxmox settings")
			}
			if s.Uplink != nil {
				if *s.Mode != "switch" {
					return errors.New("compact uplink requires RouterOS switch mode")
				}
				if err := (SwitchSettings{Uplink: string(*s.Uplink)}).validate(); err != nil {
					return err
				}
			}
			if s.PoEInventory != nil && *s.Mode != "switch" {
				return errors.New("compact poe_inventory requires RouterOS switch mode")
			}
			if s.PoECapabilityProfile != nil && (*s.Mode != "switch" || string(*s.PoECapabilityProfile) != PoEProfileRB5009UPr48V || s.PoEInventory == nil || !bool(*s.PoEInventory)) {
				return errors.New("compact PoE capability profile requires explicit switch PoE inventory and supported RB5009UPr profile")
			}
			if s.IdentityMAC != nil {
				mac := string(*s.IdentityMAC)
				if *s.Mode != "switch" || !identity.ValidCompanionMAC(mac) || bridgeMACs[mac] {
					return errors.New("compact identity_mac requires switch mode and a unique canonical unicast MAC")
				}
				bridgeMACs[mac] = true
			}
			if s.Companion != nil {
				mac := string(s.Companion.IdentityMAC)
				if *s.Mode != "gateway" || !identity.ValidCompanionMAC(mac) || bridgeMACs[mac] {
					return errors.New("compact companion requires gateway mode and a unique canonical identity_mac")
				}
				bridgeMACs[mac] = true
				if s.Companion.WiredClients != nil {
					if err := s.Companion.WiredClients.settings.validate(true); err != nil {
						return err
					}
				}
			}
			if *s.Mode == "gateway" {
				gatewayCount++
			}
			if s.ClientAccounting != nil {
				accountingCount++
				if *s.ClientAccounting != ClientAccountingConntrackObserved || *s.Mode != "gateway" || s.Companion == nil ||
					s.Companion.WiredClients == nil || !s.Companion.WiredClients.enabled || s.Companion.WiredClients.settings.UntaggedVLAN != 1 {
					return errors.New("compact client_accounting requires conntrack-observed, paired gateway mode and explicit companion wired_clients untagged_vlan: 1")
				}
			}
			if s.WiredClients != nil {
				if *s.Mode != "switch" {
					return errors.New("compact wired_clients requires RouterOS switch mode")
				}
				if err := s.WiredClients.settings.validate(true); err != nil {
					return err
				}
			}
			r := RouterOS{Endpoint: string(s.Endpoint), CAFile: string(s.CAFile)}
			var err error
			if origin, err = compactRouterOrigin(r); err != nil {
				return err
			}
			if _, err = r.TrustRoots(); err != nil {
				return err
			}
		case source.Proxmox:
			hasPVE = true
			if s.Mode != nil || s.Companion != nil || s.WiredClients != nil || s.ClientAccounting != nil || s.IdentityMAC != nil || s.Uplink != nil || s.PortSpeed != nil || s.PoEInventory != nil || s.PoECapabilityProfile != nil || !compactNames(s.Bridges, 64) || s.Nodes != nil && !compactNames(s.Nodes, MaxPVEInstances) || len(s.NodeOverrides) > MaxPVEInstances {
				return errors.New("compact Proxmox source requires valid bridges and optional distinct node selection; mode is RouterOS-only")
			}
			if c.Polling.Timeout > time.Minute {
				return errors.New("compact Proxmox polling timeout must not exceed 60s")
			}
			if s.NativeVLAN != nil && (len(s.Bridges) != 1 || !validPVENativeVLAN(*s.NativeVLAN)) {
				return errors.New("compact Proxmox native_vlan requires 1 to 4094 and exactly one selected bridge")
			}
			p := Proxmox{Endpoint: string(s.Endpoint), CAFile: string(s.CAFile)}
			var err error
			if origin, err = p.CanonicalOrigin(); err != nil {
				return err
			}
			if _, err = p.TrustRoots(); err != nil {
				return err
			}
			knownNodes += len(s.Nodes)
			for _, name := range s.Nodes {
				if !ValidPVENode(string(name)) {
					return errors.New("compact Proxmox nodes must be exact valid node names, not route aliases")
				}
			}
			for _, name := range compactSortedKeys(s.NodeOverrides) {
				o := s.NodeOverrides[name]
				if !ValidPVENode(name) || s.Nodes != nil && !compactContains(s.Nodes, compactText(name)) {
					return errors.New("compact node_overrides requires exact valid node names within explicit nodes if set")
				}
				bridges := s.Bridges
				if o.Bridges != nil {
					if !compactNames(o.Bridges, 64) {
						return errors.New("compact node override bridges must be distinct valid names")
					}
					bridges = o.Bridges
				}
				if o.NativeVLAN != nil && (len(bridges) != 1 || !validPVENativeVLAN(*o.NativeVLAN)) {
					return errors.New("compact Proxmox node override native_vlan requires 1 to 4094 and exactly one selected bridge")
				}
				if !compactGuestIDs(o.GuestIDs) {
					return errors.New("compact node override guest_ids must be distinct valid VM/CT IDs")
				}
				if o.LXCRuntime != nil {
					if o.LXCRuntime.GuestIDs == nil || !compactGuestIDs(o.LXCRuntime.GuestIDs) {
						return errors.New("compact node override lxc_runtime requires explicit CT IDs")
					}
					if o.GuestIDs != nil {
						for _, id := range o.LXCRuntime.GuestIDs {
							found := false
							for _, selected := range o.GuestIDs {
								if id == selected {
									found = true
									break
								}
							}
							if !found {
								return errors.New("compact node override lxc_runtime IDs must be in guest_ids scope")
							}
						}
					}
				}
				if b := o.BridgeIdentity; b != nil {
					if len(bridges) != 1 || b.Bridge != bridges[0] || !identity.ValidCompanionMAC(string(b.MAC)) || bridgeMACs[string(b.MAC)] {
						return errors.New("compact bridge_identity requires the sole selected bridge and unique canonical unicast MAC")
					}
					bridgeMACs[string(b.MAC)] = true
				}
				if o.LLDP != nil {
					var bridge string
					if o.BridgeIdentity != nil {
						bridge = string(o.BridgeIdentity.Bridge)
					}
					if err := o.LLDP.settings().validate(bridge); err != nil {
						return err
					}
				}
				if u := o.Uplink; u != nil {
					flex, _ := profile.Lookup(profile.Flex25G8PoE)
					port, ok := flex.Port(u.ParentPort)
					k := struct {
						MAC  string
						Port int
					}{u.ParentMAC, u.ParentPort}
					if !identity.ValidCompanionMAC(u.ParentMAC) || !ok || port.Role != profile.Access || parents[k] {
						return errors.New("compact node override uplink requires unique canonical parent MAC and supported access port")
					}
					parents[k] = true
				}
			}
		default:
			return errors.New("compact source kind must be routeros or proxmox")
		}
		endpointKey := string(s.Kind) + "\x00" + origin
		if endpoints[endpointKey] {
			return errors.New("compact sources must use distinct API endpoints per kind")
		}
		endpoints[endpointKey] = true
		if err := compactCredentials(s.Auth, s.Kind); err != nil {
			return err
		}
	}
	if accountingCount > 0 && (accountingCount != 1 || gatewayCount != 1) {
		return errors.New("compact client_accounting requires exactly one RouterOS gateway source")
	}
	if accountingCount == 1 {
		if c.Controller.API == nil {
			return errors.New("compact client_accounting requires controller.api")
		}
		if c.Controller.API.Site != nil && *c.Controller.API.Site == "" {
			return errors.New("compact controller.api.site must not be empty")
		}
		if c.Controller.API.CAFile != nil && *c.Controller.API.CAFile == "" {
			return errors.New("compact controller.api.ca_file must not be empty")
		}
		if err := c.Controller.API.Settings().Validate(); err != nil {
			return err
		}
	} else if c.Controller.API != nil {
		return errors.New("compact controller.api requires conntrack-observed client_accounting")
	}
	if knownNodes > MaxPVEInstances {
		return errors.New("compact explicit node selection exceeds 8 Proxmox nodes")
	}
	for p := range parents {
		if bridgeMACs[p.MAC] {
			return errors.New("compact managed device identity conflicts with a configured parent")
		}
	}
	if c.Controller.ClientOwnership != nil && (!hasPVE || !hasRouterOS) {
		return errors.New("compact pve-preferred ownership requires both source kinds")
	}
	return nil
}
