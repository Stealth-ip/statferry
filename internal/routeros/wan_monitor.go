package routeros

import (
	"math"
	"net/netip"
	"slices"
	"strconv"
	"time"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

type wanMonitor struct {
	wan             string
	probes          map[probeKey]*probeHistory
	respondingSince time.Time
	lastPoll        time.Time
}

type probeKey struct {
	id   string
	host netip.Addr
}

type probeHistory struct {
	target      netip.Addr
	previous    probeRead
	completions []probeRead
	latest      telemetry.WANMonitorObservation
	interval    time.Duration
}

type probeRead struct {
	at                time.Time
	completed, failed uint64
	rtt               time.Duration
	up                bool
}

// ObserveWANMonitor enables read-only collection for the validated single-WAN profile.
func (c *Collector) ObserveWANMonitor(wan string) {
	c.wanMonitor = &wanMonitor{wan: wan}
}

func (m *probeHistory) reset() {
	m.previous = probeRead{}
	m.completions = nil
	m.latest = telemetry.WANMonitorObservation{}
}

func (m *wanMonitor) poll(s session, interfaces []telemetry.Interface, maxGap time.Duration, checkWAN bool, active []activeRoute) (telemetry.WANMonitorMeasurements, []activeRoute) {
	probes := m.configuredProbes(s)
	rows := make(map[probeKey]probeRead)
	if len(probes) != 0 && writeSentence(s.conn, "/tool/netwatch/print", "=stats=", "?type=icmp",
		"=.proplist=.id,type,host,status,disabled,done-tests,failed-tests,rtt-avg,response-count") == nil {
		byID := make(map[string]probeKey, len(probes))
		for key := range probes {
			byID[key.id] = key
		}
		now := time.Now()
		err := s.readRows(func(row map[string]string) {
			configured, selected := byID[row[".id"]]
			if !selected {
				return
			}
			if key, ok := probeIdentity(row); ok && key == configured {
				if read, ok := parseProbe(row, now); ok {
					rows[key] = read
				}
			}
		})
		if err != nil {
			rows = nil
		}
	}
	if active == nil && (len(rows) != 0 || checkWAN) {
		active = s.activeRoutes()
	}
	var routes []wanRoute
	if len(rows) != 0 {
		routes = make([]wanRoute, 0, len(active))
		for _, route := range active {
			routes = append(routes, wanRoute{route.prefix, routeInterface(route.immediateGateway) == m.wan})
		}
	}
	linkUp := slices.ContainsFunc(interfaces, func(iface telemetry.Interface) bool {
		return iface.Name == m.wan && iface.LinkState == telemetry.LinkUp
	})
	return m.observeRows(probes, rows, routes, linkUp, maxGap), active
}

func (m *wanMonitor) observeRows(probes map[probeKey]time.Duration, rows map[probeKey]probeRead, routes []wanRoute, linkUp bool, maxGap time.Duration) telemetry.WANMonitorMeasurements {
	targets := make(map[netip.Addr]int)
	for key := range probes {
		targets[key.host]++
	}
	histories := make(map[probeKey]*probeHistory)
	var result telemetry.WANMonitorMeasurements
	eligible, down := 0, 0
	var pollAt, latestPass time.Time
	for key, interval := range probes {
		if !linkUp || !routesThroughWAN(routes, key.host) {
			continue
		}
		eligible++
		read, ok := rows[key]
		if read.at.After(pollAt) {
			pollAt = read.at
		}
		if !ok || targets[key.host] != 1 || interval <= 0 {
			continue
		}
		history := m.probes[key]
		if history == nil || history.interval != interval {
			history = &probeHistory{target: key.host, interval: interval}
		}
		histories[key] = history
		observation := history.observe(read, maxGap)
		if observation.RTT > 0 {
			completedAt := observation.ValidUntil.Add(-interval - maxGap)
			if completedAt.After(latestPass) {
				latestPass = completedAt
			}
			if observation.ValidUntil.After(result.RespondingUntil) {
				result.RespondingUntil = observation.ValidUntil
			}
		}
		if observation.Down && observation.Completed >= 3 && observation.Window >= time.Second {
			down++
		}
		if observation.RTT > 0 || observation.Completed >= 3 {
			result.Targets = append(result.Targets, observation)
		}
	}
	m.probes = histories
	if latestPass.IsZero() {
		m.respondingSince = time.Time{}
	} else {
		if m.respondingSince.IsZero() || pollAt.Sub(m.lastPoll) > maxGap {
			m.respondingSince = latestPass
		}
		// Completion timestamps are poll boundaries. Subtract the detection
		// allowance from the observed span of fresh passing completions.
		result.ObservedUptime = max(0, latestPass.Sub(m.respondingSince)-maxGap)
	}
	m.lastPoll = pollAt
	result.AllDown = eligible != 0 && down == eligible
	slices.SortFunc(result.Targets, func(a, b telemetry.WANMonitorObservation) int {
		return a.Target.Compare(b.Target)
	})
	return result
}

func probeIdentity(row map[string]string) (probeKey, bool) {
	host, err := netip.ParseAddr(row["host"])
	disabled := row["disabled"]
	return probeKey{row[".id"], host}, err == nil && config.UsableWANMonitorTarget(host) &&
		row[".id"] != "" && row["type"] == "icmp" &&
		(disabled == "" || disabled == "false" || disabled == "no")
}

func parseProbe(row map[string]string, now time.Time) (probeRead, bool) {
	done, a := strconv.ParseUint(row["done-tests"], 10, 64)
	failed, b := strconv.ParseUint(row["failed-tests"], 10, 64)
	up := row["status"] == "up"
	if (!up && row["status"] != "down") || a != nil || b != nil || done == 0 || failed > done {
		return probeRead{}, false
	}
	result := probeRead{at: now, completed: done, failed: failed, up: up}
	rtt, e := time.ParseDuration(row["rtt-avg"])
	responses, f := strconv.ParseUint(row["response-count"], 10, 64)
	if up && e == nil && f == nil && responses > 0 && rtt > 0 {
		result.rtt = rtt
	}
	return result, true
}

func (m *probeHistory) observe(read probeRead, maxGap time.Duration) telemetry.WANMonitorObservation {
	old := m.previous
	if old.at.IsZero() || !read.at.After(old.at) || read.at.Sub(old.at) > maxGap ||
		read.completed < old.completed || read.failed < old.failed ||
		read.failed-old.failed > read.completed-old.completed {
		m.reset()
		m.previous = read
		return m.latest
	}
	m.previous = read
	if read.completed == old.completed {
		if read.up != old.up || !read.at.Before(m.latest.ValidUntil) {
			m.latest = telemetry.WANMonitorObservation{}
		}
		if read.rtt <= 0 {
			m.latest.RTT = 0
		}
		return m.latest
	}
	freshness := m.interval + maxGap
	if n := len(m.completions); n != 0 && read.at.Sub(m.completions[n-1].at) > freshness {
		m.completions = nil
	}
	// Keep enough time for three completions even at longer configured
	// intervals. Counter deltas also cover multiple tests between polls.
	window := max(5*time.Minute, 4*freshness)
	m.completions = slices.DeleteFunc(m.completions, func(p probeRead) bool { return read.at.Sub(p.at) > window })
	m.completions = append(m.completions, read)
	m.latest = telemetry.WANMonitorObservation{
		Target: m.target, RTT: read.rtt, ValidUntil: read.at.Add(freshness),
		Down: !read.up && read.failed > old.failed,
	}
	first := m.completions[0]
	if read.completed-first.completed >= 3 {
		m.latest.Window = read.at.Sub(first.at)
		m.latest.Completed = read.completed - first.completed
		m.latest.Failed = read.failed - first.failed
	}
	return m.latest
}

func (m *wanMonitor) configuredProbes(s session) map[probeKey]time.Duration {
	probes := make(map[probeKey]time.Duration)
	if writeSentence(s.conn, "/tool/netwatch/print", "?type=icmp",
		"=.proplist=.id,host,type,interval,disabled") != nil {
		return nil
	}
	err := s.readRows(func(row map[string]string) {
		key, valid := probeIdentity(row)
		if !valid {
			return
		}
		interval, ok := parseRouterDuration(row["interval"])
		if !ok {
			interval, _ = time.ParseDuration(row["interval"])
		}
		if interval <= 0 || interval > time.Duration(math.MaxInt64)/8 {
			interval = 0
		}
		probes[key] = interval
	})
	if err != nil {
		return nil
	}
	return probes
}

type wanRoute struct {
	prefix netip.Prefix
	mapped bool
}

type activeRoute struct {
	prefix           netip.Prefix
	immediateGateway string
}

func (s session) activeRoutes() []activeRoute {
	if writeSentence(s.conn, "/ip/route/print", "?active=true", "?routing-table=main",
		"=.proplist=dst-address,active,routing-table,immediate-gw") != nil {
		return nil
	}
	routes := make([]activeRoute, 0)
	err := s.readRows(func(row map[string]string) {
		prefix, err := netip.ParsePrefix(row["dst-address"])
		if err == nil && prefix.Addr().Is4() && row["active"] == "true" && row["routing-table"] == "main" {
			routes = append(routes, activeRoute{prefix, row["immediate-gw"]})
		}
	})
	if err != nil {
		return nil
	}
	return routes
}

func routesThroughWAN(routes []wanRoute, target netip.Addr) bool {
	best, count := -1, 0
	var mapped bool
	for _, route := range routes {
		bits := route.prefix.Bits()
		if bits < best || !route.prefix.Contains(target) {
			continue
		}
		if bits > best {
			best, count, mapped = bits, 0, route.mapped
		}
		count++
	}
	return count == 1 && mapped
}
