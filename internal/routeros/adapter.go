package routeros

import (
	"statferry/internal/config"
	"statferry/internal/source"
	"statferry/internal/telemetry"
)

var _ source.Poller[telemetry.Sample] = (*Collector)(nil)

// Kind identifies the read-only RouterOS acquisition adapter.
func (*Collector) Kind() source.Kind { return source.RouterOS }

// Registration supplies the legacy RouterOS polling capability. The concrete
// Collector keeps the existing discovery, optional readings, and legacy
// projection inputs until profile extraction removes the compatibility seam.
// The source registry itself has no knowledge of those inputs.
func Registration(router config.RouterOS, polling config.Polling, wired *config.WiredClients, speeds []string) source.Registration {
	return source.Registration{
		Kind: source.RouterOS,
		Open: func() (source.Adapter, error) {
			collector, err := NewWithPortTelemetry(router, polling, wired, speeds)
			if err != nil {
				return nil, err
			}
			return collector, nil
		},
	}
}
