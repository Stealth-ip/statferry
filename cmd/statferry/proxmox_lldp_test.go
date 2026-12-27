package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"
)

func TestCompactPVELLDPDoctorAndRuntime(t *testing.T) {
	const bridgeMAC = "00:00:5e:00:53:11"
	const switchMAC = "00:00:5e:00:53:22"
	const session = "0123456789abcdef0123456789abcdef"
	var missing atomic.Bool
	var metricReads, informCalls atomic.Int32
	pve := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != "GET" {
			t.Error("non-read-only source method")
		}
		if r.URL.Path == "/metrics" {
			if r.URL.RawQuery != "collect%5B%5D=textfile" || r.Header.Get("Authorization") != "" {
				t.Error("invalid metrics query or credential scope")
			}
			metricReads.Add(1)
			if !missing.Load() {
				fmt.Fprintf(w, `statferry_lldp_neighbor_snapshot_unixtime_seconds{schema="1",bridge="vmbr0",bridge_mac="%s",ifname="eno1",chassis_subtype="mac",chassis_id="%s",port_subtype="mac",port_id="%s",port_description="Port 3",ttl_seconds="120"} %d`+"\n",
					bridgeMAC, switchMAC, switchMAC, time.Now().Unix())
			}
			return
		}
		if r.Header.Get("Authorization") != "PVEAPIToken=lab@pve!audit=12345678-1234-1234-1234-123456789abc" {
			t.Error("wrong PVE auth")
		}
		if r.URL.Path == "/api2/json/cluster/metrics/export" {
			if r.URL.Query().Get("node-list") != "node-a" {
				t.Error("unexpected aggregate node")
			}
			w.WriteHeader(http.StatusForbidden)
			return
		}
		body := map[string]string{
			"/api2/json/version":                    `{"version":"9.3.1"}`,
			"/api2/json/nodes":                      `[{"node":"node-a","status":"online"}]`,
			"/api2/json/access/permissions":         `{"/nodes/node-a":{"Sys.Audit":1}}`,
			"/api2/json/nodes/node-a/status":        `{"pveversion":"pve-manager/9.3.1/example","uptime":1000}`,
			"/api2/json/nodes/node-a/network":       `[{"iface":"eno1","type":"eth","exists":1,"active":1}]`,
			"/api2/json/nodes/node-a/network/vmbr0": `{"type":"bridge","active":1,"bridge_ports":"eno1"}`,
			"/api2/json/nodes/node-a/network/eno1":  `{"type":"eth","exists":1,"active":1}`,
			"/api2/json/nodes/node-a/qemu":          "[]",
			"/api2/json/nodes/node-a/lxc":           "[]",
		}[r.URL.Path]
		if body == "" {
			t.Errorf("unexpected API path %s", r.URL.Path)
			w.WriteHeader(404)
			return
		}
		fmt.Fprintf(w, `{"data":%s}`, body)
	}))
	defer pve.Close()
	var controllerURL atomic.Value
	events := make(chan []map[string]any, 10)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		informCalls.Add(1)
		if r.Method != "POST" || r.URL.Path != "/inform" {
			t.Error("unexpected controller request")
			return
		}
		frame, err := io.ReadAll(r.Body)
		if err != nil || len(frame) < 14 {
			t.Error("invalid inform frame")
			return
		}
		packet, err := wire.Decode(frame, session)
		if err != nil {
			packet, err = wire.Decode(frame, wire.DefaultKey)
		}
		var msg struct {
			Default bool             `json:"default"`
			MAC     string           `json:"mac"`
			LLDP    []map[string]any `json:"lldp_table"`
		}
		if err != nil || json.Unmarshal(packet.Payload, &msg) != nil || msg.MAC != bridgeMAC {
			t.Error("invalid inform message or binding")
			return
		}
		var encoded []byte
		if msg.Default {
			reply := wire.Packet{MAC: [6]byte(frame[8:14]), Payload: []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, session, controllerURL.Load().(string)))}
			encoded, _ = reply.Encode(wire.DefaultKey)
		} else {
			select {
			case events <- msg.LLDP:
			default:
			}
			reply := wire.Packet{MAC: [6]byte(frame[8:14]), Payload: []byte(`{"_type":"setstate","cfgversion":"fixture"}`)}
			encoded, _ = reply.Encode(session)
		}
		w.Write(encoded)
	}))
	defer controller.Close()
	controllerURL.Store(controller.URL + "/inform")
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: pve.Certificate().Raw}))
	secret := writeFixture(t, dir, "secret", []byte("12345678-1234-1234-1234-123456789abc"))
	state := filepath.Join(dir, "state")
	path := writeFixture(t, dir, "compact.yaml", []byte(fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 30s, timeout: 2s}
controller: {inform_url: %s}
sources:
  source:
    kind: proxmox
    endpoint: %s
    ca_file: %s
    auth: {id: 'lab@pve!audit', secret_file: %s}
    node_overrides:
      node-a:
        bridge_identity: {bridge: vmbr0, mac: '%s'}
        lldp: {exporter_url: %s, interface: eno1, ca_file: %s}
`, state, controllerURL.Load(), pve.URL, ca, secret, bridgeMAC, pve.URL, ca)))
	var out bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-check"}, &out, io.Discard); code != 0 || metricReads.Load() != 0 {
		t.Fatal("static validation contacted exporter or failed:", code, out.String())
	}
	out.Reset()
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, io.Discard); code != 0 ||
		!strings.Contains(out.String(), "PASS Proxmox node 1 LLDP: fresh neighbor") || informCalls.Load() != 0 {
		t.Fatal("read-only doctor did not confirm LLDP availability:", code, out.String())
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("doctor created state")
	}
	ctx, cancel := context.WithCancel(t.Context())
	exited := make(chan int, 1)
	go func() { exited <- run(ctx, []string{"-config", path}, io.Discard, io.Discard) }()
	defer func() { cancel(); <-exited }()
	wait := func(want bool) {
		t.Helper()
		timer := time.NewTimer(13 * time.Second)
		defer timer.Stop()
		for {
			select {
			case rows := <-events:
				if want && len(rows) == 1 &&
					rows[0]["local_port_idx"] == float64(48) && rows[0]["port_id"] == switchMAC && rows[0]["port_descr"] == "Port 3" {
					return
				}
				if !want && len(rows) == 0 {
					return
				}
			case <-timer.C:
				t.Fatal("missing expected native wire projection", want)
			}
		}
	}
	wait(true)
	missing.Store(true)
	wait(false) // withdraws without waiting for the 30-second inventory poll
}
