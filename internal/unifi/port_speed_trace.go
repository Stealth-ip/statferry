package unifi

import (
	"encoding/json"
	"log/slog"
	"time"

	"statferry/internal/telemetry"
)

type portSpeedTrace struct {
	logger    *slog.Logger
	until     time.Time
	remaining int
}

type tracedPortSpeed struct {
	Slot         int     `json:"slot"`
	Channel      string  `json:"channel"`
	SpeedPresent bool    `json:"speed_present"`
	Media        string  `json:"media,omitempty"`
	SpeedMbps    *uint32 `json:"speed_mbps,omitempty"`
}

// EnablePortSpeedTrace logs only allowlisted metadata for up to two minutes
// and 24 adopted measured informs per client. Call it before Run.
func (c *Client) EnablePortSpeedTrace(logger *slog.Logger) {
	c.portSpeedTrace = &portSpeedTrace{logger: logger, until: time.Now().Add(2 * time.Minute), remaining: 24}
}

func (t *portSpeedTrace) active(now time.Time) bool {
	return t != nil && t.remaining > 0 && now.Before(t.until)
}

func (c *Client) tracePortSpeeds(now time.Time, sample telemetry.Snapshot, payload []byte, companion bool) {
	trace := c.portSpeedTrace
	trace.remaining--

	// Read only the generated port table. Never log payload bytes or parser errors.
	var message struct {
		Ports []struct {
			Slot  int     `json:"port_idx"`
			Speed *uint32 `json:"speed"`
			Media string  `json:"media"`
		} `json:"port_table"`
		WAN []struct {
			Name string  `json:"name"`
			IP   string  `json:"ip"`
			RX   *uint64 `json:"rx_bytes"`
			TX   *uint64 `json:"tx_bytes"`
		} `json:"if_table"`
		SLA map[string]json.RawMessage `json:"uptime_stats"`
	}
	if json.Unmarshal(payload, &message) != nil {
		return
	}
	channels := make(map[int]string)
	if companion {
		for _, port := range c.lanPorts {
			channels[port.Slot] = "companion"
		}
	} else {
		for _, port := range c.ports {
			channels[port.Slot] = "gateway-lan"
			if port.Role == "wan" {
				channels[port.Slot] = "wan"
			}
		}
	}
	ports := make([]tracedPortSpeed, 0, len(channels))
	for _, row := range message.Ports {
		if channel := channels[row.Slot]; channel != "" {
			media := ""
			if channel == "wan" && row.Media == "SFP+" {
				media = row.Media
			}
			ports = append(ports, tracedPortSpeed{
				Slot: row.Slot, Channel: channel, SpeedPresent: row.Speed != nil, SpeedMbps: row.Speed, Media: media,
			})
		}
	}
	freshness := "missing"
	switch sample.Freshness {
	case telemetry.Fresh:
		freshness = "fresh"
	case telemetry.Stale:
		freshness = "stale"
	}
	var age any
	if !sample.ObservedAt.IsZero() {
		age = max(0, now.Sub(sample.ObservedAt).Milliseconds())
	}
	wan1, wanIPv4, wanCounters := false, false, false
	for _, row := range message.WAN {
		if row.Name == "eth4" {
			wan1, wanIPv4 = true, row.IP != ""
			wanCounters = row.RX != nil && row.TX != nil
		}
	}
	trace.logger.Info("inform port speeds", "source_freshness", freshness, "source_age_ms", age, "ports", ports,
		"wan1", wan1, "wan_count", len(message.WAN), "wan_ipv4", wanIPv4, "wan_counters", wanCounters, "wan_sla", len(message.SLA["WAN"]) != 0)
}
