package config

import (
	"errors"
	"io"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"syscall"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/source"
)

var ErrCompactState = errors.New("compact state root or projection path is unsafe, unavailable or contains conflicting saved identity; use a dedicated state root")

const maxCompactSavedNodes = 512

type CompactStateMetadata struct {
	dirMAC      map[string]string
	macDir      map[string]string
	directories []os.FileInfo
	aliases     map[string]string
	origins     map[string]string
	parents     map[string]bool
}

// Walk every existing ancestor with Lstat; no symlink resolution, path
// substitution or non-directory mount is accepted. Existing managed directories
// must be process-owned, not group/world writable, and accessible.
func inspectCompactPath(path string, managed bool) error {
	if !compactPath(path) {
		return ErrCompactState
	}
	rootInfo, rootErr := os.Stat("/")
	if rootErr != nil {
		return ErrCompactState
	}
	rootStat, ok := rootInfo.Sys().(*syscall.Stat_t)
	if !ok {
		return ErrCompactState
	}
	rootUID := rootStat.Uid // root may be remapped in a user namespace
	paths := []string{}
	for p := path; p != "/"; p = filepath.Dir(p) {
		paths = append(paths, p)
	}
	for i := len(paths) - 1; i >= 0; i-- {
		p := paths[i]
		info, err := os.Lstat(p)
		if errors.Is(err, os.ErrNotExist) {
			if syscall.Access(filepath.Dir(p), 3) != nil {
				return ErrCompactState
			}
			return nil
		}
		if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 {
			return ErrCompactState
		}
		stat, ok := info.Sys().(*syscall.Stat_t)
		if !ok || stat.Uid != rootUID && stat.Uid != uint32(os.Geteuid()) || info.Mode().Perm()&0o022 != 0 && !(stat.Uid == rootUID && info.Mode()&os.ModeSticky != 0) {
			return ErrCompactState
		}
		if i == 0 && managed && !accessibleStateDirectory(p) {
			return ErrCompactState
		}
	}
	return nil
}

func readBoundedDir(path string, n int) ([]os.DirEntry, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer f.Close()
	rows, err := f.ReadDir(n + 1)
	if len(rows) > n {
		return nil, ErrCompactState
	}
	// File.ReadDir(n) returns EOF only for empty/end-of-dir.
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, ErrCompactState
	}
	return rows, nil
}

func (m *CompactStateMetadata) addDirectory(path string) error {
	if err := inspectCompactPath(path, true); err != nil {
		return err
	}
	st, err := os.Lstat(path)
	if err != nil {
		return ErrCompactState
	}
	for _, old := range m.directories {
		if os.SameFile(old, st) {
			return ErrCompactState
		}
	}
	m.directories = append(m.directories, st)
	return nil
}

