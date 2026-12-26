//go:build !linux

package config

import "os"

const migrationPublishSupported = false

func publishMigrationTree(_ *os.File, _ string) error { return ErrMigrationCommit }
