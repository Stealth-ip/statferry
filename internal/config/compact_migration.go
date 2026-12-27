package config

import (
	"context"
	"errors"
	"io"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"strings"
	"syscall"

	"statferry/internal/identity"
	"statferry/internal/profile"
)

const MaxMigrationConfigs = 16

var (
	ErrMigrationScope      = errors.New("migration requires complete exact compatible switch-only RouterOS and PVE scope; keep unsupported legacy configurations unchanged")
	ErrMigrationWiredScope = errors.New("legacy automatic switch wired clients may include routed-only clients; compact ownership requires confirmed bridge forwarding; retain legacy or validate an explicit compatible uplink before import")
	ErrMigrationTarget     = errors.New("migration target must be a dedicated empty compact state root with no existing sources")
	ErrMigrationPath       = errors.New("migration state paths must be secure, distinct, non-nested and disjoint from the old stores")
	ErrMigrationCommit     = errors.New("migration could not publish the complete no-overwrite state tree")
	ErrMigrationDurability = errors.New("migration state tree was published but durability or final cleanup could not be confirmed; do not overwrite or retry, verify the target before starting")
)

type migrationEntry struct {
	old, target          identity.MigrationSpec
	oldRecord, newRecord identity.Record // private controller session; never formatted
}

// CompactMigrationPlan contains only the explicit offline import transaction.
// The caller can report counts, not raw records, state paths or credentials.
type CompactMigrationPlan struct {
	root           string
	entries        []migrationEntry
	routers, nodes int
}

func (p *CompactMigrationPlan) Counts() (routers, nodes int) { return p.routers, p.nodes }

func migrationTargetEmpty(c *CompactConfig) error {
	root := string(c.StateRoot)
	if err := inspectCompactPath(root, true); err != nil {
		return ErrMigrationTarget
	}
	if _, err := os.Lstat(root); errors.Is(err, os.ErrNotExist) {
		return nil
	} else if err != nil {
		return ErrMigrationTarget
	}
	entries, err := readBoundedDir(root, 1)
	if err != nil {
		return ErrMigrationTarget
	}
	for _, entry := range entries {
		if entry.Name() != ".compact.lock" || entry.Type()&os.ModeSymlink != 0 {
			return ErrMigrationTarget
		}
		info, err := entry.Info()
		if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
			return ErrMigrationTarget
		}
		st, ok := info.Sys().(*syscall.Stat_t)
		if !ok || st.Uid != uint32(os.Geteuid()) || st.Nlink != 1 {
			return ErrMigrationTarget
		}
	}
	return nil
}

func sameStringSet(a, b []string) bool       { return slices.Equal(sortedCopy(a), sortedCopy(b)) }
func sameIntSet(a, b []int) bool             { return slices.Equal(sortedCopy(a), sortedCopy(b)) }
func sortedCopy[T ~string | ~int](x []T) []T { copy := slices.Clone(x); slices.Sort(copy); return copy }
func sameRuntime(a, b *ProxmoxLXCRuntime) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return sameIntSet(a.GuestIDs, b.GuestIDs)
}
func sameUplink(a, b *PVEUplink) bool {
	if a == nil || b == nil {
		return a == nil && b == nil
	}
	return *a == *b
}

func migrationKey(s Config) (string, error) {
	if s.Projection != nil && s.Projection.IsProxmox() {
		if s.Proxmox == nil || s.Proxmox.Cluster != "" || s.Projection.Binding.Cluster != "" {
			return "", ErrMigrationScope
		}
		origin, err := s.Proxmox.CanonicalOrigin()
		if err != nil {
			return "", ErrMigrationScope
		}
		return "pve\x00" + origin + "\x00" + s.Proxmox.Node, nil
	}
	if s.Mode != ModeSwitchOnly || s.Companion != nil || len(s.Ports) != 0 || s.SNMP != nil || s.IPFIX != nil || s.WANMonitor != nil || s.ReportWANLease || s.ReportWANMedia ||
		s.Projection != nil && (s.Projection.Model != profile.Flex25G8PoE || s.Projection.Binding.SourceKind != "routeros") {
		return "", ErrMigrationScope
	}
	origin, err := compactRouterOrigin(s.RouterOS)
	if err != nil {
		return "", ErrMigrationScope
	}
	return "router\x00" + origin, nil
}