// CompactStatePreflight scans only the dedicated bounded state hierarchy.
// Existing legacy identity files, aliases and collisions are rejected, not
// overwritten. Missing directories are permitted without a write probe.
func (c CompactConfig) CompactStatePreflight() (CompactStateMetadata, error) {
	m := CompactStateMetadata{dirMAC: map[string]string{}, macDir: map[string]string{}, aliases: map[string]string{}, origins: map[string]string{}, parents: map[string]bool{}}
	root := string(c.StateRoot)
	if err := inspectCompactPath(root, true); err != nil {
		return m, err
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return m, nil
	} else if err != nil {
		return m, ErrCompactState
	}
	if err := m.addDirectory(root); err != nil {
		return m, err
	}
	entries, err := readBoundedDir(root, 2)
	if err != nil {
		return m, ErrCompactState
	}
	for _, e := range entries {
		if e.Name() == ".compact.lock" {
			info, err := e.Info()
			if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
				return m, ErrCompactState
			}
			continue
		}
		if e.Name() != "sources" || !e.IsDir() {
			return m, ErrCompactState
		}
	}
	sources := filepath.Join(root, "sources")
	if _, err := os.Lstat(sources); errors.Is(err, os.ErrNotExist) {
		return m, nil
	} else if err != nil {
		return m, ErrCompactState
	}
	if err := m.addDirectory(sources); err != nil {
		return m, err
	}
	sourceDirs, err := readBoundedDir(sources, 64)
	if err != nil {
		return m, ErrCompactState
	}
	count := 0
	for _, s := range sourceDirs {
		if !compactID(s.Name()) || !s.IsDir() {
			return m, ErrCompactState
		}
		sourceDir := filepath.Join(sources, s.Name())
		if err := m.addDirectory(sourceDir); err != nil {
			return m, err
		}
		rows, err := readBoundedDir(sourceDir, 1)
		if err != nil {
			return m, ErrCompactState
		}
		if len(rows) == 0 {
			continue
		}
		if !rows[0].IsDir() {
			return m, ErrCompactState
		}
		kind := rows[0].Name()
		if configured, ok := c.Sources[s.Name()]; ok && (kind == "nodes" && configured.Kind != source.Proxmox || kind == "routeros" && configured.Kind != source.RouterOS) {
			return m, ErrCompactState
		}
		if kind == "routeros" {
			if err := m.scanRouterState(sourceDir, s.Name()); err != nil {
				return m, err
			}
			continue
		}
		if kind != "nodes" {
			return m, ErrCompactState
		}
		nodes := filepath.Join(sourceDir, "nodes")
		if err := m.addDirectory(nodes); err != nil {
			return m, err
		}
		dirs, err := readBoundedDir(nodes, maxCompactSavedNodes-count)
		if err != nil {
			return m, ErrCompactState
		}
		for _, d := range dirs {
			count++
			dir := filepath.Join(nodes, d.Name())
			if !d.IsDir() || !strings.HasPrefix(d.Name(), "pve-") || len(d.Name()) != 36 {
				return m, ErrCompactState
			}
			if err := m.addDirectory(dir); err != nil {
				return m, err
			}
			b, mac, err := identity.ProjectionIdentityMetadata(dir)
			if errors.Is(err, os.ErrNotExist) {
				// A crash before the first atomic record may leave a directory or lock.
				rows, e := readBoundedDir(dir, 1)
				if e != nil || len(rows) > 0 && rows[0].Name() != ".identity.lock" {
					return m, ErrCompactState
				}
				continue
			}
			if err != nil || !ValidPVENode(b.Node) || b.SourceID != compactDerivedID("pve", s.Name(), b.Node) ||
				b.ProjectionID != compactDerivedID("switch", s.Name(), b.Node) || d.Name() != b.SourceID || m.macDir[mac] != "" {
				return m, ErrCompactState
			}
			alias := s.Name() + "\x00" + strings.ToLower(b.Node)
			if m.aliases[alias] != "" && m.aliases[alias] != dir {
				return m, ErrCompactState
			}
			m.aliases[alias] = dir
			endpoint, e := url.Parse(b.SourceEndpoint)
			if e != nil || endpoint.Path != "/api2/json" || endpoint.RawPath != "" {
				return m, ErrCompactState
			}
			endpoint.Path = ""
			source := Proxmox{Endpoint: endpoint.String()}
			canonical, e := source.CanonicalOrigin()
			if e != nil {
				return m, ErrCompactState
			}
			originNode := canonical + "\x00" + strings.ToLower(b.Node)
			if old := m.origins[originNode]; old != "" && old != dir {
				return m, ErrCompactState
			}
			m.origins[originNode] = dir
			m.dirMAC[dir] = mac
			m.macDir[mac] = dir
		}
	}
	return m, nil
}

type compactSavedRouterRole struct {
	model   string
	binding identity.Binding
	mac     string
}

