package main

import (
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/source"
)

// The legacy entry point selects RouterOS explicitly and preserves the
// adapter's validation errors, without making a connection at construction.
func TestLegacyRouterOSSource(t *testing.T) {
	dir, fixture := configFixture(t)
	settings, err := config.Load(writeFixture(t, dir, "config.yaml", []byte(fixture)))
	if err != nil {
		t.Fatal(err)
	}
	collector, err := openRouterOS(settings.RouterOS, settings.Polling, nil, nil)
	if err != nil {
		t.Fatal(err)
	}
	defer collector.Close()
	if collector.Kind() != source.RouterOS {
		t.Fatal("legacy configuration did not select RouterOS")
	}
	settings.Polling.Timeout = time.Millisecond
	if collector, err := openRouterOS(settings.RouterOS, settings.Polling, nil, nil); collector != nil || err == nil || err.Error() != "invalid RouterOS polling interval or timeout" {
		t.Fatal("legacy constructor validation changed")
	}
}
