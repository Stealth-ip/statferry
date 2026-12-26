//go:build linux

package config

import (
	"golang.org/x/sys/unix"
	"os"
)

const migrationPublishSupported = true

// Linux no-replace directory rename is atomic on a supporting filesystem.
// Never substitute ordinary rename (which could replace an existing tree).
func publishMigrationTree(root *os.File, oldRelative string) error {
	fd := int(root.Fd())
	return unix.Renameat2(fd, oldRelative, fd, "sources", unix.RENAME_NOREPLACE)
}