func (m *CompactStateMetadata) scanRouterState(sourceDir, sourceKey string) error {
	base := filepath.Join(sourceDir, "routeros")
	if err := m.addDirectory(base); err != nil {
		return err
	}
	entries, err := readBoundedDir(base, 2)
	if err != nil {
		return ErrCompactState
	}
	roles := map[string]bool{}
	// Validate all role directories (including the sibling) before opening
	// either record. Directory iteration order is not trusted; symlinks and
	// aliased directory inodes fail before a metadata read.
	for _, entry := range entries {
		role := entry.Name()
		if (role != "primary" && role != "companion") || !entry.IsDir() {
			return ErrCompactState
		}
		if err = m.addDirectory(filepath.Join(base, role)); err != nil {
			return err
		}
		roles[role] = true
	}
	var primary compactSavedRouterRole
	for _, role := range []string{"primary", "companion"} {
		if !roles[role] {
			continue
		}
		record, err := m.scanRouterRole(base, sourceKey, role)
		if err != nil {
			return err
		}
		if role == "primary" {
			primary = record
			continue
		}
		if record.mac != "" && (primary.model != profile.GatewayFiber || primary.binding.SourceEndpoint != record.binding.SourceEndpoint || primary.mac == record.mac) {
			return ErrCompactState
		}
	}
	return nil
}
func (m *CompactStateMetadata) scanRouterRole(base, sourceKey, role string) (compactSavedRouterRole, error) {
	var out compactSavedRouterRole
	dir := filepath.Join(base, role)
	model, b, mac, err := identity.CompactProjectionIdentityMetadata(dir)
	if errors.Is(err, os.ErrNotExist) {
		rows, e := readBoundedDir(dir, 1)
		if e != nil || len(rows) > 0 && rows[0].Name() != ".identity.lock" {
			return out, ErrCompactState
		}
		return out, nil
	}
	if err != nil || b.SourceKind != "routeros" || b.Node != "" || model != profile.GatewayFiber && model != profile.Flex25G8PoE || b.SourceID != compactDerivedID("router", sourceKey, role) || b.ProjectionID != compactDerivedID(role, sourceKey, "routeros") || role == "companion" && (model != profile.Flex25G8PoE || b.DeviceMAC == "") || m.macDir[mac] != "" {
		return out, ErrCompactState
	}
	canonical, e := compactRouterOrigin(RouterOS{Endpoint: strings.TrimPrefix(b.SourceEndpoint, "routeros+tls://")})
	if e != nil || b.SourceEndpoint != "routeros+tls://"+canonical {
		return out, ErrCompactState
	}
	originNode := b.SourceEndpoint + "\x00"
	if old := m.origins[originNode]; old != "" && old != base {
		return out, ErrCompactState
	}
	m.origins[originNode] = base
	alias := sourceKey + "\x00" + role
	if old := m.aliases[alias]; old != "" && old != dir {
		return out, ErrCompactState
	}
	m.aliases[alias] = dir
	m.dirMAC[dir] = mac
	m.macDir[mac] = dir
	return compactSavedRouterRole{model: model, binding: b, mac: mac}, nil
}

func (m CompactStateMetadata) ReservedMACs() []string {
	out := make([]string, 0, len(m.macDir))
	for mac := range m.macDir {
		out = append(out, mac)
	}
	for mac := range m.parents {
		if m.macDir[mac] == "" {
			out = append(out, mac)
		}
	}
	return out
}

// InspectInstance checks immutable identity for each selected node, including
// explicit bridge/parent conflicts against dormant known identities.
func (m *CompactStateMetadata) InspectInstance(s Config) (PVEInstanceMetadata, error) {
	if err := inspectCompactPath(s.UniFi.StateDir, true); err != nil {
		return PVEInstanceMetadata{}, err
	}
	p := s.Projection
	sourceID := filepath.Base(filepath.Dir(filepath.Dir(s.UniFi.StateDir)))
	alias := sourceID + "\x00" + strings.ToLower(p.Binding.Node)
	if !p.IsProxmox() {
		alias += filepath.Base(s.UniFi.StateDir)
	}
	if old := m.aliases[alias]; old != "" && old != s.UniFi.StateDir {
		return PVEInstanceMetadata{}, ErrCompactState
	}
	m.aliases[alias] = s.UniFi.StateDir
	explicit := p.Binding.BridgeMAC
	if !p.IsProxmox() {
		explicit = p.Binding.DeviceMAC
	}
	mac, err := identity.InspectProjectionMAC(s.UniFi.StateDir, s.UniFi.InformURL, p.Model, explicit, p.Binding)
	if err != nil {
		return PVEInstanceMetadata{}, err
	}
	if mac == "" {
		mac = explicit
	}
	if existing := m.macDir[mac]; mac != "" && existing != "" && existing != s.UniFi.StateDir {
		return PVEInstanceMetadata{}, ErrCompactState
	}
	if mac != "" {
		m.macDir[mac] = s.UniFi.StateDir
		m.dirMAC[s.UniFi.StateDir] = mac
	}
	var origin string
	if p.IsProxmox() {
		origin, err = s.Proxmox.CanonicalOrigin()
	} else {
		var endpoint string
		endpoint, err = compactRouterOrigin(s.RouterOS)
		origin = "routeros+tls://" + endpoint
		if origin != p.Binding.SourceEndpoint {
			return PVEInstanceMetadata{}, ErrCompactState
		}
	}
	if err != nil {
		return PVEInstanceMetadata{}, err
	}
	originNode := origin + "\x00" + strings.ToLower(p.Binding.Node)
	originDir := s.UniFi.StateDir
	if !p.IsProxmox() {
		originDir = filepath.Dir(originDir)
	}
	if old := m.origins[originNode]; old != "" && old != originDir {
		return PVEInstanceMetadata{}, ErrCompactState
	}
	m.origins[originNode] = originDir
	if s.Companion != nil {
		if err := identity.CheckCompanionWANLayout(s.UniFi.StateDir, s.UniFi.InformURL, p.Binding); err != nil {
			return PVEInstanceMetadata{}, err
		}
	}
	meta := PVEInstanceMetadata{Origin: origin, KnownMAC: mac}
	if p.Uplink != nil {
		meta.ParentMAC, meta.ParentPort = p.Uplink.ParentMAC, p.Uplink.ParentPort
		m.parents[meta.ParentMAC] = true
	}
	return meta, nil
}

