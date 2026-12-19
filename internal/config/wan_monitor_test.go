package config

import (
	"testing"

	"go.yaml.in/yaml/v3"
)

func TestLegacyWANMonitorLoadsWithOrWithoutTarget(t *testing.T) {
	var m WANMonitor
	if err := yaml.Unmarshal([]byte("comment: monitor\ntarget: 192.0.2.1\n"), &m); err != nil {
		t.Fatal(err)
	}
	if err := m.validate(); err != nil {
		t.Fatal(err)
	}
	var dynamic WANMonitor
	if err := yaml.Unmarshal([]byte("comment: monitor\n"), &dynamic); err != nil {
		t.Fatal(err)
	}
	if err := dynamic.validate(); err != nil {
		t.Fatalf("dynamic profile requires a legacy target: %v", err)
	}
}
