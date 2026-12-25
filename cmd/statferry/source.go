package main

import (
	"statferry/internal/config"
	"statferry/internal/routeros"
	"statferry/internal/source"
)

// openRouterOS is the composition root for the unchanged legacy config.
// Every acquisition path selects the explicit built-in source. The current
// gateway/Flex projection and read-only diagnostics still need the concrete
// RouterOS capabilities, so that compatibility seam stays here. A new source
// uses its own typed registration and capability rather than a RouterOS
// Collector or a legacy telemetry.Sample.
func openRouterOS(router config.RouterOS, polling config.Polling, wired *config.WiredClients, speeds []string) (*routeros.Collector, error) {
	registry, err := source.New(routeros.Registration(router, polling, wired, speeds))
	if err != nil {
		return nil, err
	}
	adapter, err := registry.Open(source.RouterOS)
	if err != nil {
		return nil, err
	}
	collector, ok := adapter.(*routeros.Collector)
	if !ok {
		adapter.Close()
		return nil, source.ErrInvalidAdapter
	}
	return collector, nil
}
