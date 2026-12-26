package identity

import (
	"errors"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strconv"
	"strings"

	"statferry/internal/profile"
)

const projectionVersion = 2

var ErrProjectionBound = errors.New("identity state is bound to a different source or projection")

// Binding is the logical owner of a versioned projection state directory.
// It records operator-chosen stable identifiers, never acquisition data.
type Binding struct {
	SourceKind     string `json:"source_kind"`
	SourceID       string `json:"source_id"`
	ProjectionID   string `json:"projection_id"`
	Node           string `json:"node,omitempty"`
	Cluster        string `json:"cluster,omitempty"`
	SourceEndpoint string `json:"source_endpoint,omitempty"`
	Bridge         string `json:"bridge,omitempty"`
	BridgeMAC      string `json:"bridge_mac,omitempty"`
	DeviceMAC      string `json:"device_mac,omitempty"`
}

var pveBindingName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)

func (b Binding) Valid() bool {
	if !validID(b.SourceKind) || !validID(b.SourceID) || !validID(b.ProjectionID) {
		return false
	}
	if b.Node == "" {
		if b.Cluster != "" || b.Bridge != "" || b.BridgeMAC != "" {
			return false
		}
		if b.DeviceMAC != "" {
			return b.SourceKind == "routeros" && validRouterOriginBinding(b.SourceEndpoint) && ValidCompanionMAC(b.DeviceMAC)
		}
		return b.SourceEndpoint == "" || b.SourceKind == "routeros" && validRouterOriginBinding(b.SourceEndpoint)
	}
	return b.DeviceMAC == "" && b.SourceKind == "proxmox" && pveBindingName.MatchString(b.Node) &&
		(b.Cluster == "" || pveBindingName.MatchString(b.Cluster)) &&
		strings.HasPrefix(b.SourceEndpoint, "https://") && len(b.SourceEndpoint) <= 512 &&
		(b.Bridge == "" && b.BridgeMAC == "" || pveBindingName.MatchString(b.Bridge) && ValidCompanionMAC(b.BridgeMAC))
}

// Compact RouterOS identities bind the canonical verified API-SSL origin.
// Legacy versioned RouterOS bindings retain their empty endpoint unchanged.
func validRouterOriginBinding(raw string) bool {
	u, err := url.Parse(raw)
	if err != nil || u.Scheme != "routeros+tls" || u.User != nil || u.Opaque != "" || u.Path != "" || u.RawPath != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(raw, "#") {
		return false
	}
	host, port, err := net.SplitHostPort(u.Host)
	if err != nil || host == "" || host != strings.ToLower(host) || strings.HasSuffix(host, ".") {
		return false
	}
	p, e := strconv.ParseUint(port, 10, 16)
	if e != nil || p == 0 || strconv.FormatUint(p, 10) != port {
		return false
	}
	if ip, e := netip.ParseAddr(host); e == nil {
		if ip.Zone() != "" || ip.IsUnspecified() || ip.IsMulticast() || ip.String() != host {
			return false
		}
	} else {
		if len(host) > 253 {
			return false
		}
		for _, label := range strings.Split(host, ".") {
			if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' || strings.ContainsFunc(label, func(r rune) bool { return r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9') }) {
				return false
			}
		}
	}
	return raw == "routeros+tls://"+net.JoinHostPort(host, port)
}

func validID(id string) bool {
	return len(id) > 0 && len(id) <= 63 && id[0] != '-' && id[len(id)-1] != '-' &&
		!strings.ContainsFunc(id, func(r rune) bool {
			return r != '-' && (r < 'a' || r > 'z') && (r < '0' || r > '9')
		})
}

// OpenProjection locks a dedicated state directory and only creates new
// identity state when no record exists. It never converts a v1 record.
func OpenProjection(dir, informURL, model, explicitMAC string, binding Binding) (*Store, error) {
	if err := validateProjectionRequest(model, explicitMAC, binding); err != nil {
		return nil, err
	}
	return open(dir, informURL, model, explicitMAC, binding)
}

