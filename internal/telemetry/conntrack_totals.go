package telemetry

import (
	"math"
	"time"
)

// ConntrackTotal contains only a bounded current binding and process-local
// cumulative observed adjacent-sample bytes. This is not all routed traffic.
type ConntrackTotal struct {
	Binding          ConntrackBinding
	Upload, Download uint64
}
type ConntrackTotals struct {
	tracker    *ConntrackTracker
	scope      ConntrackScope
	at         time.Time
	uptime     time.Duration
	epoch      uint64
	cumulative map[ConntrackBinding]ConntrackTotal
}

func NewConntrackTotals(maxGap time.Duration) *ConntrackTotals {
	return &ConntrackTotals{tracker: NewConntrackTracker(maxGap)}
}

// Gap invalidates adjacency but retains already observed totals until a new
// verified complete sample establishes which exact bindings still exist.
func (t *ConntrackTotals) Gap() { t.tracker.Reset() }
func (t *ConntrackTotals) reset() {
	t.tracker.Reset()
	t.cumulative = nil
	t.at = time.Time{}
	t.uptime = 0
	t.scope = ConntrackScope{}
}
func (t *ConntrackTotals) Observe(sample ConntrackSample, epoch uint64) []ConntrackTotal {
	if epoch == 0 {
		t.Gap()
		return nil
	}
	_, _, valid := validConntrackSample(sample)
	if !valid || !t.at.IsZero() && !sample.At.After(t.at) {
		t.Gap()
		return nil
	}
	if t.epoch != epoch || t.scope != sample.Scope || (!t.at.IsZero() && !conntrackUptimeComparable(t.uptime, sample.Uptime, sample.At.Sub(t.at))) {
		t.reset()
	}
	t.epoch, t.scope, t.at, t.uptime = epoch, sample.Scope, sample.At, sample.Uptime
	delta := t.tracker.Observe(sample)
	next := make(map[ConntrackBinding]ConntrackTotal, len(sample.Bindings))
	for _, b := range sample.Bindings {
		if previous, ok := t.cumulative[b]; ok {
			next[b] = previous
		}
	}
	var rows []ConntrackTotal
	for _, d := range delta {
		total := next[d.Binding]
		if d.Upload > math.MaxUint64-total.Upload || d.Download > math.MaxUint64-total.Download {
			// Never roll a cumulative counter silently. Rebaseline this binding.
			delete(next, d.Binding)
			continue
		}
		total.Binding = d.Binding
		total.Upload += d.Upload
		total.Download += d.Download
		next[d.Binding] = total
		rows = append(rows, total)
	}
	t.cumulative = next
	return rows
}
