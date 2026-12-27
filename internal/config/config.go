// Package config loads and validates the operator's startup configuration.
package config

import (
	"bytes"
	"crypto/x509"
	"errors"
	"io"
	"net"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"syscall"
	"time"
	"unicode"

	"go.yaml.in/yaml/v3"
)

const ModeSwitchOnly = "switch-only"

type Config struct {
	ControllerAPI    *ControllerAPI  `yaml:"-"`
	ClientAccounting string          `yaml:"-"` // compact paired RouterOS only
	Compact          *CompactConfig  `yaml:"-"` // version 3 compact source configuration
	Instances        []Config        `yaml:"-"` // version 3, PVE-only independent projections
	Projection       *Projection     `yaml:"-"`
	Proxmox          *Proxmox        `yaml:"-"`
	PVELLDP          *PVELLDP        `yaml:"-"` // compact node observer only
	Mode             string          `yaml:"mode"`
	Switch           *SwitchSettings `yaml:"switch"`
	RouterOS         RouterOS        `yaml:"routeros"`
	UniFi            UniFi           `yaml:"unifi"`
	ReportWANMedia   bool            `yaml:"report_wan_media"`
	ReportWANLease   bool            `yaml:"report_wan_lease"`
	Ports            []Port          `yaml:"ports"`
	Companion        *Companion      `yaml:"companion"`
	Polling          Polling         `yaml:"polling"`
	SNMP             *SNMP           `yaml:"snmp"`
	IPFIX            *IPFIX          `yaml:"ipfix"`
	WANMonitor       *WANMonitor     `yaml:"wan_monitor"`
}

const PoEProfileRB5009UPr48V = "rb5009upr-48v"
const ClientAccountingConntrackObserved = "conntrack-observed"

type RouterOS struct {
	inlineUsername       string // compact auth.id only; not a legacy YAML field
	PoECapabilityProfile string `yaml:"poe_capability_profile"`
	Endpoint             string `yaml:"endpoint"`
	CAFile               string `yaml:"ca_file"`
	UsernameFile         string `yaml:"username_file"`
	PasswordFile         string `yaml:"password_file"`
	PortSpeed            bool   `yaml:"port_speed"`
	PoEInventory         bool   `yaml:"poe_inventory"`
}

type UniFi struct {
	// Deprecated: decoded for compatibility. Active SFP detection controls reassignment.
	VirtualWANReassignment bool          `yaml:"virtual_wan_reassignment"`
	InformURL              string        `yaml:"inform_url"`
	StateDir               string        `yaml:"state_dir"`
	InformInterval         time.Duration `yaml:"inform_interval"`
}

type Port struct {
	Slot          int    `yaml:"slot"`
	Role          string `yaml:"role"`
	CounterSource string `yaml:"counter_source"`
	ISPName       string `yaml:"isp_name"`
}

type Polling struct {
	Interval time.Duration `yaml:"interval"`
	Timeout  time.Duration `yaml:"timeout"`
}

// Load validates the configuration and checks local mounts without opening
// network connections. Error messages contain only static field names.
func Load(path string) (Config, error) {
	return loadWithDirectoryCheck(path, writableDirectory)
}

// LoadDoctor validates configuration and local read/access permissions without
// a write probe. It never creates even a temporary file in a state directory.
func LoadDoctor(path string) (Config, error) {
	return loadWithDirectoryCheck(path, accessibleStateDirectory)
}

func loadWithDirectoryCheck(path string, directoryCheck func(string) bool) (Config, error) {
	parsed, err := readConfig(path)
	if err != nil {
		return Config{}, err
	}
	if err := parsed.validateWithDirectoryCheck(directoryCheck); err != nil {
		return Config{}, err
	}
	return parsed, nil
}

// LoadRouterOS reads the configuration for a standalone RouterOS diagnostic.
// The collector validates the endpoint, trust, credentials and polling limits.
func LoadRouterOS(path string) (RouterOS, Polling, error) {
	parsed, err := readConfig(path)
	if err == nil && (parsed.Projection != nil || len(parsed.Instances) > 0 || parsed.Compact != nil) {
		err = errors.New("standalone RouterOS diagnostics require unversioned configuration")
	}
	return parsed.RouterOS, parsed.Polling, err
}

