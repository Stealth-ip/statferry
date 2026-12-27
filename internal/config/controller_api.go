package config

import (
	"crypto/x509"
	"errors"
	"net/url"
	"strings"
)

type CompactControllerAPI struct {
	Endpoint compactText  `yaml:"endpoint"`
	KeyFile  compactText  `yaml:"key_file"`
	CAFile   *compactText `yaml:"ca_file"`
}

func (c CompactControllerAPI) Settings() ControllerAPI {
	s := ControllerAPI{Endpoint: string(c.Endpoint), KeyFile: string(c.KeyFile)}
	if c.CAFile != nil {
		s.CAFile = string(*c.CAFile)
	}
	return s
}

type ControllerAPI struct{ Endpoint, KeyFile, CAFile string }

func (s ControllerAPI) URL() (*url.URL, error) {
	u, e := url.Parse(s.Endpoint)
	if e != nil || len(s.Endpoint) > 2048 || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(s.Endpoint, "#") || u.RawPath != "" ||
		(u.Path != "/proxy/network/integration" && u.Path != "/integration") || !validHost(u.Hostname()) || strings.HasSuffix(u.Host, ":") || u.Port() != "" && !validPort(u.Port()) {
		return nil, errors.New("compact controller.api.endpoint must be an explicit HTTPS local Network Integration base URL")
	}
	// Never route this local integration credential to known cloud API hosts.
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "api.ui.com" || host == "unifi.ui.com" || host == "account.ui.com" {
		return nil, errors.New("compact controller.api.endpoint cannot use a UniFi cloud service")
	}
	return u, nil
}
func (s ControllerAPI) Key() (string, error) {
	if !compactPath(s.KeyFile) {
		return "", errors.New("compact controller.api.key_file must be an absolute safe path")
	}
	key, ok := readSecretFile(s.KeyFile)
	if !ok || len(key) > 1024 {
		return "", errors.New("compact controller.api.key_file must contain a bounded readable API key")
	}
	for _, c := range key {
		if c < 0x21 || c > 0x7e {
			return "", errors.New("compact controller.api.key_file must contain a valid API key")
		}
	}
	return key, nil
}
func (s ControllerAPI) TrustRoots() (*x509.CertPool, error) {
	if s.CAFile == "" {
		return nil, nil
	}
	if !compactPath(s.CAFile) {
		return nil, errors.New("compact controller.api.ca_file must be an absolute safe path")
	}
	roots := x509.NewCertPool()
	pem, e := readRegularFile(s.CAFile, 1<<20)
	if e != nil || !roots.AppendCertsFromPEM(pem) {
		return nil, errors.New("compact controller.api.ca_file must contain a readable PEM certificate bundle")
	}
	return roots, nil
}
func (s ControllerAPI) Validate() error {
	if _, e := s.URL(); e != nil {
		return e
	}
	if _, e := s.Key(); e != nil {
		return e
	}
	_, e := s.TrustRoots()
	return e
}