func migrationSpecs(old, target Config) (identity.MigrationSpec, identity.MigrationSpec, error) {
	if old.UniFi.InformURL != target.UniFi.InformURL {
		return identity.MigrationSpec{}, identity.MigrationSpec{}, ErrMigrationScope
	}
	oldBinding := identity.Binding{}
	if old.Projection != nil {
		oldBinding = old.Projection.Binding
	}
	newBinding := target.Projection.Binding
	model := target.Projection.Model
	var oldMAC, newMAC string
	if target.Projection.IsProxmox() {
		if old.Proxmox == nil || target.Proxmox == nil || old.Projection == nil || !old.Projection.IsProxmox() || old.Projection.Model != model ||
			old.Proxmox.Node != target.Proxmox.Node || old.Proxmox.Cluster != "" ||
			!sameStringSet(old.Proxmox.Bridges, target.Proxmox.Bridges) || old.Proxmox.NativeVLAN != target.Proxmox.NativeVLAN || !sameIntSet(old.Proxmox.GuestIDs, target.Proxmox.GuestIDs) ||
			!sameRuntime(old.Proxmox.LXCRuntime, target.Proxmox.LXCRuntime) || !sameUplink(old.Projection.Uplink, target.Projection.Uplink) ||
			oldBinding.Bridge != newBinding.Bridge || oldBinding.BridgeMAC != newBinding.BridgeMAC {
			return identity.MigrationSpec{}, identity.MigrationSpec{}, ErrMigrationScope
		}
		oldMAC, newMAC = oldBinding.BridgeMAC, newBinding.BridgeMAC
	} else {
		var before, after SwitchSettings
		if old.Switch != nil {
			before = *old.Switch
		}
		if target.Switch != nil {
			after = *target.Switch
		}
		// Legacy automatic switch mode may include direct routed clients
		// from ARP, while compact coordinated mode intentionally uses only
		// current bridge forwarding. Equal settings cannot prove equal scope
		// without a source poll; refuse an offline silent narrowing.
		if before.WiredClients != nil && before.Uplink == "" {
			return identity.MigrationSpec{}, identity.MigrationSpec{}, ErrMigrationWiredScope
		}
		oldMAC, newMAC = before.MAC, newBinding.DeviceMAC
		if before.MAC != after.MAC || before.MAC != newMAC || before.Uplink != after.Uplink ||
			(before.WiredClients == nil) != (after.WiredClients == nil) || before.WiredClients != nil && *before.WiredClients != *after.WiredClients ||
			old.RouterOS.PortSpeed != target.RouterOS.PortSpeed || old.RouterOS.PoEInventory != target.RouterOS.PoEInventory ||
			old.RouterOS.PoECapabilityProfile != target.RouterOS.PoECapabilityProfile {
			return identity.MigrationSpec{}, identity.MigrationSpec{}, ErrMigrationScope
		}
	}
	return identity.MigrationSpec{Dir: old.UniFi.StateDir, InformURL: old.UniFi.InformURL, Model: model, ExplicitMAC: oldMAC, Binding: oldBinding},
		identity.MigrationSpec{Dir: target.UniFi.StateDir, InformURL: target.UniFi.InformURL, Model: model, ExplicitMAC: newMAC, Binding: newBinding}, nil
}

