package proxmox

import (
	"bufio"
	"bytes"
	"context"
	"crypto/tls"
	"errors"
	"io"
	"net/http"
	"strconv"
	"strings"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
)

const (
	lldpMetric      = "statferry_lldp_neighbor_snapshot_unixtime_seconds"
	maxLLDPBody     = 256 << 10
	maxLLDPRows     = 4096
	MaxLLDPAge      = 20 * time.Second
	PVELLDPInterval = 5 * time.Second
)

var (
	ErrLLDPMembership = errors.New("Proxmox bridge and sole physical LLDP member unavailable or unverified")
	ErrLLDPExporter   = errors.New("Proxmox LLDP HTTPS metrics unavailable or invalid")
	ErrLLDPNeighbor   = errors.New("Proxmox LLDP snapshot missing, stale, ambiguous, or invalid")
)

// LLDPObservation is a fresh host-side inspection of the lldpd neighbor
// table, not the timestamp of a received LLDP frame. lldpd owns wire aging.
type LLDPObservation struct {
	SnapshotAt                          time.Time
	ChassisMAC, PortID, PortDescription string
}

func (o LLDPObservation) Fresh(now time.Time) bool {
	return !o.SnapshotAt.IsZero() && !now.Before(o.SnapshotAt) && now.Before(o.SnapshotAt.Add(MaxLLDPAge))
}

// MatchesHint compares an explicitly configured port only when the peer
// identifies it unambiguously by its literal, anchored "Port N" description.
func (o LLDPObservation) MatchesHint(uplink *config.PVEUplink) bool {
	return uplink == nil || o.ChassisMAC == uplink.ParentMAC &&
		o.PortDescription == "Port "+strconv.Itoa(uplink.ParentPort)
}

type LLDPObserver struct {
	settings   config.PVELLDP
	binding    identity.Binding
	adapter    *Adapter
	metricsURL string
	http       *http.Client
	timeout    time.Duration
}

func NewLLDPObserver(sourceID string, pve config.Proxmox, settings config.PVELLDP, binding identity.Binding, polling config.Polling) (*LLDPObserver, error) {
	if binding.Node != pve.Node || binding.SourceID != sourceID || len(pve.Bridges) != 1 || pve.Bridges[0] != binding.Bridge ||
		!identity.ValidCompanionMAC(binding.BridgeMAC) || binding.Bridge == settings.Interface || settings.Interface == "" {
		return nil, ErrLLDPMembership
	}
	u, err := settings.MetricsURL()
	if err != nil {
		return nil, err
	}
	roots, err := settings.TrustRoots()
	if err != nil {
		return nil, err
	}
	a, err := New(sourceID, pve, polling)
	if err != nil {
		return nil, err
	}
	a.strictDiscovery = true // reject duplicates in the network JSON response
	timeout := min(3*time.Second, polling.Timeout)
	client := &http.Client{
		Timeout: timeout,
		Transport: &http.Transport{
			TLSClientConfig:    &tls.Config{RootCAs: roots, ServerName: u.Hostname(), MinVersion: tls.VersionTLS12},
			DisableCompression: true, MaxResponseHeaderBytes: 16 << 10, IdleConnTimeout: 15 * time.Second,
		},
		CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
	}
	return &LLDPObserver{settings: settings, binding: binding, adapter: a, metricsURL: u.String(), http: client, timeout: timeout}, nil
}

func (o *LLDPObserver) Close() {
	o.http.CloseIdleConnections()
	o.adapter.Close()
}

type lldpNetworkRow struct {
	Name        *string  `json:"iface"`
	Type        string   `json:"type"`
	BridgePorts string   `json:"bridge_ports"`
	OVSPorts    string   `json:"ovs_ports"`
	Slaves      string   `json:"slaves"`
	Exists      *apiBool `json:"exists"`
	Active      *apiBool `json:"active"`
}

func exactLLDPBridge(row lldpNetworkRow, bridge, iface string) bool {
	return (row.Name == nil || *row.Name == bridge) && row.Type == "bridge" && row.Active != nil && bool(*row.Active) &&
		row.BridgePorts == iface && row.OVSPorts == "" && row.Slaves == ""
}

func exactLLDPNIC(row lldpNetworkRow, iface string) bool {
	return (row.Name == nil || *row.Name == iface) && row.Type == "eth" && row.Exists != nil && bool(*row.Exists) && row.Active != nil && bool(*row.Active) &&
		row.BridgePorts == "" && row.OVSPorts == "" && row.Slaves == ""
}

