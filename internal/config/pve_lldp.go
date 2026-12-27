package config

import (
	"crypto/x509"
	"errors"
	"net/url"
	"regexp"
	"strings"
)

type compactPVELLDP struct {
	ExporterURL compactText `yaml:"exporter_url"`
	Interface   compactText `yaml:"interface"`
	CAFile      compactText `yaml:"ca_file"`
}

func (c compactPVELLDP) settings() PVELLDP {
	return PVELLDP{ExporterURL: string(c.ExporterURL), Interface: string(c.Interface), CAFile: string(c.CAFile)}
}

// PVELLDP is an optional compact-node, credential-free observation endpoint.
// It is not part of the persistent controller/device binding.
type PVELLDP struct {
	ExporterURL string
	Interface   string
	CAFile      string
}

var lldpInterface = regexp.MustCompile(`^[A-Za-z0-9][A-Za-z0-9_.-]{0,14}$`)

func (s PVELLDP) MetricsURL() (*url.URL, error) {
	u, err := url.Parse(s.ExporterURL)
	if len(s.ExporterURL) > 512 || err != nil || u.Scheme != "https" || u.User != nil || u.Opaque != "" ||
		u.RawQuery != "" || u.ForceQuery || strings.Contains(s.ExporterURL, "#") ||
		(u.EscapedPath() != "" && u.EscapedPath() != "/") || !validHost(u.Hostname()) ||
		strings.HasSuffix(u.Host, ":") || u.Port() != "" && !validPort(u.Port()) {
		return nil, errors.New("compact Proxmox lldp.exporter_url must be an HTTPS origin without credentials, query, fragment or path")
	}
	u.Path = "/metrics"
	u.RawQuery = url.Values{"collect[]": {"textfile"}}.Encode()
	return u, nil
}
func (s PVELLDP) TrustRoots() (*x509.CertPool, error) {
	if !compactPath(s.CAFile) {
		return nil, errors.New("compact Proxmox lldp.ca_file must be an absolute safe path")
	}
	roots := x509.NewCertPool()
	pem, err := readRegularFile(s.CAFile, 1<<20)
	if err != nil || !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("compact Proxmox lldp.ca_file must contain a readable PEM certificate bundle")
	}
	return roots, nil
}
func (s PVELLDP) validate(bridge string) error {
	if bridge == "" || !lldpInterface.MatchString(s.Interface) || s.Interface == bridge {
		return errors.New("compact Proxmox lldp requires bridge_identity and a distinct exact physical interface name")
	}
	if _, err := s.MetricsURL(); err != nil {
		return err
	}
	_, err := s.TrustRoots()
	return err
}