// validateMigrationPaths checks old paths pairwise and against the target.
// Canonical text and existing directory inodes catch aliases from symlinks
// and bind mounts. A missing target is rechecked after creation under lock.
func validateMigrationPaths(root string, entries []migrationEntry) error {
	if err := inspectCompactPath(root, true); err != nil {
		return ErrMigrationPath
	}
	var locations []stateLocation
	rootInfo, rootErr := os.Lstat(root)
	if rootErr != nil && !errors.Is(rootErr, os.ErrNotExist) {
		return ErrMigrationPath
	}
	for _, e := range entries {
		path := e.old.Dir
		if err := inspectCompactPath(path, true); err != nil {
			return ErrMigrationPath
		}
		info, err := os.Lstat(path)
		if err != nil || !info.IsDir() {
			return ErrMigrationPath
		}
		// A bind mount alias of only an old store's child could otherwise
		// bypass ancestor-inode checks. Dedicated identity stores are flat;
		// reject subdirectories, symlinks and nonregular children rather than
		// trying to infer arbitrary mount topology.
		children, err := readBoundedDir(path, 128)
		if err != nil {
			return ErrMigrationPath
		}
		for _, child := range children {
			info, e := child.Info()
			if e != nil || !info.Mode().IsRegular() {
				return ErrMigrationPath
			}
		}
		loc := stateLocation{canonical: path, info: info}
		for _, other := range locations {
			overlap, err := stateOverlap(loc, other)
			if err != nil || overlap {
				return ErrMigrationPath
			}
		}
		// A target inside an old state or an old state under target is forbidden.
		if path == root || strings.HasPrefix(path, root+string(os.PathSeparator)) || strings.HasPrefix(root, path+string(os.PathSeparator)) {
			return ErrMigrationPath
		}
		if rootErr == nil {
			overlap, err := stateOverlap(loc, stateLocation{canonical: root, info: rootInfo})
			if err != nil || overlap {
				return ErrMigrationPath
			}
		} else {
			// Find any existing ancestor aliased to the old directory; a future
			// destination cannot be created inside an old store under another mount.
			for p := filepath.Dir(root); ; p = filepath.Dir(p) {
				st, err := os.Lstat(p)
				if err == nil && os.SameFile(info, st) {
					return ErrMigrationPath
				}
				if err != nil && !errors.Is(err, os.ErrNotExist) {
					return ErrMigrationPath
				}
				if p == "/" {
					break
				}
			}
		}
		locations = append(locations, loc)
	}
	return nil
}

// PlanCompactMigration performs no writes, lock acquisition or API access.
// The old configs must cover every target source/explicit PVE node exactly;
// imported stationary PVE scope cannot accidentally enable auto-adoption.
func PlanCompactMigration(target *CompactConfig, oldConfigs []Config) (*CompactMigrationPlan, error) {
	if target == nil || !target.SupportsCompactRuntime() || len(oldConfigs) == 0 || len(oldConfigs) > MaxMigrationConfigs {
		return nil, ErrMigrationScope
	}
	if err := migrationTargetEmpty(target); err != nil {
		return nil, err
	}
	plans := map[string]Config{}
	var targets []Config
	for _, id := range target.RouterOSSourceIDs() {
		s, err := target.RouterOSInstance(id)
		if err != nil {
			return nil, err
		}
		targets = append(targets, s)
	}
	for _, id := range target.PVESourceIDs() {
		nodes := target.Sources[id].PVEFilter()
		if len(nodes) == 0 {
			return nil, ErrMigrationScope
		}
		for _, node := range nodes {
			s, err := target.PVEInstance(id, node)
			if err != nil {
				return nil, err
			}
			targets = append(targets, s)
		}
	}
	for _, s := range targets {
		key, err := migrationKey(s)
		if err != nil {
			return nil, err
		}
		if _, exists := plans[key]; exists {
			return nil, ErrMigrationScope
		}
		plans[key] = s
	}
	m, err := target.CompactStatePreflight()
	if err != nil {
		return nil, err
	}
	if _, err = m.PreflightInstances(targets); err != nil {
		return nil, err
	}
	plan := &CompactMigrationPlan{root: string(target.StateRoot)}
	for _, old := range oldConfigs {
		if old.Compact != nil {
			return nil, ErrMigrationScope
		}
		instances := []Config{old}
		if old.Instances != nil {
			instances = old.Instances
		}
		for _, s := range instances {
			key, err := migrationKey(s)
			if err != nil {
				return nil, err
			}
			next, ok := plans[key]
			if !ok {
				return nil, ErrMigrationScope
			}
			a, b, err := migrationSpecs(s, next)
			if err != nil {
				return nil, err
			}
			plan.entries = append(plan.entries, migrationEntry{old: a, target: b})
			if next.Projection.IsProxmox() {
				plan.nodes++
			} else {
				plan.routers++
			}
			delete(plans, key)
		}
	}
	if len(plans) != 0 || len(plan.entries) == 0 {
		return nil, ErrMigrationScope
	}
	if err = validateMigrationPaths(string(target.StateRoot), plan.entries); err != nil {
		return nil, err
	}
	seenMAC := map[string]bool{}
	for i, e := range plan.entries {
		old, err := identity.InspectMigrationSource(e.old)
		if err != nil {
			return nil, err
		}
		next, err := identity.RebindMigrationRecord(old, e.target)
		if err != nil {
			return nil, err
		}
		if seenMAC[next.MAC] {
			return nil, ErrMigrationScope
		}
		seenMAC[next.MAC] = true
		plan.entries[i].oldRecord = old
		plan.entries[i].newRecord = next
	}
	for _, s := range targets {
		if s.Projection.Uplink != nil && seenMAC[s.Projection.Uplink.ParentMAC] {
			return nil, ErrMigrationScope
		}
	}
	sort.Slice(plan.entries, func(i, j int) bool { return plan.entries[i].old.Dir < plan.entries[j].old.Dir })
	return plan, nil
}

