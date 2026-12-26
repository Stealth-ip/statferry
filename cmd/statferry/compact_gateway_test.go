package main

import (
	"bytes"
	"context"
	"encoding/json"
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
	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
)

func TestCompactGatewayMeasuredLeaseAndNativeGCMProvisioning(t *testing.T) {
	for _, tc := range []struct {
		name, fixture string
		wantLease     bool
	}{
		{"measured", "gateway-lease-fixture", true},
		{"denied", "gateway-lease-denied", false},
	} {
		t.Run(tc.name, func(t *testing.T) { t.Parallel(); testCompactGatewayProvisioning(t, tc.fixture, tc.wantLease) })
	}
}

func testCompactGatewayProvisioning(t *testing.T, fixture string, wantLease bool) {
	const key = "0123456789abcdef0123456789abcdef"
	const assignment = `{"udapi":{"interfaces":[{"identification":{"id":"eth0","type":"ethernet"},"status":{"enabled":true}},{"identification":{"id":"eth6","type":"ethernet"},"status":{"enabled":true,"comment":"WAN"}}]}}`
	var missing atomic.Bool
	ep, caBytes := mappingRouterFixture(t, &missing, true, "", false, fixture)
	dir := t.TempDir()
	if err := os.Chmod(dir, 0700); err != nil {
		t.Fatal(err)
	}
	ca := writeFixture(t, dir, "ca", caBytes)
	secret := writeFixture(t, dir, "secret", []byte(privateMarker))
	var adopted, assigned atomic.Int32
	doneFrame := make(chan struct{}, 1)
	var endpoint atomic.Value
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		p, err := wire.Decode(raw, key)
		if err != nil {
			p, err = wire.Decode(raw, wire.DefaultKey)
		}
		if err != nil {
			t.Error("gateway inform frame invalid")
			return
		}
		var msg map[string]any
		if json.Unmarshal(p.Payload, &msg) != nil || msg["model"] != profile.GatewayFiber {
			t.Error("not compact gateway inform")
			return
		}
		replyKey := key
		gcm := false
		// Native negotiation transitions from default-key CBC through adopted CBC
		// setparam to AES-GCM. Never accept a CBC frame after negotiation.
		if msg["default"] == true {
			adopted.Add(1)
			replyKey = wire.DefaultKey
			p.Payload = []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, key, endpoint.Load().(string)))
		} else if msg["cfgversion"] == "0" {
			p.Payload = []byte(`{"_type":"setparam","mgmt_cfg":"cfgversion=known\nuse_aes_gcm=true"}`)
		} else {
			gcm = true
			if msg["cfgversion"] == "known" && msg["usg_caps"] != float64(2097152) {
				p.Payload = []byte(`{"_type":"noop"}`)
			} else {
				table, ok := msg["if_table"].([]any)
				if !ok || len(table) != 1 {
					t.Error("expected one measured WAN interface")
					return
				}
				wan := table[0].(map[string]any)
				if wantLease && wan["ip"] != "1.1.1.15" || !wantLease && wan["ip"] != nil || wan["rx_bytes"] != float64(23) || wan["tx_bytes"] != float64(13) {
					t.Error("WAN lease/accounting evidence incorrect")
					return
				}
				if msg["cfgversion"] == "known" {
					if msg["uplink"] != "eth4" {
						t.Error("unexpected initial WAN slot")
						return
					}
					assigned.Add(1)
					b, e := json.Marshal(map[string]any{"_type": "setparam", "cfgversion": "desired", "system_cfg": assignment})
					if e != nil {
						t.Error(e)
						return
					}
					p.Payload = b
				} else if msg["cfgversion"] == "desired" {
					if msg["uplink"] != "eth6" || wan["name"] != "eth6" {
						t.Error("controller assignment not honored")
						return
					}
					rows, ok := msg["port_table"].([]any)
					if !ok {
						t.Error("no measured ports")
						return
					}
					var vacant, sfp, lan bool
					for _, row := range rows {
						x := row.(map[string]any)
						switch x["ifname"] {
						case "eth4":
							vacant = x["rx_bytes"] == nil && x["tx_bytes"] == nil && x["media"] == "GE"
						case "eth6":
							sfp = x["media"] == "SFP+" && x["speed"] == float64(1000) && x["sfp_temperature"] == float64(42)
						case "eth0":
							lan = x["rx_bytes"] == float64(15)
						}
					}
					if !vacant || !sfp || !lan {
						t.Error("standalone gateway did not retain measured WAN/aggregate LAN and vacated copper identity")
						return
					}
					geo, _ := msg["geo_info"].(map[string]any)
					if (geo["WAN"] != nil) != wantLease {
						t.Error("automatic ISP evidence incorrect")
						return
					}
					select {
					case doneFrame <- struct{}{}:
					default:
					}
					p.Payload = []byte(`{"_type":"noop"}`)
				} else {
					t.Error("unexpected config version")
					return
				}
			}
		}
		var out []byte
		if gcm {
			out, err = p.EncodeGCM(replyKey)
		} else {
			out, err = p.Encode(replyKey)
		}
		if err != nil {
			t.Error(err)
			return
		}
		w.Write(out)
	}))
	defer controller.Close()
	endpoint.Store(controller.URL + "/inform")
	path := writeFixture(t, dir, "config.yaml", []byte(fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: 1s, timeout: 500ms}
controller: {inform_url: %s}
sources:
  mikrotik:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id: %q, secret_file: %s}
    mode: gateway
`, filepath.Join(dir, "state"), endpoint.Load(), ep, ca, privateMarker, secret)))
	ctx, cancel := context.WithTimeout(t.Context(), 30*time.Second)
	defer cancel()
	var out, logs bytes.Buffer
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"-config", path}, &out, &logs) }()
	select {
	case <-doneFrame:
	case <-ctx.Done():
		t.Error("compact GCM provisioning timeout")
	}
	cancel()
	if c := <-done; c != 0 {
		t.Fatalf("runtime exit %d", c)
	}
	if adopted.Load() != 1 || assigned.Load() != 1 {
		t.Fatal("unexpected repeated adoption/assignment")
	}
	cfg, err := config.Load(path)
	if err != nil {
		t.Fatal(err)
	}
	inst, err := cfg.Compact.RouterOSInstance("mikrotik")
	if err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(filepath.Join(inst.UniFi.StateDir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	var record identity.Record
	if json.Unmarshal(raw, &record) != nil || record.Session.Mode != identity.GCM || record.Session.VirtualWANSlot != 7 || record.Session.ConfigVersion != "desired" {
		t.Fatal("GCM assignment/version not persisted")
	}
	if strings.Contains(logs.String(), privateMarker) || strings.Contains(logs.String(), key) {
		t.Fatal("private material leaked")
	}
}
