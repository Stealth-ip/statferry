package proxmox

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"
)

func TestScopedTAPCountersFromExistingStatusAPI(t *testing.T) {
	responses := fixtureResponses()
	responses[nodePath+"/qemu/100/config?current=1"] = `{"net0":"virtio=02:00:00:00:00:01,bridge=vmbr0","net1":"virtio=02:00:00:00:00:02,bridge=vmbr0","net2":"virtio=02:00:00:00:00:03,bridge=excluded","net3":"virtio=02:00:00:00:00:04,bridge=vmbr0,link_down=1"}`
	responses[nodePath+"/qemu/100/status/current"] = `{"vmid":100,"status":"running","qmpstatus":"running","pid":42,"uptime":100,"netout":100000,"netin":100000,"nics":{"tap100i0":{"netout":7,"netin":12},"tap100i1":{"netout":0,"netin":18446744073709551615},"tap100i2":{"netout":42,"netin":43},"tap100i3":{"netout":44,"netin":45},"tap102i0":{"netout":99,"netin":99}}}`
	responses[nodePath+"/qemu/102/status/current"] = `{"vmid":102,"status":"running","qmpstatus":"paused","nics":{"tap102i0":{"netout":4,"netin":5}}}`
	responses[nodePath+"/lxc/101/status/current"] = `{"vmid":101,"status":"stopped","nics":{"tap101i0":{"netout":4,"netin":5}}}`
	s, p := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		body, ok := responses[r.URL.RequestURI()]
		if !ok || r.Method != http.MethodGet || r.Header.Get("Authorization") != authHeader {
			t.Error("unexpected request")
			w.WriteHeader(500)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, body)
	})
	a, err := New("lab-source", s, p)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	inv, err := a.Poll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	nics := inv.Guests[0].NICs
	if len(nics) != 3 || nics[0].TAP == nil || nics[1].TAP == nil || nics[2].TAP != nil {
		t.Fatal("scope, running state or administrative link-down not respected")
	}
	if nics[0].TAP.RXBytes != 7 || nics[0].TAP.TXBytes != 12 || nics[1].TAP.RXBytes != 0 || nics[1].TAP.TXBytes != ^uint64(0) {
		t.Fatal("direction, measured zero or uint64 lost")
	}
	sample := nics[0].TAP
	if sample.PID != 42 || sample.UptimeSeconds != 100 || !sample.HasUptime || sample.ObservedAt.Before(sample.RequestStartedAt) || inv.ObservedAt.Before(sample.ObservedAt) {
		t.Fatal("wrong sample provenance")
	}
	if nics[0].ConfigFingerprint == nics[1].ConfigFingerprint || nics[0].ConfigFingerprint == ([32]byte{}) {
		t.Fatal("missing config identity")
	}
	if inv.Guests[1].NICs[0].TAP != nil || inv.Guests[2].NICs[0].TAP != nil {
		t.Fatal("out of scope or paused/stopped guest supplied counters")
	}
}

func TestOptionalTAPParsingRejectsAmbiguousOrMalformedEvidence(t *testing.T) {
	for _, tc := range []string{
		`{"netin":12,"netout":34}`, `{"nics":null}`, `{"nics":[]}`,
		`{"nics":{"tap100i10":{"netin":1,"netout":2},"tap100i01":{"netin":1,"netout":2},"tap101i1":{"netin":1,"netout":2},"tap100i1extra":{"netin":1,"netout":2}}}`,
		`{"nics":{"tap100i1":{"netin":1}}}`, `{"nics":{"tap100i1":{"netout":1,"netin":"2"}}}`,
		`{"nics":{"tap100i1":{"netout":-1,"netin":2}}}`, `{"nics":{"tap100i1":{"netout":1.5,"netin":2}}}`,
		`{"nics":{"tap100i1":{"netout":null,"netin":2}}}`, `{"nics":{"tap100i1":{"netout":18446744073709551616,"netin":2}}}`,
		`{"nics":{"tap100i1":{"netout":1,"netin":2,"netin":3}}}`,
		`{"nics":{"tap100i1":{"netout":1,"netin":2},"tap100i1":{"netout":3,"netin":4}}}`,
		`{"nics":{"tap100i1":{"netout":1,"netin":2}},"nics":{"tap100i1":{"netout":3,"netin":4}}}`,
	} {
		nic := []NIC{{Key: NICKey{Kind: QEMU, VMID: 100, Index: 1}}}
		now := time.Now()
		attachTAPSamples(json.RawMessage(tc), nic, 100, now, now)
		if nic[0].TAP != nil {
			t.Fatalf("ambiguous or malformed data gave counters: %s", tc)
		}
	}
	var many []string
	for i := 0; i < 257; i++ {
		many = append(many, fmt.Sprintf(`"tap100i%d":{"netout":1,"netin":2}`, i))
	}
	nic := []NIC{{Key: NICKey{Kind: QEMU, VMID: 100, Index: 1}}}
	now := time.Now()
	attachTAPSamples(json.RawMessage(`{"nics":{`+strings.Join(many, ",")+`}}`), nic, 100, now, now)
	if nic[0].TAP != nil {
		t.Fatal("oversized TAP map not omitted")
	}
	attachTAPSamples(json.RawMessage(`{"nics":{"tap100i1":{"netout":0,"netin":0}},"uptime":null,"pid":"42"}`), nic, 100, now, now)
	if x := nic[0].TAP; x == nil || x.RXBytes != 0 || x.TXBytes != 0 || x.HasUptime || x.PID != 0 {
		t.Fatal("valid zero not preserved without process epoch")
	}
}