// ApplyCompactMigration is an explicit offline transaction. All old locks
// are existing/non-creating; all target records publish together with a
// single no-replace rename. It never writes old identity files.
func ApplyCompactMigration(plan *CompactMigrationPlan) error {
	return ApplyCompactMigrationContext(context.Background(), plan)
}

// Cancellation is honored until publication begins. Once the atomic rename
// succeeds, sync and report its actual outcome even if canceled meanwhile.
func ApplyCompactMigrationContext(ctx context.Context, plan *CompactMigrationPlan) error {
	if !migrationPublishSupported {
		return ErrMigrationCommit
	}
	return applyCompactMigrationWithContext(ctx, plan, publishMigrationTree, func(root *os.File) error { return root.Sync() })
}

type migrationPublisher func(root *os.File, oldRelative string) error

func applyCompactMigration(plan *CompactMigrationPlan, publish migrationPublisher) error {
	return applyCompactMigrationWithSync(plan, publish, func(root *os.File) error { return root.Sync() })
}
func applyCompactMigrationWithSync(plan *CompactMigrationPlan, publish migrationPublisher, syncRoot func(*os.File) error) error {
	return applyCompactMigrationWithContext(context.Background(), plan, publish, syncRoot)
}
func applyCompactMigrationWithContext(ctx context.Context, plan *CompactMigrationPlan, publish migrationPublisher, syncRoot func(*os.File) error) error {
	return applyCompactMigrationWithIO(ctx, plan, publish, syncRoot, syncMigrationParentPaths)
}
func applyCompactMigrationWithIO(ctx context.Context, plan *CompactMigrationPlan, publish migrationPublisher, syncRoot func(*os.File) error, syncParents func([]string) error) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	if plan == nil || !compactPath(plan.root) || len(plan.entries) == 0 {
		return ErrMigrationScope
	}
	rootPath := plan.root
	target := &CompactConfig{StateRoot: compactText(rootPath)}
	if err := migrationTargetEmpty(target); err != nil {
		return err
	}
	if err := validateMigrationPaths(rootPath, plan.entries); err != nil {
		return err
	}
	var oldLocks []*identity.MigrationLock
	defer func() {
		for i := len(oldLocks) - 1; i >= 0; i-- {
			oldLocks[i].Close()
		}
	}()
	for _, e := range plan.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		lock, err := identity.LockMigrationSource(e.old, e.oldRecord)
		if err != nil {
			return err
		}
		oldLocks = append(oldLocks, lock)
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	parents, err := migrationParentPaths(rootPath)
	if err != nil {
		return err
	}
	lock, err := target.LockCompactRoot()
	if err != nil {
		return err
	}
	defer lock.Close()
	if err = migrationTargetEmpty(target); err != nil {
		return err
	}
	if err = validateMigrationPaths(rootPath, plan.entries); err != nil {
		return err
	}
	// MkdirAll may have created the root and several ancestors. Persist each
	// newly created directory entry (and the root parent) before we publish
	// any imported identity. A root fsync alone cannot make its own name durable.
	if err = syncParents(parents); err != nil {
		return ErrMigrationCommit
	}
	// Revalidate records while all old/new locks remain held.
	for i, e := range plan.entries {
		if err := oldLocks[i].Verify(e.old, e.oldRecord); err != nil {
			return err
		}
		next, err := identity.RebindMigrationRecord(e.oldRecord, e.target)
		if err != nil || next != e.newRecord {
			return identity.ErrMigration
		}
	}
	root, err := os.Open(rootPath)
	if err != nil {
		return ErrMigrationCommit
	}
	defer root.Close()
	stage, err := os.MkdirTemp(rootPath, ".migration-")
	if err != nil {
		return ErrMigrationCommit
	}
	committed := false
	defer func() {
		if !committed {
			_ = os.RemoveAll(stage)
		}
	}()
	sources := filepath.Join(stage, "sources")
	if err = os.Mkdir(sources, 0700); err != nil {
		return ErrMigrationCommit
	}
	for _, e := range plan.entries {
		if err := ctx.Err(); err != nil {
			return err
		}
		relative, err := filepath.Rel(rootPath, e.target.Dir)
		if err != nil || !strings.HasPrefix(relative, "sources"+string(os.PathSeparator)) || strings.HasPrefix(relative, "..") {
			return ErrMigrationPath
		}
		dst := filepath.Join(stage, relative)
		if err = os.MkdirAll(dst, 0700); err != nil {
			return ErrMigrationCommit
		}
		if err = identity.WriteMigrationStageRecord(dst, e.newRecord, e.target); err != nil {
			return err
		}
	}
	if err = syncMigrationDirectories(stage); err != nil {
		return ErrMigrationCommit
	}
	if err = syncRoot(root); err != nil {
		return ErrMigrationCommit
	}
	if err := ctx.Err(); err != nil {
		return err
	}
	// No blind overwrite fallback: the complete sources subtree is the only
	// public commit, and a prior destination causes an atomic rejection.
	if err = publish(root, filepath.Join(filepath.Base(stage), "sources")); err != nil {
		return ErrMigrationCommit
	}
	committed = true
	if err = syncRoot(root); err != nil {
		return ErrMigrationDurability
	}
	if err = os.Remove(stage); err != nil {
		return ErrMigrationDurability
	}
	if err = syncRoot(root); err != nil {
		return ErrMigrationDurability
	}
	return nil
}