func readConfig(path string) (Config, error) {
	data, err := readRegularFile(path, 64<<10)
	if err != nil {
		return Config{}, errors.New("configuration must be a readable regular file of at most 64 KiB")
	}
	var document yaml.Node
	shape := yaml.NewDecoder(bytes.NewReader(data))
	if err := shape.Decode(&document); err != nil {
		return Config{}, errors.New("configuration must be valid YAML with known fields")
	}
	options := yaml.NewDecoder(bytes.NewReader(data))
	options.KnownFields(true)
	polling := Polling{Interval: 15 * time.Second, Timeout: 5 * time.Second}
	parsed := Config{UniFi: UniFi{InformInterval: 10 * time.Second}, Polling: polling}
	if version := explicitVersion(document); version != nil {
		if version.Kind != yaml.ScalarNode || version.Tag != "!!int" || !directYAML(&document) {
			return Config{}, errors.New("versioned configuration requires version: 2 or 3 and no YAML aliases, merge keys or null fields")
		}
		switch version.Value {
		case "2":
			v := versionedConfig{Polling: polling, Projection: versionedProjection{InformInterval: 10 * time.Second}}
			if err := options.Decode(&v); err != nil {
				return Config{}, errors.New("version 2 configuration must use known fields and cannot mix legacy settings")
			}
			parsed, err = v.translate()
			if err != nil {
				return Config{}, err
			}
		case "3":
			if compactShape(document) {
				parsed, err = readCompactConfig(options, document)
			} else {
				parsed, err = readMultiConfig(options, polling)
			}
			if err != nil {
				return Config{}, err
			}
		default:
			return Config{}, errors.New("versioned configuration requires version: 2 or 3")
		}
	} else if err := options.Decode(&parsed); err != nil {
		return Config{}, errors.New("configuration must be valid YAML with known fields")
	}
	var extra any
	if err := options.Decode(&extra); err != io.EOF {
		return Config{}, errors.New("configuration must contain exactly one YAML document")
	}
	return parsed, nil
}

func (c Config) validate() error {
	return c.validateWithDirectoryCheck(writableDirectory)
}

