// Package proxmox implements a bounded, read-only Proxmox VE source.
package proxmox

import (
	"context"
	"crypto/tls"
	"encoding/json"
	"errors"
	"io"
	"net/http"
	"net/url"
	"strings"
	"time"

	"statferry/internal/config"
	"statferry/internal/source"
)

var (
	ErrDenied      = errors.New("Proxmox API authentication or audit permission denied")
	ErrTransport   = errors.New("Proxmox API TLS or transport unavailable")
	ErrUnavailable = errors.New("Proxmox API resource unavailable or unexpected status")
	ErrResponse    = errors.New("Proxmox API returned invalid or oversized data")
	ErrIncomplete  = errors.New("Proxmox inventory incomplete or conflicting")
	ErrScope       = errors.New("selected Proxmox cluster or node not confirmed")
	ErrVersion     = errors.New("Proxmox API version unsupported")
)

const maxResponse = 1 << 20
const maxGuests = 256

type Adapter struct {
	settings        config.Proxmox
	sourceID        string
	origin          url.URL
	auth            string
	http            *http.Client
	timeout         time.Duration
	strictDiscovery bool // compact authorization/inventory proof only
}

var _ source.Poller[Inventory] = (*Adapter)(nil)

func Registration(sourceID string, settings config.Proxmox, polling config.Polling) source.Registration {
	return source.Registration{Kind: source.Proxmox, Open: func() (source.Adapter, error) {
		return New(sourceID, settings, polling)
	}}
}

func New(sourceID string, settings config.Proxmox, polling config.Polling) (*Adapter, error) {
	if err := settings.Validate(polling); err != nil {
		return nil, err
	}
	return newAdapter(sourceID, settings, polling)
}

func newAdapter(sourceID string, settings config.Proxmox, polling config.Polling) (*Adapter, error) {
	origin, err := settings.APIURL()
	if err != nil {
		return nil, err
	}
	roots, err := settings.TrustRoots()
	if err != nil {
		return nil, err
	}
	id, secret, err := settings.Credentials()
	if err != nil {
		return nil, err
	}
	settings.Bridges = append([]string(nil), settings.Bridges...)
	settings.GuestIDs = append([]int(nil), settings.GuestIDs...)
	if settings.LXCRuntime != nil {
		settings.LXCRuntime = &config.ProxmoxLXCRuntime{GuestIDs: append([]int(nil), settings.LXCRuntime.GuestIDs...)}
	}
	client := &http.Client{
		Timeout: min(5*time.Second, polling.Timeout),
		Transport: &http.Transport{
			TLSClientConfig:        &tls.Config{RootCAs: roots, ServerName: origin.Hostname(), MinVersion: tls.VersionTLS12},
			DisableCompression:     true,
			MaxResponseHeaderBytes: 32 << 10,
			IdleConnTimeout:        30 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &Adapter{settings: settings, sourceID: sourceID, origin: *origin, auth: "PVEAPIToken=" + id + "=" + secret, http: client, timeout: polling.Timeout}, nil
}

func (a *Adapter) Kind() source.Kind { return source.Proxmox }
func (a *Adapter) Close()            { a.http.CloseIdleConnections() }

// get is private; only typed inventory endpoints call it. It never follows
// redirects or sends credentials to a URL supplied by a response.
func (a *Adapter) get(ctx context.Context, path string, current bool, dest any) error {
	query := ""
	if current {
		query = "current=1"
	}
	return a.getQuery(ctx, path, query, dest)
}

func (a *Adapter) getQuery(ctx context.Context, path, query string, dest any) error {
	u := a.origin
	u.Path += path
	u.RawQuery = query
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, u.String(), nil)
	if err != nil {
		return ErrTransport
	}
	req.Header.Set("Authorization", a.auth)
	req.Header.Set("Accept", "application/json")
	resp, err := a.http.Do(req)
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrTransport
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusUnauthorized, http.StatusForbidden:
		return ErrDenied
	case http.StatusOK:
	default:
		return ErrUnavailable
	}
	if resp.ContentLength > maxResponse || resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity" {
		return ErrResponse
	}
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponse+1))
	if err != nil {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return ErrTransport
	}
	if len(data) > maxResponse {
		return ErrResponse
	}
	if a.strictDiscovery || path == "/nodes" || path == "/access/permissions" {
		var envelope map[string]json.RawMessage
		if !distinctJSON(data) || json.Unmarshal(data, &envelope) != nil || len(envelope["data"]) == 0 ||
			strings.TrimSpace(string(envelope["data"])) == "null" || json.Unmarshal(envelope["data"], dest) != nil {
			return ErrResponse
		}
		return nil
	}
	var envelope struct {
		Data json.RawMessage `json:"data"`
	}
	if json.Unmarshal(data, &envelope) != nil || len(envelope.Data) == 0 || strings.TrimSpace(string(envelope.Data)) == "null" || json.Unmarshal(envelope.Data, dest) != nil {
		return ErrResponse
	}
	return nil
}