// Sync all target ancestors, including already-existing directory entries:
// a previously interrupted import may have created a parent without making
// it durable. Capture the complete bounded path before MkdirAll and sync
// deepest-to-root before publication.
func migrationParentPaths(root string) ([]string, error) {
	var paths []string
	for p := filepath.Dir(root); ; p = filepath.Dir(p) {
		if len(paths) >= 64 {
			return nil, ErrMigrationPath
		}
		_, err := os.Lstat(p)
		if err != nil && !errors.Is(err, os.ErrNotExist) {
			return nil, ErrMigrationPath
		}
		paths = append(paths, p)
		if p == "/" {
			break
		}
	}
	return paths, nil
}
func syncMigrationParentPaths(paths []string) error {
	for _, p := range paths {
		f, err := os.Open(p)
		if err != nil {
			return err
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if syncErr != nil || closeErr != nil {
			return ErrMigrationCommit
		}
	}
	return nil
}

func syncMigrationDirectories(stage string) error {
	var dirs []string
	err := filepath.WalkDir(stage, func(path string, d os.DirEntry, err error) error {
		if err != nil {
			return err
		}
		if d.Type()&os.ModeSymlink != 0 {
			return ErrMigrationPath
		}
		if d.IsDir() {
			dirs = append(dirs, path)
		} else if !d.Type().IsRegular() {
			return ErrMigrationPath
		}
		return nil
	})
	if err != nil {
		return err
	}
	for i := len(dirs) - 1; i >= 0; i-- {
		f, err := os.Open(dirs[i])
		if err != nil {
			return err
		}
		syncErr := f.Sync()
		closeErr := f.Close()
		if syncErr != nil || closeErr != nil {
			return io.ErrUnexpectedEOF
		}
	}
	return nil
}
