package config

import (
	"crypto/x509"
	"errors"
	"net/url"
	"path/filepath"
	"regexp"
	"slices"
	"strings"
	"time"
)

// Proxmox contains only the read-only acquisition options. The source ID
// and all controller/identity options belong to the projection binding.
type Proxmox struct {
	inlineTokenID   string             // compact auth.id only; never decoded from legacy YAML
	Endpoint        string             `yaml:"endpoint"`
	CAFile          string             `yaml:"ca_file"`
	TokenIDFile     string             `yaml:"token_id_file"`
	TokenSecretFile string             `yaml:"token_secret_file"`
	Cluster         string             `yaml:"cluster"`
	Node            string             `yaml:"node"`
	Bridges         []string           `yaml:"bridges"`
	NativeVLAN      int                `yaml:"-"` // validated compact-only hint for the sole bridge
	GuestIDs        []int              `yaml:"guest_ids"`
	LXCRuntime      *ProxmoxLXCRuntime `yaml:"lxc_runtime"`
}

// ProxmoxLXCRuntime is a separate opt-in namespace read allowlist. Unlike
// source guest_ids, absence of one of these containers from the selected node
// does not make the base inventory incomplete.
type ProxmoxLXCRuntime struct {
	GuestIDs []int `yaml:"guest_ids"`
}

var pveName = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,62}$`)
var tokenID = regexp.MustCompile(`^[A-Za-z0-9_.-]+@[A-Za-z0-9_.-]+![A-Za-z0-9_.-]+$`)
var tokenSecret = regexp.MustCompile(`^[0-9a-fA-F]{8}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{4}-[0-9a-fA-F]{12}$`)

func (p Proxmox) APIURL() (*url.URL, error) {
	u, err := url.Parse(p.Endpoint)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.ForceQuery ||
		strings.Contains(p.Endpoint, "#") || u.Opaque != "" || (u.EscapedPath() != "" && u.EscapedPath() != "/") ||
		!validHost(u.Hostname()) || strings.HasSuffix(u.Host, ":") || (u.Port() != "" && !validPort(u.Port())) {
		return nil, errors.New("source.proxmox.endpoint must be an HTTPS origin without credentials, query, fragment or path")
	}
	u.Path = "/api2/json"
	return u, nil
}

func (p Proxmox) TrustRoots() (*x509.CertPool, error) {
	if !filepath.IsAbs(p.CAFile) {
		return nil, errors.New("source.proxmox.ca_file must be an absolute path")
	}
	roots := x509.NewCertPool()
	ca, err := readRegularFile(p.CAFile, 1<<20)
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("source.proxmox.ca_file must contain a readable PEM certificate bundle")
	}
	return roots, nil
}

func (p Proxmox) Credentials() (string, string, error) {
	id, ok := p.inlineTokenID, p.inlineTokenID != ""
	if !ok {
		id, ok = readSecretFile(p.TokenIDFile)
	}
	if !ok || len(id) > 255 || !tokenID.MatchString(id) || strings.HasPrefix(strings.ToLower(id), "root@") {
		return "", "", errors.New("source.proxmox.token_id_file must contain a non-root API token ID")
	}
	secret, ok := readSecretFile(p.TokenSecretFile)
	if !ok || !tokenSecret.MatchString(secret) {
		return "", "", errors.New("source.proxmox.token_secret_file must contain a valid API token secret")
	}
	return id, secret, nil
}

func validPVENativeVLAN(n int) bool { return n >= 1 && n <= 4094 }

func (p Proxmox) Validate(polling Polling) error {
	if _, err := p.APIURL(); err != nil {
		return err
	}
	if !pveName.MatchString(p.Node) || p.Cluster != "" && !pveName.MatchString(p.Cluster) {
		return errors.New("source.proxmox requires a valid node and optional cluster name")
	}
	if len(p.Bridges) == 0 || len(p.Bridges) > 64 {
		return errors.New("source.proxmox.bridges requires 1 to 64 explicit bridge names")
	}
	if p.NativeVLAN != 0 && (len(p.Bridges) != 1 || !validPVENativeVLAN(p.NativeVLAN)) {
		return errors.New("Proxmox native VLAN requires 1 to 4094 and exactly one selected bridge")
	}
	bridges := map[string]bool{}
	for _, bridge := range p.Bridges {
		if !pveName.MatchString(bridge) || bridges[bridge] {
			return errors.New("source.proxmox.bridges requires distinct valid bridge names")
		}
		bridges[bridge] = true
	}
	if p.GuestIDs != nil && len(p.GuestIDs) == 0 {
		return errors.New("source.proxmox.guest_ids must be omitted or nonempty")
	}
	if len(p.GuestIDs) > 256 {
		return errors.New("source.proxmox.guest_ids allows at most 256 IDs")
	}
	ids := map[int]bool{}
	for _, id := range p.GuestIDs {
		if id < 100 || id > 999999999 || ids[id] {
			return errors.New("source.proxmox.guest_ids requires distinct valid VM or CT IDs")
		}
		ids[id] = true
	}
	if p.LXCRuntime != nil {
		if len(p.LXCRuntime.GuestIDs) == 0 || len(p.LXCRuntime.GuestIDs) > 256 {
			return errors.New("source.proxmox.lxc_runtime.guest_ids requires 1 to 256 explicit CT IDs")
		}
		runtimeIDs := map[int]bool{}
		for _, id := range p.LXCRuntime.GuestIDs {
			if id < 100 || id > 999999999 || runtimeIDs[id] || (len(p.GuestIDs) > 0 && !slices.Contains(p.GuestIDs, id)) {
				return errors.New("source.proxmox.lxc_runtime.guest_ids requires distinct valid CT IDs within the source guest_ids scope, if set")
			}
			runtimeIDs[id] = true
		}
	}
	if polling.Timeout < 100*time.Millisecond || polling.Timeout > time.Minute || polling.Timeout > polling.Interval {
		return errors.New("Proxmox polling timeout must be between 100ms and 60s, no longer than interval")
	}
	if _, err := p.TrustRoots(); err != nil {
		return err
	}
	_, _, err := p.Credentials()
	return err
}