func (c Config) validateWithDirectoryCheck(directoryCheck func(string) bool) error {
	if c.Compact != nil {
		return c.Compact.validate()
	}
	if c.Instances != nil {
		return validateMultiConfig(c.Instances, directoryCheck)
	}
	if c.Projection != nil {
		if err := c.validateProjectionMount(directoryCheck); err != nil {
			return err
		}
		if c.Projection.IsProxmox() {
			if c.Proxmox != nil {
				return c.Proxmox.Validate(c.Polling)
			}
			return nil
		}
		// The already-checked versioned mount shares legacy RouterOS
		// validation without repeating its temporary write probe.
		directoryCheck = func(string) bool { return true }
	}
	if c.Mode != "" && c.Mode != "gateway" && c.Mode != ModeSwitchOnly {
		return errors.New("mode must be gateway or switch-only")
	}
	if c.Mode == ModeSwitchOnly {
		if len(c.Ports) != 0 || c.Companion != nil || c.ReportWANMedia || c.ReportWANLease || c.WANMonitor != nil || c.SNMP != nil || c.IPFIX != nil || c.UniFi.VirtualWANReassignment {
			return errors.New("switch-only excludes gateway, companion, WAN, SNMP and IPFIX settings")
		}
		if c.Switch != nil {
			if err := c.Switch.validate(); err != nil {
				return err
			}
		}
	} else if c.Switch != nil {
		return errors.New("switch settings require mode switch-only")
	}

	if profile := c.RouterOS.PoECapabilityProfile; profile != "" &&
		(profile != PoEProfileRB5009UPr48V || !c.RouterOS.PoEInventory || (c.Companion == nil && c.Mode != ModeSwitchOnly)) {
		return errors.New("routeros.poe_capability_profile requires rb5009upr-48v, poe_inventory, and a Flex device")
	}
	if _, err := c.RouterOS.ServerName(); err != nil {
		return err
	}
	if !validInformURL(c.UniFi.InformURL) {
		return errors.New("unifi.inform_url must be an HTTP or HTTPS URL ending in /inform with no credentials, query or fragment")
	}
	if c.UniFi.InformInterval < 5*time.Second || c.UniFi.InformInterval > time.Minute {
		return errors.New("unifi.inform_interval must be between 5s and 1m")
	}
	if c.Polling.Interval < time.Second || c.Polling.Interval > time.Hour {
		return errors.New("polling.interval must be between 1s and 1h")
	}
	if c.Polling.Timeout < 100*time.Millisecond || c.Polling.Timeout > c.Polling.Interval {
		return errors.New("polling.timeout must be at least 100ms and no longer than polling.interval")
	}
	if len(c.Ports) == 0 {
		if c.SNMP != nil || c.IPFIX != nil {
			return errors.New("snmp and ipfix require explicit ports")
		}
	} else if err := validatePorts(c.Ports, c.Companion != nil); err != nil {
		return err
	}
	if c.ReportWANLease && len(c.Ports) != 0 {
		wanCount := 0
		for _, port := range c.Ports {
			if port.Role == "wan" {
				wanCount++
			}
		}
		if wanCount != 1 {
			return errors.New("report_wan_lease requires exactly one WAN port")
		}
	}
	if c.WANMonitor != nil {
		if err := c.WANMonitor.validate(); err != nil {
			return err
		}
	}
	if c.Companion != nil {
		if err := c.Companion.validateWithDirectoryCheck(c.UniFi.StateDir, c.Ports, directoryCheck); err != nil {
			return err
		}
	}
	if c.SNMP != nil {
		if err := c.SNMP.validate(c.Ports); err != nil {
			return err
		}
	}
	if c.IPFIX != nil {
		if err := c.IPFIX.validate(c.Ports); err != nil {
			return err
		}
	}
	if _, err := c.RouterOS.TrustRoots(); err != nil {
		return err
	}
	if _, _, err := c.RouterOS.Credentials(); err != nil {
		return err
	}
	if !filepath.IsAbs(c.UniFi.StateDir) || filepath.Clean(c.UniFi.StateDir) == string(filepath.Separator) {
		return errors.New("unifi.state_dir must be an absolute path to a dedicated directory")
	}
	if !directoryCheck(c.UniFi.StateDir) {
		return errors.New("unifi.state_dir must be an existing writable directory")
	}
	return nil
}

// ServerName returns the host to verify on the configured API-SSL endpoint.
func (r RouterOS) ServerName() (string, error) {
	host, port, err := net.SplitHostPort(r.Endpoint)
	if err != nil || !validHost(host) || !validPort(port) {
		return "", errors.New("routeros.endpoint must be an API-SSL hostname or IP with a numeric port")
	}
	return host, nil
}

// TrustRoots loads the dedicated CA bundle used to verify RouterOS API-SSL.
func (r RouterOS) TrustRoots() (*x509.CertPool, error) {
	if !filepath.IsAbs(r.CAFile) {
		return nil, errors.New("routeros.ca_file must be an absolute path")
	}
	roots := x509.NewCertPool()
	ca, err := readRegularFile(r.CAFile, 1<<20)
	if err != nil || !roots.AppendCertsFromPEM(ca) {
		return nil, errors.New("routeros.ca_file must contain a readable PEM certificate bundle of at most 1 MiB")
	}
	return roots, nil
}

// Credentials reads the mounted secrets and removes an optional line ending.
func (r RouterOS) Credentials() (username, password string, err error) {
	username, ok := r.inlineUsername, r.inlineUsername != ""
	if !ok {
		username, ok = readSecretFile(r.UsernameFile)
	}
	if !ok {
		return "", "", errors.New("routeros.username_file must be an absolute path to a readable, nonempty secret file of at most 16 KiB")
	}
	password, ok = readSecretFile(r.PasswordFile)
	if !ok {
		return "", "", errors.New("routeros.password_file must be an absolute path to a readable, nonempty secret file of at most 16 KiB")
	}
	return username, password, nil
}

