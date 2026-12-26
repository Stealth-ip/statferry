package proxmox

import (
	"bytes"
	"context"
	"encoding/json"
	"io"
	"net/url"
	"sort"
	"strings"
	"sync"

	"statferry/internal/config"
)

const maxDiscoveredNodes = 64
const discoveryConcurrency = 8

type NodeCandidate struct {
	Name     string
	Eligible bool
	Err      error
}
type Discovery struct {
	Nodes []NodeCandidate
	// ValidList means the membership list was complete. Individual candidates
	// may still have denied, unavailable or unknown scope.
	ValidList bool
}

// Discover uses the existing HTTPS envelope and transport; it never calls
// another-user permission API, cluster status, or guest inventory before
// a separate exact-path self permission and node status proof.
func Discover(parent context.Context, s config.CompactSource, polling config.Polling) (Discovery, error) {
	a, err := newAdapter("", s.PVEConnection(), polling)
	if err != nil {
		return Discovery{}, err
	}
	defer a.Close()
	a.strictDiscovery = true
	ctx, cancel := context.WithTimeout(parent, polling.Timeout)
	defer cancel()
	var raw json.RawMessage
	if err = a.get(ctx, "/nodes", false, &raw); err != nil {
		return Discovery{}, err
	}
	var list []map[string]json.RawMessage
	if !distinctJSON(raw) || json.Unmarshal(raw, &list) != nil || len(list) > maxDiscoveredNodes {
		return Discovery{}, ErrResponse
	}
	seen := map[string]bool{}
	candidates := make(map[string]NodeCandidate)
	for _, rawRow := range list {
		var row struct{ Name, Status string }
		if json.Unmarshal(rawRow["node"], &row.Name) != nil || json.Unmarshal(rawRow["status"], &row.Status) != nil {
			return Discovery{}, ErrResponse
		}
		if !config.ValidPVENode(row.Name) || seen[strings.ToLower(row.Name)] || (row.Status != "online" && row.Status != "offline" && row.Status != "unknown") {
			return Discovery{}, ErrResponse
		}
		seen[strings.ToLower(row.Name)] = true
		c := NodeCandidate{Name: row.Name}
		if row.Status != "online" {
			c.Err = ErrScope
		}
		candidates[row.Name] = c
	}
	names := s.PVEFilter()
	if names == nil {
		for name := range candidates {
			names = append(names, name)
		}
	}
	sort.Strings(names)
	out := Discovery{ValidList: true, Nodes: make([]NodeCandidate, len(names))}
	var group sync.WaitGroup
	sem := make(chan struct{}, discoveryConcurrency)
	for i, name := range names {
		c, ok := candidates[name]
		if !ok {
			c = NodeCandidate{Name: name, Err: ErrScope}
		}
		out.Nodes[i] = c
		if c.Err != nil {
			continue
		}
		group.Add(1)
		go func(i int, name string) {
			defer group.Done()
			select {
			case sem <- struct{}{}:
				defer func() { <-sem }()
			case <-ctx.Done():
				out.Nodes[i].Err = ctx.Err()
				return
			}
			err := a.checkNodePermission(ctx, name)
			if err == nil {
				var status struct {
					PVEVersion string `json:"pveversion"`
				}
				err = a.get(ctx, "/nodes/"+name+"/status", false, &status)
				if err == nil && !strings.HasPrefix(status.PVEVersion, "pve-manager/9.") {
					err = ErrVersion
				}
			}
			out.Nodes[i].Err = err
			out.Nodes[i].Eligible = err == nil
		}(i, name)
	}
	group.Wait()
	return out, nil
}

func (a *Adapter) checkNodePermission(ctx context.Context, node string) error {
	if !config.ValidPVENode(node) {
		return ErrScope
	}
	path := "/nodes/" + node
	var raw json.RawMessage
	query := url.Values{"path": {path}}.Encode()
	if err := a.getQuery(ctx, "/access/permissions", query, &raw); err != nil {
		return err
	}
	var result map[string]map[string]json.RawMessage
	if !distinctJSON(raw) || json.Unmarshal(raw, &result) != nil || len(result) != 1 || result[path] == nil {
		return ErrResponse
	}
	value, ok := result[path]["Sys.Audit"]
	if !ok {
		return ErrDenied
	}
	for _, v := range result[path] {
		var flag apiBool
		if json.Unmarshal(v, &flag) != nil {
			return ErrResponse
		}
	}
	// API value is propagation, not a permission boolean. Presence grants
	// the exact path even when non-propagating (0 or false).
	var flag apiBool
	if json.Unmarshal(value, &flag) != nil {
		return ErrResponse
	}
	return nil
}

// Compact polls must re-establish own exact node scope before guest reads.
// A transient or explicit denial is a complete unavailable observation.
func (a *Adapter) PollAuthorized(parent context.Context) (Inventory, error) {
	ctx, cancel := context.WithTimeout(parent, a.timeout)
	defer cancel()
	if err := a.checkNodePermission(ctx, a.settings.Node); err != nil {
		return Inventory{}, err
	}
	strict := *a
	strict.strictDiscovery = true
	return strict.Poll(ctx)
}

// Reject duplicate JSON object keys in discovery, including privilege keys.
// Bounded response bytes are already enforced by get; depth bound prevents
// recursively malicious objects. Unlike inventory, discovery authorization
// cannot safely rely on JSON last-key-wins behaviour.
func distinctJSON(raw []byte) bool {
	d := json.NewDecoder(bytes.NewReader(raw))
	var walk func(int) bool
	walk = func(depth int) bool {
		if depth > 32 {
			return false
		}
		t, e := d.Token()
		if e != nil {
			return false
		}
		switch t {
		case json.Delim('{'):
			seen := map[string]bool{}
			for d.More() {
				k, e := d.Token()
				key, ok := k.(string)
				if e != nil || !ok || seen[key] {
					return false
				}
				seen[key] = true
				if !walk(depth + 1) {
					return false
				}
			}
			end, e := d.Token()
			return e == nil && end == json.Delim('}')
		case json.Delim('['):
			for d.More() {
				if !walk(depth + 1) {
					return false
				}
			}
			end, e := d.Token()
			return e == nil && end == json.Delim(']')
		case json.Delim('}'), json.Delim(']'):
			return false
		default:
			return true
		}
	}
	if !walk(0) {
		return false
	}
	_, err := d.Token()
	return err == io.EOF
}
