package proxmox

import (
	"context"
	"encoding/json"
	"net/url"
	"strconv"
	"time"
)

// NodeAggregate is the native PVE node-wide sum of physical-interface byte
// counters (not the traffic of one bridge, NIC, guest, or switch port).
type NodeAggregate struct {
	RXBytes, TXBytes, UptimeSeconds uint64
	At                              time.Time
}

const nodeAggregateMaxAge = 40 * time.Second
const maxExactCounter = (1 << 53) - 1 // also exactly representable in UniFi's JSON numbers

func (s *NodeAggregate) Fresh(now time.Time) bool {
	return s != nil && !s.At.IsZero() && !s.At.After(now) && now.Sub(s.At) <= nodeAggregateMaxAge &&
		s.RXBytes <= maxExactCounter && s.TXBytes <= maxExactCounter && s.UptimeSeconds <= maxExactCounter
}

// ObserveNodeAggregate is optional after the compact poll has positively
// established the exact node and its authorization. It never asks for
// cluster-wide fan-out or history, and a denial does not affect inventory.
func (a *Adapter) ObserveNodeAggregate(ctx context.Context, inv *Inventory) {
	if inv == nil || inv.Node != a.settings.Node || inv.SourceID != a.sourceID || inv.NodeUptimeSeconds == nil || inv.ObservedAt.IsZero() {
		return
	}
	inv.NodeAggregate = nil
	ctx, cancel := context.WithTimeout(ctx, min(3*time.Second, a.timeout))
	defer cancel()
	query := url.Values{"node-list": {a.settings.Node}, "history": {"0"}, "start-time": {strconv.FormatInt(time.Now().Add(-nodeAggregateMaxAge).Unix(), 10)}}.Encode()
	// Strict envelope and nested JSON validation; the endpoint's native
	// response is {data:{data:[...]}}. Its other metrics are discarded.
	strict := *a
	strict.strictDiscovery = true
	var raw json.RawMessage
	if strict.getQuery(ctx, "/cluster/metrics/export", query, &raw) != nil {
		return
	}
	now := time.Now()
	sample := parseNodeAggregate(raw, inv.Node, now)
	if sample == nil || !sameAggregateBoot(sample, inv) {
		return
	}
	inv.NodeAggregate = sample
}

// Compare node status uptime with the cache sample, allowing small rounding
// and request/pvestatd collection delays, but not an evident reboot.
func sameAggregateBoot(s *NodeAggregate, inv *Inventory) bool {
	if inv.NodeUptimeSeconds == nil || inv.NodeStatusStartedAt.IsZero() || inv.NodeStatusObservedAt.Before(inv.NodeStatusStartedAt) {
		return false
	}
	start := inv.NodeStatusStartedAt.Sub(s.At).Seconds()
	end := inv.NodeStatusObservedAt.Sub(s.At).Seconds()
	delta := float64(*inv.NodeUptimeSeconds) - float64(s.UptimeSeconds)
	return delta >= start-4 && delta <= end+4
}

func parseNodeAggregate(raw []byte, node string, now time.Time) *NodeAggregate {
	var data struct{ Data []map[string]json.RawMessage }
	if !distinctJSON(raw) || json.Unmarshal(raw, &data) != nil || len(data.Data) > 8192 {
		return nil
	}
	var s NodeAggregate
	seen := map[string]bool{}
	for _, row := range data.Data {
		var id, metric, kind string
		if json.Unmarshal(row["id"], &id) != nil {
			return nil
		}
		if id != "node/"+node {
			continue
		}
		if json.Unmarshal(row["metric"], &metric) != nil {
			return nil
		}
		if metric != "net_in" && metric != "net_out" && metric != "uptime" {
			continue
		}
		if seen[metric] || json.Unmarshal(row["type"], &kind) != nil ||
			(metric == "uptime" && kind != "gauge") || (metric != "uptime" && kind != "derive") {
			return nil
		}
		var stamp *int64
		var value *uint64
		if json.Unmarshal(row["timestamp"], &stamp) != nil || stamp == nil || *stamp <= 0 ||
			json.Unmarshal(row["value"], &value) != nil || value == nil || *value > maxExactCounter {
			return nil
		}
		at := time.Unix(*stamp, 0)
		if !s.At.IsZero() && !s.At.Equal(at) {
			return nil
		}
		s.At = at
		seen[metric] = true
		switch metric {
		case "net_in":
			s.RXBytes = *value
		case "net_out":
			s.TXBytes = *value
		case "uptime":
			s.UptimeSeconds = *value
		}
	}
	if len(seen) != 3 || !s.Fresh(now) {
		return nil
	}
	return &s
}