func validatePorts(ports []Port, companion bool) error {
	slots := make(map[int]bool, len(ports))
	sources := make(map[string]bool, len(ports))
	roles := make(map[string]bool, 2)
	wanCount := 0
	for _, port := range ports {
		if port.Slot < 1 || port.Slot > 7 || slots[port.Slot] {
			return errors.New("ports.slot must be unique and between 1 and 7")
		}
		if port.Role != "wan" && port.Role != "lan" {
			return errors.New("ports.role must be wan or lan")
		}
		if companion && port.Role != "wan" {
			return errors.New("ports must only map WAN interfaces when companion is enabled")
		}
		if port.Role == "wan" {
			wanCount++
		}
		if port.ISPName != "" && (port.Role != "wan" || wanCount > 2 || !validCounterSource(port.ISPName)) {
			return errors.New("ports.isp_name requires a WAN1 or WAN2 mapping and a name without control characters or surrounding whitespace")
		}
		source := port.CounterSource
		if !validCounterSource(source) || sources[source] {
			return errors.New("ports.counter_source must be a unique, nonempty interface name without control characters or surrounding whitespace")
		}
		slots[port.Slot], roles[port.Role], sources[source] = true, true, true
	}
	if companion && !roles["wan"] {
		return errors.New("ports must map at least one WAN interface when companion is enabled")
	}
	if !companion && (!roles["wan"] || !roles["lan"]) {
		return errors.New("ports must map at least one WAN and one LAN interface")
	}
	return nil
}

func validCounterSource(source string) bool {
	return source != "" && strings.TrimSpace(source) == source && !strings.ContainsFunc(source, unicode.IsControl)
}

func validInformURL(raw string) bool {
	parsed, err := url.Parse(raw)
	if err != nil || parsed.Scheme != "http" && parsed.Scheme != "https" || parsed.User != nil ||
		parsed.EscapedPath() != "/inform" || parsed.RawQuery != "" || parsed.ForceQuery || strings.Contains(raw, "#") {
		return false
	}
	port := parsed.Port()
	return validHost(parsed.Hostname()) && !strings.HasSuffix(parsed.Host, ":") && (port == "" || validPort(port))
}

func validHost(host string) bool {
	if ip, err := netip.ParseAddr(host); err == nil {
		ip = ip.Unmap()
		return ip.Zone() == "" && !ip.IsUnspecified() && !ip.IsMulticast()
	}
	name := strings.TrimSuffix(host, ".")
	if len(name) == 0 || len(name) > 253 {
		return false
	}
	for _, label := range strings.Split(name, ".") {
		if len(label) == 0 || len(label) > 63 || label[0] == '-' || label[len(label)-1] == '-' {
			return false
		}
		for _, char := range label {
			if !(char >= 'a' && char <= 'z' || char >= 'A' && char <= 'Z' || char >= '0' && char <= '9' || char == '-') {
				return false
			}
		}
	}
	return true
}

func validPort(port string) bool {
	value, err := strconv.ParseUint(port, 10, 16)
	return err == nil && value != 0
}

func readSecretFile(path string) (string, bool) {
	if !filepath.IsAbs(path) {
		return "", false
	}
	data, err := readRegularFile(path, 16<<10)
	if err != nil || len(bytes.TrimSpace(data)) == 0 {
		return "", false
	}
	if bytes.HasSuffix(data, []byte("\n")) {
		data = bytes.TrimSuffix(data[:len(data)-1], []byte("\r"))
	}
	return string(data), true
}

func readRegularFile(path string, limit int64) ([]byte, error) {
	info, err := os.Stat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Size() > limit {
		return nil, errors.New("unexpected file type or size")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer file.Close()
	data, err := io.ReadAll(io.LimitReader(file, limit+1))
	if int64(len(data)) > limit {
		return nil, errors.New("file exceeds size limit")
	}
	return data, err
}

func writableDirectory(path string) bool {
	file, err := os.CreateTemp(path, ".statferry-check-*")
	if err != nil {
		return false
	}
	closeErr := file.Close()
	removeErr := os.Remove(file.Name())
	return closeErr == nil && removeErr == nil
}

// accessibleStateDirectory checks permission without testing an actual write.
// Access checks cannot prove an identity lock or complete future adoption.
func accessibleStateDirectory(path string) bool {
	info, err := os.Stat(path)
	if err != nil || !info.IsDir() {
		return false
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	return ok && stat.Uid == uint32(os.Geteuid()) && info.Mode().Perm()&0o022 == 0 &&
		syscall.Access(path, 7) == nil // read, write, search access on Linux
}
