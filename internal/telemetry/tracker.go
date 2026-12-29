package telemetry

import (
	"errors"
	"slices"
	"time"
)

type Freshness uint8

const (
	Missing Freshness = iota
	Fresh
	Stale
)

// InterfaceStats holds the observed counters and, when HasRates is true,
// rates in bytes per second over the last two consecutive polls.
type InterfaceStats struct {
	Interface
	RXBytesPerSecond float64
	TXBytesPerSecond float64
	HasRates         bool
}

// Snapshot is a view of the last accepted sample at the requested time.
// Measurements are available only while the snapshot is fresh.
type Snapshot struct {
	ObservedAt                   time.Time
	Freshness                    Freshness
	Resources                    *Resources
	DeviceTemperatureC           *float64
	PoEBudgetWatts               *uint32
	WANMonitor                   WANMonitorMeasurements
	WiredClients                 []WiredClient
	ConfiguredAccountingBindings []ConntrackBinding `json:"-"`
	LLDPNeighbors                []LLDPNeighbor
	interfaces                   map[string]InterfaceStats
	LANAssociation               LANAssociation
	CompanionLAN                 *[8]string
}

// Interface returns the counters and any usable rates for the named source.
func (s Snapshot) Interface(name string) (InterfaceStats, bool) {
	stats, ok := s.interfaces[name]
	return stats, ok
}

// Tracker computes rates and freshness for polls of one router. The caller
// owns the tracker and serializes calls to it.
type Tracker struct {
	maxAge       time.Duration
	latest       Snapshot
	lastObserved time.Time
	lastUptime   time.Duration
	hasUptime    bool
}

// NewTracker sets the maximum age of a sample and gap between rate baselines.
func NewTracker(maxAge time.Duration) (*Tracker, error) {
	if maxAge <= 0 {
		return nil, errors.New("telemetry maximum age must be positive")
	}
	return &Tracker{maxAge: maxAge}, nil
}

// Reset clears the latest observation and its baselines. Call it when the
// router or configured accounting sources change.
func (t *Tracker) Reset() {
	*t = Tracker{maxAge: t.maxAge}
}

// Observe replaces the latest snapshot. A missed or non-increasing poll
// invalidates the baseline. A duplicate source makes that source ambiguous
// for this poll and leaves other sources usable.
func (t *Tracker) Observe(sample Sample) {
	previous := t.latest
	if sample.ObservedAt.IsZero() || !sample.ObservedAt.After(t.lastObserved) {
		t.latest = Snapshot{}
		return
	}
	t.lastObserved = sample.ObservedAt
	current := Snapshot{
		ObservedAt:                   sample.ObservedAt,
		Freshness:                    Fresh,
		WiredClients:                 slices.Clone(sample.WiredClients),
		ConfiguredAccountingBindings: slices.Clone(sample.ConfiguredAccountingBindings),
		LLDPNeighbors:                slices.Clone(sample.LLDPNeighbors),
		WANMonitor:                   sample.WANMonitor,
		interfaces:                   make(map[string]InterfaceStats, len(sample.Interfaces)),
	}
	if sample.DeviceTemperatureC != nil {
		temperature := *sample.DeviceTemperatureC
		current.DeviceTemperatureC = &temperature
	}
	if sample.PoEBudgetWatts != nil {
		watts := *sample.PoEBudgetWatts
		current.PoEBudgetWatts = &watts
	}
	if sample.LANAssociation.Valid() {
		current.LANAssociation = sample.LANAssociation
	}
	if sample.CompanionLAN != nil {
		ports := *sample.CompanionLAN
		current.CompanionLAN = &ports
	}
	elapsed := sample.ObservedAt.Sub(previous.ObservedAt)
	compare := !previous.ObservedAt.IsZero() && elapsed <= t.maxAge
	if sample.Resources != nil && sample.Resources.valid() {
		resources := *sample.Resources
		current.Resources = &resources
		if t.hasUptime && resources.Uptime < t.lastUptime {
			compare = false
		}
		t.lastUptime, t.hasUptime = resources.Uptime, true
	}
	seen := make(map[string]bool, len(sample.Interfaces))
	for _, counters := range sample.Interfaces {
		name := counters.Name
		if name == "" {
			continue
		}
		if seen[name] {
			delete(current.interfaces, name)
			continue
		}
		seen[name] = true
		stats := InterfaceStats{Interface: counters}
		old, ok := previous.Interface(name)
		if compare && ok && counters.RXBytes >= old.RXBytes && counters.TXBytes >= old.TXBytes {
			stats.RXBytesPerSecond = float64(counters.RXBytes-old.RXBytes) / elapsed.Seconds()
			stats.TXBytesPerSecond = float64(counters.TXBytes-old.TXBytes) / elapsed.Seconds()
			stats.HasRates = true
		}
		current.interfaces[name] = stats
	}
	t.latest = current
}

func (t *Tracker) Snapshot(now time.Time) Snapshot {
	latest := t.latest
	if latest.ObservedAt.IsZero() || now.Before(latest.ObservedAt) {
		return Snapshot{Freshness: Missing}
	}
	if now.Sub(latest.ObservedAt) > t.maxAge {
		return Snapshot{ObservedAt: latest.ObservedAt, Freshness: Stale}
	}
	if latest.Resources != nil {
		resources := *latest.Resources
		latest.Resources = &resources
	}
	if latest.DeviceTemperatureC != nil {
		temperature := *latest.DeviceTemperatureC
		latest.DeviceTemperatureC = &temperature
	}
	if latest.PoEBudgetWatts != nil {
		watts := *latest.PoEBudgetWatts
		latest.PoEBudgetWatts = &watts
	}
	if latest.CompanionLAN != nil {
		ports := *latest.CompanionLAN
		latest.CompanionLAN = &ports
	}
	latest.WiredClients = slices.Clone(latest.WiredClients)
	latest.ConfiguredAccountingBindings = slices.Clone(latest.ConfiguredAccountingBindings)
	latest.LLDPNeighbors = slices.Clone(latest.LLDPNeighbors)
	return latest
}
