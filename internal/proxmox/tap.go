package proxmox

import (
	"bytes"
	"encoding/json"
	"fmt"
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