// CheckProjection reads existing state without locking or creating a
// record. This cannot prove a later writer will obtain the lock.
func CheckProjection(dir, informURL, model, explicitMAC string, binding Binding) error {
	_, err := InspectProjectionMAC(dir, informURL, model, explicitMAC, binding)
	return err
}

// InspectProjectionMAC verifies the immutable saved identity without a lock,
// write, or exposure of adoption credentials. A missing record returns an
// empty MAC; an invalid/mismatched record remains a hard error.
func InspectProjectionMAC(dir, informURL, model, explicitMAC string, binding Binding) (string, error) {
	if err := validateProjectionRequest(model, explicitMAC, binding); err != nil {
		return "", err
	}
	record, err := readRecord(filepath.Join(dir, recordName), explicitMAC != "")
	if errors.Is(err, os.ErrNotExist) {
		return "", nil
	}
	if err != nil {
		return "", err
	}
	if err := matchRecord(record, informURL, model, explicitMAC, binding); err != nil {
		return "", err
	}
	// Legacy Proxmox slot artifacts are never opened or modified.
	return record.MAC, nil
}

func validateProjectionRequest(model, explicitMAC string, binding Binding) error {
	if _, known := profile.Lookup(model); !known || !binding.Valid() || binding.Node != "" && model != profile.Switch48G2 ||
		explicitMAC != "" && (model != CompanionModel && model != profile.Switch48G2 || !ValidCompanionMAC(explicitMAC)) ||
		model == profile.Switch48G2 && explicitMAC != binding.BridgeMAC ||
		binding.DeviceMAC != "" && (model != profile.Flex25G8PoE || explicitMAC != binding.DeviceMAC) ||
		binding.SourceKind == "routeros" && binding.SourceEndpoint != "" && explicitMAC != binding.DeviceMAC {
		return ErrInvalid
	}
	return nil
}

func matchRecord(record Record, informURL, model, explicitMAC string, binding Binding) error {
	wantVersion := version
	if binding != (Binding{}) {
		wantVersion = projectionVersion
	}
	if record.Version != wantVersion || record.Model != model {
		return ErrInvalid
	}
	if record.InformURL != informURL {
		return ErrBound
	}
	if record.Binding != binding {
		return ErrProjectionBound
	}
	if explicitMAC != "" && record.MAC != explicitMAC {
		if model == profile.Switch48G2 {
			return errors.New("projection.bridge_identity.mac does not match the saved USL48 identity")
		}
		return errors.New("companion.mac does not match the saved Flex identity")
	}
	return nil
}

// ProjectionIdentityMetadata returns only immutable non-secret binding and MAC
// from a dedicated, existing compact projection directory. It never opens a lock
// or exposes adoption credentials.
func ProjectionIdentityMetadata(dir string) (Binding, string, error) {
	model, binding, mac, err := CompactProjectionIdentityMetadata(dir)
	if err != nil {
		return Binding{}, "", err
	}
	if model != profile.Switch48G2 || binding.Node == "" {
		return Binding{}, "", ErrInvalid
	}
	return binding, mac, nil
}

// CompactProjectionIdentityMetadata returns only immutable metadata for
// managed compact projection scanning; no controller session is exposed.
func CompactProjectionIdentityMetadata(dir string) (string, Binding, string, error) {
	r, err := readRecord(filepath.Join(dir, recordName), true)
	if err != nil {
		return "", Binding{}, "", err
	}
	if r.Version != projectionVersion {
		return "", Binding{}, "", ErrInvalid
	}
	if r.Binding.SourceKind == "proxmox" && r.Model == profile.Switch48G2 && r.Binding.Node != "" ||
		r.Binding.SourceKind == "routeros" && (r.Model == profile.GatewayFiber || r.Model == profile.Flex25G8PoE) && r.Binding.Node == "" && r.Binding.SourceEndpoint != "" {
		return r.Model, r.Binding, r.MAC, nil
	}
	return "", Binding{}, "", ErrInvalid
}