// PVE 9 filters bridge rows from the list separately from the Sys.Audit
// permission used for exact per-interface GETs. The list is only a
// supplementary conflict check; it can't establish absence of a bridge.
func consistentLLDPNetworkList(rows []lldpNetworkRow, bridge, iface string) bool {
	if len(rows) > 256 {
		return false
	}
	seen := map[string]bool{}
	for _, row := range rows {
		if row.Name == nil || *row.Name == "" || seen[*row.Name] {
			return false
		}
		seen[*row.Name] = true
		switch *row.Name {
		case bridge:
			if row.Type != "bridge" || row.Active != nil && !bool(*row.Active) ||
				row.BridgePorts != iface || row.OVSPorts != "" || row.Slaves != "" {
				return false
			}
		case iface:
			if row.Type != "eth" || row.Active != nil && !bool(*row.Active) ||
				row.Exists != nil && !bool(*row.Exists) || row.BridgePorts != "" || row.OVSPorts != "" || row.Slaves != "" {
				return false
			}
		default:
			for _, port := range strings.FieldsFunc(row.BridgePorts+" "+row.OVSPorts+" "+row.Slaves, func(r rune) bool {
				return r == ' ' || r == ',' || r == '\t' || r == '\n'
			}) {
				if port == iface {
					return false
				}
			}
		}
	}
	return true
}

func (o *LLDPObserver) confirmedMembership(ctx context.Context) bool {
	path := "/nodes/" + o.binding.Node + "/network"
	bridge, iface := o.binding.Bridge, o.settings.Interface
	var br, nic lldpNetworkRow
	if err := o.adapter.get(ctx, path+"/"+bridge, false, &br); err != nil || !exactLLDPBridge(br, bridge, iface) {
		return false
	}
	if err := o.adapter.get(ctx, path+"/"+iface, false, &nic); err != nil || !exactLLDPNIC(nic, iface) {
		return false
	}
	var rows []lldpNetworkRow
	switch err := o.adapter.get(ctx, path, false, &rows); {
	case err == nil:
		return consistentLLDPNetworkList(rows, bridge, iface)
	case errors.Is(err, ErrDenied), errors.Is(err, ErrUnavailable):
		// Optional list unsupported or filtered; exact GETs and the host's
		// separate live sysfs membership proof are still required.
		return true
	default:
		return false
	}
}

func (o *LLDPObserver) Read(parent context.Context) (LLDPObservation, error) {
	ctx, cancel := context.WithTimeout(parent, o.timeout)
	defer cancel()
	if !o.confirmedMembership(ctx) {
		return LLDPObservation{}, ErrLLDPMembership
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodGet, o.metricsURL, nil)
	if err != nil {
		return LLDPObservation{}, ErrLLDPExporter
	}
	req.Header.Set("Accept", "text/plain; version=0.0.4")
	req.Header.Set("Cache-Control", "no-cache")
	resp, err := o.http.Do(req)
	if err != nil {
		return LLDPObservation{}, ErrLLDPExporter
	}
	defer resp.Body.Close()
	if resp.StatusCode != http.StatusOK || resp.ContentLength > maxLLDPBody ||
		(resp.Header.Get("Content-Encoding") != "" && resp.Header.Get("Content-Encoding") != "identity") {
		return LLDPObservation{}, ErrLLDPExporter
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxLLDPBody+1))
	if err != nil || len(body) > maxLLDPBody {
		return LLDPObservation{}, ErrLLDPExporter
	}
	return parseLLDPSnapshot(body, o.binding.Bridge, o.binding.BridgeMAC, o.settings.Interface, time.Now())
}

