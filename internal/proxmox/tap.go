package proxmox

import (
	"bytes"
	"context"
	"encoding/json"
	"fmt"
	"slices"
	"time"
)

// TAPSample is a measured QEMU TAP counter pair, in the virtual switch
// port's direction (not the guest's). No MAC learning or link state is implied.
// PID and uptime are optional process epoch evidence, required for rates.
type TAPSample struct {
	RXBytes, TXBytes             uint64
	RequestStartedAt, ObservedAt time.Time
	PID                          uint64
	UptimeSeconds                uint64
	HasUptime                    bool
}

// A JSON object accepting duplicate keys would make the TAP association
// ambiguous. Optional malformed telemetry is discarded, not an inventory error.
func uniqueObject(raw json.RawMessage, limit int) map[string]json.RawMessage {
	dec := json.NewDecoder(bytes.NewReader(raw))
	if token, err := dec.Token(); err != nil || token != json.Delim('{') {
		return nil
	}
	fields := make(map[string]json.RawMessage)
	for dec.More() {
		token, err := dec.Token()
		key, ok := token.(string)
		if err != nil || !ok || len(fields) >= limit {
			return nil
		}
		if _, exists := fields[key]; exists {
			return nil
		}
		var value json.RawMessage
		if dec.Decode(&value) != nil {
			return nil
		}
		fields[key] = value
	}
	if token, err := dec.Token(); err != nil || token != json.Delim('}') {
		return nil
	}
	return fields
}

func parseCounter(raw json.RawMessage) (uint64, bool) {
	var value *uint64
	if json.Unmarshal(raw, &value) != nil || value == nil {
		return 0, false
	}
	return *value, true
}

// PVE's QemuServer::vmstatus($full) assigns TAP receive to netout and
// TAP transmit to netin. A VM sends into its virtual switch port (RX)
// and receives from the port (TX). Match the entire TAP name, not a
// prefix or the VM's aggregate netin/netout. Linux TAPs need not prove
// that any particular source MAC was present on the traffic.
func attachTAPSamples(raw json.RawMessage, nics []NIC, vmid int, startedAt, observedAt time.Time) {
	fields := uniqueObject(raw, 256)
	taps := uniqueObject(fields["nics"], 256)
	if taps == nil {
		return
	}
	pid, _ := parseCounter(fields["pid"])
	uptime, validUptime := parseCounter(fields["uptime"])
	for i := range nics {
		nic := &nics[i]
		if nic.Key.Kind != QEMU || nic.Key.VMID != vmid || nic.AdministrativelyDown {
			continue
		}
		rawTap := taps[fmt.Sprintf("tap%di%d", vmid, nic.Key.Index)]
		tap := uniqueObject(rawTap, 32)
		rx, validRX := parseCounter(tap["netout"])
		tx, validTX := parseCounter(tap["netin"])
		if !validRX || !validTX {
			continue
		}
		nic.TAP = &TAPSample{
			RXBytes: rx, TXBytes: tx,
			RequestStartedAt: startedAt, ObservedAt: observedAt,
			PID: pid, UptimeSeconds: uptime, HasUptime: validUptime && uptime <= (1<<53)-1,
		}
	}
}

// A successful recheck of the same current config bounds the optional TAP
// observation by two matching configurations. It is not an atomic read:
// a denied/unavailable recheck drops optional counters, and a confirmed
// config change makes the guest uncertain until another complete poll.
type tapRevalidation struct {
	guestIndex int
	path       string
}

func sameConfiguredNICs(a, b []NIC) bool {
	return slices.EqualFunc(a, b, func(x, y NIC) bool {
		return x.Key == y.Key && x.ConfigFingerprint == y.ConfigFingerprint
	})
}
func withdrawUncertainGuest(g *Guest, current []NIC) {
	g.State = Unknown
	g.NICs = current
	for i := range g.NICs {
		g.NICs[i].TAP = nil
		g.NICs[i].lxcRuntime = nil
	}
}
func (a *Adapter) revalidateTAPConfigs(ctx context.Context, guests []Guest, plans []tapRevalidation) {
	for _, plan := range plans {
		g := &guests[plan.guestIndex]
		var raw json.RawMessage
		if ctx.Err() != nil || a.get(ctx, plan.path+"/config", true, &raw) != nil {
			for i := range g.NICs {
				g.NICs[i].TAP = nil
			}
			continue
		}
		current, template, locked, err := parseConfig(raw, a.sourceID, QEMU, g.VMID, a.settings.Bridges)
		if err != nil {
			for i := range g.NICs {
				g.NICs[i].TAP = nil
			}
			continue
		}
		if template || locked || !sameConfiguredNICs(g.NICs, current) {
			withdrawUncertainGuest(g, current)
		}
	}
}
