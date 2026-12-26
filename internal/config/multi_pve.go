package config

import (
	"bytes"
	"errors"
	"net"
	"net/netip"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	"go.yaml.in/yaml/v3"
	"statferry/internal/identity"
)

const MaxPVEInstances = 8

type multiYAML struct {
	Version   int         `yaml:"version"`
	Instances []yaml.Node `yaml:"instances"`
}
type pveInstanceYAML struct {
	Source     versionedSource     `yaml:"source"`
	Projection versionedProjection `yaml:"projection"`
	Polling    Polling             `yaml:"polling"`
}

// Decode each element with the same fields/defaults and strict decoder as
// version 2. Node-typed envelope preserves explicit zero durations and the
// distinction between omitted fields and invalid nested options.
func readMultiConfig(dec *yaml.Decoder, polling Polling) (Config, error) {
	var envelope multiYAML
	if dec.Decode(&envelope) != nil || len(envelope.Instances) == 0 || len(envelope.Instances) > MaxPVEInstances {
		return Config{}, errors.New("version 3 requires 1 to 8 PVE instances with known fields only")
	}
	out := Config{Instances: make([]Config, 0, len(envelope.Instances))}
	for _, node := range envelope.Instances {
		if node.Kind != yaml.MappingNode {
			return Config{}, errors.New("version 3 instances must be mappings")
		}
		raw, err := yaml.Marshal(&node)
		if err != nil {
			return Config{}, errors.New("invalid version 3 instance")
		}
		instance := pveInstanceYAML{Polling: polling, Projection: versionedProjection{InformInterval: 10 * time.Second}}
		strict := yaml.NewDecoder(bytes.NewReader(raw))
		strict.KnownFields(true)
		if strict.Decode(&instance) != nil {
			return Config{}, errors.New("version 3 instance must use known source, projection and polling fields")
		}
		parsed, err := (versionedConfig{Version: 2, Source: instance.Source, Projection: instance.Projection, Polling: instance.Polling}).translate()
		if err != nil {
			return Config{}, err
		}
		if parsed.Projection == nil || !parsed.Projection.IsProxmox() || parsed.Proxmox == nil || parsed.Projection.Binding.Node == "" {
			return Config{}, errors.New("version 3 instances require a complete Proxmox USL48 source and projection")
		}
		out.Instances = append(out.Instances, parsed)
	}
	return out, nil
}

