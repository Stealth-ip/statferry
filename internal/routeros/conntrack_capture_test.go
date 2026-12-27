package routeros

import (
	"statferry/internal/telemetry"
	"testing"
	"time"
)

func TestConntrackCaptureRequiresCurrentExactInputAndOneShotProof(t *testing.T) {
	input := observedInput()
	input.at = time.Now()
	snapshot := telemetry.Snapshot{ObservedAt: input.at, Freshness: telemetry.Fresh, LANAssociation: input.scope.LAN}
	c := &Collector{observedConntrack: &conntrackCapture{}}
	capture := c.observedConntrack
	capture.capture(input)
	if _, err := c.SampleObservedConntrack(t.Context(), snapshot, func() bool { return false }); err == nil {
		t.Fatal("unverified sample accepted")
	}
	called := false
	if _, err := c.SampleObservedConntrack(t.Context(), snapshot, func() bool { called = true; return true }); err == nil || called {
		t.Fatal("consumed candidate reused")
	}
	capture.capture(input)
	changed := snapshot
	changed.ObservedAt = changed.ObservedAt.Add(time.Second)
	if _, _, ok := capture.consume(changed); ok {
		t.Fatal("source generation mismatch accepted")
	}
	capture.capture(input)
	changed = snapshot
	changed.LANAssociation.Bridge = "different"
	if _, _, ok := capture.consume(changed); ok {
		t.Fatal("source bridge mismatch accepted")
	}
	capture.capture(input)
	_, epoch, ok := capture.consume(snapshot)
	if !ok || !capture.current(epoch) {
		t.Fatal("exact current input rejected")
	}
	capture.invalidate()
	if capture.current(epoch) {
		t.Fatal("new poll retained old capture epoch")
	}
}
func TestConntrackCaptureAbsentByDefault(t *testing.T) {
	c := &Collector{}
	if err := c.EnableObservedConntrackCapture(); err == nil {
		t.Fatal("generic collector activated accounting")
	}
	if _, err := c.SampleObservedConntrack(t.Context(), telemetry.Snapshot{}, func() bool { t.Fatal("disabled source requested proof"); return true }); err == nil {
		t.Fatal("disabled source sampled")
	}
}
