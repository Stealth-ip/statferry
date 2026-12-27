package config

import (
	"crypto/x509"
	"errors"
	"net/url"
	"regexp"
	"strings"
	"unicode"
	"unicode/utf8"
)

type CompactControllerAPI struct {
	Endpoint     compactText  `yaml:"endpoint"`
	Username     compactText  `yaml:"username"`
	PasswordFile compactText  `yaml:"password_file"`
	CAFile       *compactText `yaml:"ca_file"`
	Site         *compactText `yaml:"site"`
}

func (c CompactControllerAPI) Settings() ControllerAPI {
	s := ControllerAPI{Endpoint: string(c.Endpoint), Username: string(c.Username), PasswordFile: string(c.PasswordFile)}
	if c.CAFile != nil {
		s.CAFile = string(*c.CAFile)
	}
	if c.Site != nil {
		s.Site = string(*c.Site)
	}
	return s
}

type ControllerAPI struct{ Endpoint, Username, PasswordFile, CAFile, Site string }

var legacySite = regexp.MustCompile(`^[a-z0-9]{1,32}$`)

func ValidControllerSite(site string) bool { return legacySite.MatchString(site) }

func (s ControllerAPI) URL() (*url.URL, error) {
	u, e := url.Parse(s.Endpoint)
	if e != nil || len(s.Endpoint) > 2048 || u.Scheme != "https" || u.User != nil || u.Opaque != "" || u.RawQuery != "" || u.ForceQuery || strings.Contains(s.Endpoint, "#") || u.RawPath != "" ||
		(u.Path != "" && u.Path != "/") || !validHost(u.Hostname()) || strings.HasSuffix(u.Host, ":") || u.Port() != "" && !validPort(u.Port()) {
		return nil, errors.New("compact controller.api.endpoint must be an explicit HTTPS local UniFi OS origin")
	}
	host := strings.ToLower(strings.TrimSuffix(u.Hostname(), "."))
	if host == "api.ui.com" || host == "unifi.ui.com" || host == "account.ui.com" {
		return nil, errors.New("compact controller.api.endpoint cannot use a UniFi cloud service")
	}
	u.Path = ""
	return u, nil
}
func validControllerCredential(value string, limit int) bool {
	return len(value) > 0 && len(value) <= limit && utf8.ValidString(value) && strings.TrimSpace(value) != "" && !strings.ContainsFunc(value, unicode.IsControl)
}
func (s ControllerAPI) Credentials() (string, string, error) {
	if !validControllerCredential(s.Username, 128) || strings.TrimSpace(s.Username) != s.Username || !compactPath(s.PasswordFile) {
		return "", "", errors.New("compact controller.api requires valid username and absolute password_file")
	}
	pw, ok := readSecretFile(s.PasswordFile)
	if !ok || !validControllerCredential(pw, 1024) {
		return "", "", errors.New("compact controller.api.password_file must contain a bounded readable password")
	}
	return s.Username, pw, nil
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
	if _, _, e := s.Credentials(); e != nil {
		return e
	}
	if s.Site != "" && !ValidControllerSite(s.Site) {
		return errors.New("compact controller.api.site must be an exact lowercase legacy site reference")
	}
	_, e := s.TrustRoots()
	return e
}