// CanonicalOrigin groups explicitly equivalent HTTPS origins without DNS
// alias guessing. The exact original endpoint remains the identity binding.
func (p Proxmox) CanonicalOrigin() (string, error) {
	u, err := p.APIURL()
	if err != nil {
		return "", err
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if ip, err := netip.ParseAddr(host); err == nil {
		host = ip.String()
	}
	port := u.Port()
	if port == "" {
		port = "443"
	} else {
		n, err := strconv.Atoi(port)
		if err != nil {
			return "", errors.New("invalid Proxmox origin port")
		}
		port = strconv.Itoa(n)
	}
	return "https://" + net.JoinHostPort(host, port), nil
}

type PVEInstanceMetadata struct {
	Origin     string
	KnownMAC   string // existing verified identity or explicitly declared MAC
	ParentMAC  string
	ParentPort int
}
type stateLocation struct {
	canonical string
	info      os.FileInfo
}

func stateOverlap(a, b stateLocation) (bool, error) {
	// Inode comparisons catch equal and ancestor paths through symlinks or
	// bind mounts, not only textual prefix overlap.
	if os.SameFile(a.info, b.info) {
		return true, nil
	}
	for _, pair := range [][2]stateLocation{{a, b}, {b, a}} {
		for path := filepath.Dir(pair[0].canonical); ; path = filepath.Dir(path) {
			info, err := os.Stat(path)
			if err != nil {
				return false, errors.New("version 3 state directory ancestry could not be verified")
			}
			if os.SameFile(info, pair[1].info) {
				return true, nil
			}
			if path == filepath.Dir(path) {
				break
			}
		}
	}
	return false, nil
}

// MultiPVEPreflight checks cross-instance structure and existing identity
// bindings read-only. Call again just before runtime to account for local
// state changes after configuration validation. No network or write probes.
func MultiPVEPreflight(instances []Config) ([]PVEInstanceMetadata, error) {
	if len(instances) == 0 || len(instances) > MaxPVEInstances {
		return nil, errors.New("version 3 requires 1 to 8 Proxmox instances")
	}
	var meta []PVEInstanceMetadata
	var dirs []stateLocation
	sources, projections, nodes := map[string]bool{}, map[string]bool{}, map[[2]string]bool{}
	macs := map[string]bool{}
	parentSlots := map[struct {
		mac  string
		port int
	}]bool{}
	clusters := map[string]string{}
	for _, instance := range instances {
		if instance.Projection == nil || !instance.Projection.IsProxmox() || instance.Proxmox == nil {
			return nil, errors.New("version 3 requires complete Proxmox instances")
		}
		if err := instance.validateWithDirectoryCheck(accessibleStateDirectory); err != nil {
			return nil, err
		}
		p := instance.Projection
		origin, err := instance.Proxmox.CanonicalOrigin()
		if err != nil {
			return nil, err
		}
		node := [2]string{origin, p.Binding.Node}
		if sources[p.Binding.SourceID] || projections[p.Binding.ProjectionID] || nodes[node] {
			return nil, errors.New("version 3 instances require unique source IDs, projection IDs and API origin/node pairs")
		}
		sources[p.Binding.SourceID] = true
		projections[p.Binding.ProjectionID] = true
		nodes[node] = true
		if cluster := p.Binding.Cluster; cluster != "" {
			if previous := clusters[origin]; previous != "" && previous != cluster {
				return nil, errors.New("version 3 instances disagree on the selected cluster at one API origin")
			}
			clusters[origin] = cluster
		}
		canonical, err := filepath.EvalSymlinks(filepath.Clean(instance.UniFi.StateDir))
		if err != nil || canonical == "/" {
			return nil, errors.New("version 3 state directory could not be verified")
		}
		info, err := os.Stat(canonical)
		if err != nil {
			return nil, errors.New("version 3 state directory could not be verified")
		}
		next := stateLocation{canonical: canonical, info: info}
		for _, other := range dirs {
			same, err := stateOverlap(next, other)
			if err != nil {
				return nil, err
			}
			if same {
				return nil, errors.New("version 3 state directories must be distinct and non-nested")
			}
		}
		dirs = append(dirs, next)
		known, err := identity.InspectProjectionMAC(instance.UniFi.StateDir, instance.UniFi.InformURL, p.Model, p.Binding.BridgeMAC, p.Binding)
		if err != nil {
			return nil, err
		}
		if known == "" {
			known = p.Binding.BridgeMAC
		}
		if known != "" && macs[known] {
			return nil, errors.New("version 3 projected device MAC collision")
		}
		if known != "" {
			macs[known] = true
		}
		item := PVEInstanceMetadata{Origin: origin, KnownMAC: known}
		if p.Uplink != nil {
			item.ParentMAC, item.ParentPort = p.Uplink.ParentMAC, p.Uplink.ParentPort
			slot := struct {
				mac  string
				port int
			}{item.ParentMAC, item.ParentPort}
			if parentSlots[slot] {
				return nil, errors.New("version 3 configured parent access port collision")
			}
			parentSlots[slot] = true
		}
		meta = append(meta, item)
	}
	for _, item := range meta {
		if item.ParentMAC != "" && macs[item.ParentMAC] {
			return nil, errors.New("version 3 projected device identity collides with a configured parent")
		}
	}
	return meta, nil
}
func validateMultiConfig(instances []Config, directoryCheck func(string) bool) error {
	if _, err := MultiPVEPreflight(instances); err != nil {
		return err
	}
	// Every structural/identity collision was checked before the first
	// optional write probe. Doctor's directoryCheck never writes.
	for _, instance := range instances {
		if !directoryCheck(instance.UniFi.StateDir) {
			return errors.New("version 3 state directory is not writable or accessible")
		}
	}
	return nil
}