func (c CompactConfig) PrepareStateDirectory(dir string) error {
	root := string(c.StateRoot)
	rel, err := filepath.Rel(root, dir)
	if err != nil || rel == "." || strings.HasPrefix(rel, "..") || !compactPath(dir) {
		return ErrCompactState
	}
	if err := inspectCompactPath(dir, true); err != nil {
		return err
	}
	if err := os.MkdirAll(dir, 0o700); err != nil {
		return ErrCompactState
	}
	// Recheck complete hierarchy and every managed component before use.
	for p := dir; ; p = filepath.Dir(p) {
		if err := inspectCompactPath(p, true); err != nil {
			return err
		}
		if p == root {
			break
		}
	}
	return nil
}

// LockCompactRoot serializes new identity admission across compact processes.
// No lock or directory is created by check/doctor. Call only after a fresh
// authorized inventory, before the first state mutation.
func (c CompactConfig) LockCompactRoot() (*os.File, error) {
	root := string(c.StateRoot)
	if err := inspectCompactPath(root, true); err != nil {
		return nil, err
	}
	if err := os.MkdirAll(root, 0o700); err != nil {
		return nil, ErrCompactState
	}
	if err := inspectCompactPath(root, true); err != nil {
		return nil, err
	}
	fd, err := syscall.Open(filepath.Join(root, ".compact.lock"), syscall.O_CREAT|syscall.O_RDWR|syscall.O_NOFOLLOW|syscall.O_CLOEXEC|syscall.O_NONBLOCK, 0o600)
	if err != nil {
		return nil, ErrCompactState
	}
	f := os.NewFile(uintptr(fd), "compact lock")
	st, e := f.Stat()
	if e != nil || !st.Mode().IsRegular() || st.Mode().Perm()&0o077 != 0 || st.Sys().(*syscall.Stat_t).Uid != uint32(os.Geteuid()) || syscall.Flock(fd, syscall.LOCK_EX|syscall.LOCK_NB) != nil {
		f.Close()
		return nil, ErrCompactState
	}
	return f, nil
}

// PreflightInstances validates all known/selected bindings as one cohort
// before runtime may create any new identity.
func (m *CompactStateMetadata) PreflightInstances(instances []Config) (map[string]PVEInstanceMetadata, error) {
	out := map[string]PVEInstanceMetadata{}
	bindings := map[string]identity.Binding{}
	parentSlots := map[struct {
		mac  string
		port int
	}]bool{}
	for _, s := range instances {
		key := s.Projection.Binding.SourceID
		if prior, ok := bindings[key]; ok {
			if prior != s.Projection.Binding {
				return nil, ErrCompactState
			}
			continue
		}
		bindings[key] = s.Projection.Binding
		meta, err := m.InspectInstance(s)
		if err != nil {
			return nil, err
		}
		if meta.ParentMAC != "" {
			slot := struct {
				mac  string
				port int
			}{meta.ParentMAC, meta.ParentPort}
			if parentSlots[slot] {
				return nil, ErrCompactState
			}
			parentSlots[slot] = true
		}
		out[key] = meta
	}
	for _, meta := range out {
		if meta.ParentMAC != "" && m.macDir[meta.ParentMAC] != "" {
			return nil, ErrCompactState
		}
	}
	return out, nil
}