func parseLLDPSnapshot(body []byte, bridge, bridgeMAC, iface string, now time.Time) (LLDPObservation, error) {
	var found LLDPObservation
	s := bufio.NewScanner(bytes.NewReader(body))
	s.Buffer(make([]byte, 1024), 16<<10)
	count := 0
	for s.Scan() {
		count++
		if count > maxLLDPRows {
			return LLDPObservation{}, ErrLLDPExporter
		}
		line := strings.TrimSpace(s.Text())
		if name, raw, ok := strings.Cut(line, " "); ok && name == "node_textfile_scrape_error" && strings.TrimSpace(raw) != "0" {
			return LLDPObservation{}, ErrLLDPExporter
		}
		if !strings.HasPrefix(line, lldpMetric) {
			continue
		}
		rest := strings.TrimPrefix(line, lldpMetric)
		if rest != "" && rest[0] != '{' && rest[0] != ' ' && rest[0] != '\t' {
			continue // a different metric with a shared prefix
		}
		labels, value, valid := lldpMetricLabels(rest)
		if !valid || !found.SnapshotAt.IsZero() || labels["schema"] != "1" || labels["bridge"] != bridge ||
			labels["bridge_mac"] != bridgeMAC || labels["ifname"] != iface || labels["chassis_subtype"] != "mac" {
			return LLDPObservation{}, ErrLLDPNeighbor
		}
		chassis, id, desc := labels["chassis_id"], labels["port_id"], labels["port_description"]
		if !identity.ValidCompanionMAC(chassis) || chassis == bridgeMAC || !validLLDPText(id, false) || !validLLDPText(desc, true) {
			return LLDPObservation{}, ErrLLDPNeighbor
		}
		switch labels["port_subtype"] {
		case "mac":
			if !identity.ValidCompanionMAC(strings.ToLower(id)) {
				return LLDPObservation{}, ErrLLDPNeighbor
			}
		case "ifname", "local", "ifalias", "port-component":
			// These values are opaque data, never interpreted as port numbers.
		default:
			return LLDPObservation{}, ErrLLDPNeighbor
		}
		ttl, ok := lldpUint(labels["ttl_seconds"], 5)
		at, timeOK := lldpUnix(value)
		if !ok || ttl < 1 || ttl > 65535 || !timeOK {
			return LLDPObservation{}, ErrLLDPNeighbor
		}
		found = LLDPObservation{SnapshotAt: at, ChassisMAC: chassis, PortID: id, PortDescription: desc}
		if !found.Fresh(now) {
			return LLDPObservation{}, ErrLLDPNeighbor
		}
	}
	if s.Err() != nil {
		return LLDPObservation{}, ErrLLDPExporter
	}
	if found.SnapshotAt.IsZero() {
		return LLDPObservation{}, ErrLLDPNeighbor
	}
	return found, nil
}

func lldpUint(value string, max int) (uint64, bool) {
	if len(value) == 0 || len(value) > max {
		return 0, false
	}
	for _, c := range value {
		if c < '0' || c > '9' {
			return 0, false
		}
	}
	n, err := strconv.ParseUint(value, 10, 64)
	return n, err == nil
}

// node_exporter can render a seconds integer using scientific notation.
// Accept only an exactly integral, bounded Unix value.
func lldpUnix(value string) (time.Time, bool) {
	if len(value) > 32 {
		return time.Time{}, false
	}
	for _, c := range value {
		if !(c >= '0' && c <= '9' || c == '.' || c == 'e' || c == 'E' || c == '+' || c == '-') {
			return time.Time{}, false
		}
	}
	n, err := strconv.ParseFloat(value, 64)
	if err != nil || n < 1 || n > 253402300799 || float64(int64(n)) != n {
		return time.Time{}, false
	}
	return time.Unix(int64(n), 0), true
}

func validLLDPText(s string, empty bool) bool {
	if len(s) > 128 || s == "" && !empty {
		return false
	}
	for _, c := range s {
		if c < ' ' || c > '~' {
			return false
		}
	}
	return true
}

// Parse only the allowlisted family and its exact ten labels. Go string
// escape extensions are not part of Prometheus text format.
func lldpMetricLabels(s string) (map[string]string, string, bool) {
	if len(s) < 3 || s[0] != '{' {
		return nil, "", false
	}
	out := map[string]string{}
	s = s[1:]
	for {
		if len(s) == 0 || len(out) >= 10 {
			return nil, "", false
		}
		key, rest, has := strings.Cut(s, "=\"")
		if !has {
			return nil, "", false
		}
		switch key {
		case "schema", "bridge", "bridge_mac", "ifname", "chassis_subtype", "chassis_id", "port_subtype", "port_id", "port_description", "ttl_seconds":
		default:
			return nil, "", false
		}
		if _, exists := out[key]; exists {
			return nil, "", false
		}
		var value strings.Builder
		i := 0
		for ; i < len(rest) && rest[i] != '"'; i++ {
			ch := rest[i]
			if ch == '\\' {
				i++
				if i >= len(rest) || (rest[i] != '\\' && rest[i] != '"') {
					return nil, "", false
				}
				ch = rest[i]
			}
			if value.Len() >= 128 || ch < ' ' || ch > '~' {
				return nil, "", false
			}
			value.WriteByte(ch)
		}
		if i+1 >= len(rest) {
			return nil, "", false
		}
		out[key] = value.String()
		switch rest[i+1] {
		case ',':
			s = rest[i+2:]
		case '}':
			if len(out) != 10 || i+2 >= len(rest) || (rest[i+2] != ' ' && rest[i+2] != '\t') {
				return nil, "", false
			}
			return out, strings.TrimSpace(rest[i+2:]), true
		default:
			return nil, "", false
		}
	}
}
