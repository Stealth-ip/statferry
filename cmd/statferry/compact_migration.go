package main

import (
	"context"
	"errors"
	"fmt"
	"io"
	"strings"

	"statferry/internal/config"
	"statferry/internal/identity"
)

// Repeatable old-config inputs are bounded; flag diagnostics never print
// their paths. One atomic import may cover separate legacy deployments.
type migrationPaths []string

func (p *migrationPaths) String() string { return "" }
func (p *migrationPaths) Set(value string) error {
	if len(*p) >= config.MaxMigrationConfigs || value == "" || len(value) > 4096 || strings.ContainsRune(value, 0) {
		return config.ErrMigrationScope
	}
	*p = append(*p, value)
	return nil
}

func runCompactMigration(ctx context.Context, targetPath string, oldPaths []string, apply bool, out io.Writer) int {
	settings, err := config.LoadDoctor(targetPath)
	if err != nil || settings.Compact == nil {
		fmt.Fprintln(out, "FAIL Migration requires a valid new compact -config and compatible old configs.")
		return 1
	}
	var old []config.Config
	for _, path := range oldPaths {
		cfg, err := config.LoadDoctor(path)
		if err != nil {
			fmt.Fprintln(out, "FAIL Old configuration or local state validation failed; verify existing mounts, compatible scope and identity.")
			return 1
		}
		old = append(old, cfg)
	}
	plan, err := config.PlanCompactMigration(settings.Compact, old)
	if err != nil {
		fmt.Fprintln(out, "FAIL", err.Error())
		return 1
	}
	routers, nodes := plan.Counts()
	if !apply {
		fmt.Fprintf(out, "PASS Offline migration plan: %d RouterOS switch identities, %d Proxmox node identities; compatible exact source and destination scope.\n", routers, nodes)
		fmt.Fprintln(out, "INFO No state writes, locks, network requests or controller access; this does not prove old processes are stopped. Stop all old and new deployments before explicit import.")
		return 0
	}
	if err = config.ApplyCompactMigrationContext(ctx, plan); err != nil {
		if errors.Is(err, identity.ErrInUse) {
			fmt.Fprintln(out, "FAIL An old identity lock is in use; stop the old deployment before import.")
		} else {
			fmt.Fprintln(out, "FAIL", err.Error())
		}
		return 1
	}
	fmt.Fprintf(out, "PASS Imported %d RouterOS switch identities and %d Proxmox node identities atomically. Original identity files were not modified.\n", routers, nodes)
	fmt.Fprintln(out, "INFO No source or controller connection was attempted. Run -doctor, then start only the new deployment; stop it first if rolling back.")
	return 0
}
