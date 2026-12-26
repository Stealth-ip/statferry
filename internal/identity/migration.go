package identity

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"syscall"

	"statferry/internal/profile"
)

// MigrationSpec describes the exact existing or new projection binding.
// It contains no adoption credential. Directories must be validated and
// held disjoint by the offline migration planner.
type MigrationSpec struct {
	Dir, InformURL, Model, ExplicitMAC string
	Binding                            Binding
}

var ErrMigration = errors.New("identity migration record, binding or private state path is incompatible")

func migrationPrivateFile(path string) error {
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || !ownedByProcess(info) || info.Mode().Perm()&0o077 != 0 {
		return ErrMigration
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		return ErrMigration
	}
	return nil
}

func inspectMigrationDirectory(dir string) error {
	info, err := os.Lstat(dir)
	if err != nil || !info.IsDir() || !ownedByProcess(info) || info.Mode().Perm()&0o022 != 0 {
		return ErrMigration
	}
	return nil
}

// InspectMigrationSource is read-only and does not acquire or create a
// lock. It cannot prove that an old process is stopped. Returned record
// contains a private controller credential and must never be formatted.
func InspectMigrationSource(spec MigrationSpec) (Record, error) {
	if err := inspectMigrationDirectory(spec.Dir); err != nil {
		return Record{}, err
	}
	if spec.Model != profile.Flex25G8PoE && spec.Model != profile.Switch48G2 {
		return Record{}, ErrMigration
	}
	if spec.Binding == (Binding{}) {
		if spec.Model != profile.Flex25G8PoE || spec.ExplicitMAC != "" && !ValidCompanionMAC(spec.ExplicitMAC) {
			return Record{}, ErrMigration
		}
	} else if err := validateProjectionRequest(spec.Model, spec.ExplicitMAC, spec.Binding); err != nil {
		return Record{}, ErrMigration
	}
	if err := migrationPrivateFile(filepath.Join(spec.Dir, recordName)); err != nil {
		return Record{}, err
	}
	if err := migrationPrivateFile(filepath.Join(spec.Dir, lockName)); err != nil {
		return Record{}, err
	}
	r, err := readRecord(filepath.Join(spec.Dir, recordName), spec.ExplicitMAC != "")
	if err != nil {
		return Record{}, ErrMigration
	}
	if err = matchRecord(r, spec.InformURL, spec.Model, spec.ExplicitMAC, spec.Binding); err != nil {
		return Record{}, ErrMigration
	}
	return r, nil
}

// MigrationLock holds the original existing lock without creating, writing,
// replacing or deleting any old identity or lock file.
type MigrationLock struct {
	file    *os.File
	dirInfo os.FileInfo
}

func (l *MigrationLock) Close() error {
	if l == nil || l.file == nil {
		return nil
	}
	err := l.file.Close()
	l.file = nil
	return err
}

func LockMigrationSource(spec MigrationSpec, expected Record) (*MigrationLock, error) {
	if err := inspectMigrationDirectory(spec.Dir); err != nil {
		return nil, err
	}
	dirInfo, err := os.Lstat(spec.Dir)
	if err != nil {
		return nil, ErrMigration
	}
	path := filepath.Join(spec.Dir, lockName)
	if err := migrationPrivateFile(path); err != nil {
		return nil, err
	}
	f, err := openPrivate(path, syscall.O_RDWR) // never O_CREAT
	if err != nil {
		return nil, ErrMigration
	}
	info, err := f.Stat()
	if err != nil {
		f.Close()
		return nil, ErrMigration
	}
	stat, ok := info.Sys().(*syscall.Stat_t)
	if !ok || stat.Nlink != 1 {
		f.Close()
		return nil, ErrMigration
	}
	if err = syscall.Flock(int(f.Fd()), syscall.LOCK_EX|syscall.LOCK_NB); err != nil {
		f.Close()
		if errors.Is(err, syscall.EWOULDBLOCK) || errors.Is(err, syscall.EAGAIN) {
			return nil, ErrInUse
		}
		return nil, ErrMigration
	}
	lock := &MigrationLock{file: f, dirInfo: dirInfo}
	if err = lock.Verify(spec, expected); err != nil {
		f.Close()
		return nil, err
	}
	return lock, nil
}

// Verify revalidates the exact original lock inode, directory and record
// while the existing lock remains held; no replacement path is accepted.
func (l *MigrationLock) Verify(spec MigrationSpec, expected Record) error {
	if l == nil || l.file == nil || l.dirInfo == nil {
		return ErrMigration
	}
	info, err := os.Lstat(spec.Dir)
	if err != nil || !os.SameFile(info, l.dirInfo) {
		return ErrMigration
	}
	locked, err := l.file.Stat()
	if err != nil {
		return ErrMigration
	}
	pathInfo, err := os.Lstat(filepath.Join(spec.Dir, lockName))
	if err != nil || !os.SameFile(locked, pathInfo) {
		return ErrMigration
	}
	current, err := InspectMigrationSource(spec)
	if err != nil || current != expected {
		return ErrMigration
	}
	return nil
}

// RebindMigrationRecord is pure. It preserves the complete identity and
// adopted Session, changing only the version and explicit destination
// binding. No random replacement identity is generated.
func RebindMigrationRecord(old Record, target MigrationSpec) (Record, error) {
	if old.Model != target.Model || old.InformURL != target.InformURL || target.Binding == (Binding{}) ||
		target.Model != profile.Flex25G8PoE && target.Model != profile.Switch48G2 {
		return Record{}, ErrMigration
	}
	if err := validateProjectionRequest(target.Model, target.ExplicitMAC, target.Binding); err != nil {
		return Record{}, ErrMigration
	}
	next := old
	next.Version = projectionVersion
	next.Binding = target.Binding
	if !next.valid(target.ExplicitMAC != "") || matchRecord(next, target.InformURL, target.Model, target.ExplicitMAC, target.Binding) != nil {
		return Record{}, ErrMigration
	}
	return next, nil
}

// WriteMigrationStageRecord writes only a fresh private staging directory.
// The enclosing import transaction fsyncs directories and publishes the
// complete tree atomically; no record is visible at its final path here.
func WriteMigrationStageRecord(dir string, record Record, spec MigrationSpec) error {
	if err := inspectMigrationDirectory(dir); err != nil {
		return err
	}
	if !record.valid(spec.ExplicitMAC != "") || matchRecord(record, spec.InformURL, spec.Model, spec.ExplicitMAC, spec.Binding) != nil {
		return ErrMigration
	}
	f, err := os.OpenFile(filepath.Join(dir, recordName), os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return ErrMigration
	}
	writeErr := json.NewEncoder(f).Encode(record)
	syncErr := f.Sync()
	closeErr := f.Close()
	if writeErr != nil || syncErr != nil || closeErr != nil {
		return ErrMigration
	}
	return nil
}
