package main

import (
	"bytes"
	"context"
	"encoding/json"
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

	"statferry/internal/identity"
)

func TestSwitchOnlyConfig(t *testing.T) {
	dir, fixture := configFixture(t)
	minimal := withoutPortMappings(fixture)
	for _, tc := range []struct {
		extra string
		ok    bool
	}{
		{"mode: switch-only\n", true},
		{"mode: switch-only\nswitch: {wired_clients: {untagged_vlan: 1}}\n", true},
		{"mode: switch-only\ncompanion: {}\n", false},
		{"mode: switch-only\nreport_wan_lease: true\n", false},
		{"mode: switch-only\nports: [{slot: 5, role: wan, counter_source: wan-test}]\n", false},
		{"mode: switch-only\nswitch: {mac: 'ff:ff:ff:ff:ff:ff'}\n", false},
		{"switch: {}\n", false}, {"mode: unexpected\n", false},
	} {
		path := writeFixture(t, dir, "switch.yaml", []byte(minimal+tc.extra))
		var stdout, stderr bytes.Buffer
		if code := run(t.Context(), []string{"-config", path, "-check"}, &stdout, &stderr); (code == 0) != tc.ok {
			t.Fatalf("config %q: %d %s", tc.extra, code, stderr.String())
		}
	}
	if files, err := os.ReadDir(filepath.Join(dir, "state")); err != nil || len(files) != 0 {
		t.Fatal("check wrote identity")
	}
}

func TestSwitchOnlyMeasuredSingleIdentity(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	dir, fixture := configFixture(t)
	var missing atomic.Bool
	router, ca := automaticRouterFixtureWithInventory(t, &missing, true)
	writeFixture(t, dir, "ca.pem", ca)
	msgs := make(chan map[string]any, 32)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		packet, err := wire.Decode(body, key)
		if err != nil {
			t.Error(err)
			return
		}
		var msg map[string]any
		if err = json.Unmarshal(packet.Payload, &msg); err != nil {
			t.Error(err)
			return
		}
		select {
		case msgs <- msg:
		default:
		}
		w.WriteHeader(http.StatusNoContent)
	}))
	defer controller.Close()
	url := controller.URL + "/inform"
	cfg := strings.Replace(withoutPortMappings(fixture), privateMarker+".example:8729", router, 1)
	cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", url, 1)
	cfg = strings.Replace(cfg, "unifi:\n", "unifi:\n  inform_interval: 5s\n", 1)
	cfg += "mode: switch-only\nswitch: {wired_clients: {untagged_vlan: 1}}\npolling: {interval: 1s, timeout: 500ms}\n"
	state, err := identity.OpenCompanion(filepath.Join(dir, "state"), url)
	if err != nil {
		t.Fatal(err)
	}
	if err = state.SaveSession(identity.Session{Adopted: true, Key: key, Mode: identity.GCM}); err != nil {
		t.Fatal(err)
	}
	mac := state.Current().MAC
	if err = state.Close(); err != nil {
		t.Fatal(err)
	}
	path := writeFixture(t, dir, "switch.yaml", []byte(cfg))
	var stdout, stderr bytes.Buffer
	ctx, cancel := context.WithTimeout(t.Context(), 25*time.Second)
	exit := make(chan int, 1)
	go func() { exit <- run(ctx, []string{"-config", path}, &stdout, &stderr) }()
	defer func() {
		cancel()
		if code := <-exit; code != 0 {
			t.Errorf("exit %d: %s", code, stderr.String())
		}
	}()
	await := func(measured bool) {
		t.Helper()
		for {
			select {
			case m := <-msgs:
				if m["model"] != identity.CompanionModel || m["mac"] != mac {
					t.Fatalf("unexpected identity: %v %v", m["model"], m["mac"])
				}
				if m["version"] != "7.4.12.1073" {
					t.Fatalf("unexpected virtual Flex firmware metadata: %v", m["version"])
				}
				for _, k := range []string{"wan_table", "wan_stat", "wan_config", "reported_networks"} {
					if _, ok := m[k]; ok {
						t.Fatalf("unexpected gateway field %s", k)
					}
				}
				rows, ok := m["port_table"].([]any)
				if !ok || len(rows) != 10 {
					continue
				}
				sfp := rows[9].(map[string]any)
				_, has := sfp["tx_bytes"]
				if has != measured {
					continue
				}
				if sfp["media"] != "SFP+" || sfp["is_uplink"] != true {
					t.Fatal("unexpected SFP slot")
				}
				copperCombo := rows[8].(map[string]any)
				if _, has := copperCombo["tx_bytes"]; has {
					t.Fatal("duplicate combo counter")
				}
				for i, row := range rows {
					port := row.(map[string]any)
					if i == 8 {
						continue
					}
					if _, has := port["tx_bytes"]; has != measured {
						t.Fatalf("slot %d unexpected counter presence", i+1)
					}
				}
				if measured {
					if sfp["tx_bytes"] != float64(13) || sfp["sfp_rxpower"] != float64(-21) || sfp["speed"] != float64(1000) {
						t.Fatalf("SFP fields missing: %+v", sfp)
					}
					if rows[1].(map[string]any)["tx_bytes"] != float64(27) {
						t.Fatal("renamed copper incorrectly mapped")
					}
					if clients := rows[1].(map[string]any)["mac_table"].([]any); len(clients) != 1 {
						t.Fatal("missing observed bridge host")
					}
				} else if _, has := sfp["sfp_rxpower"]; has {
					t.Fatal("stale optics")
				}
				return
			case <-ctx.Done():
				t.Fatal("inform timeout")
			}
		}
	}
	await(true)
	missing.Store(true)
	await(false)
}

func TestSwitchOnlyRejectsGatewayState(t *testing.T) {
	dir, fixture := configFixture(t)
	var missing atomic.Bool
	router, ca := automaticRouterFixtureWithInventory(t, &missing, true)
	writeFixture(t, dir, "ca.pem", ca)
	cfg := strings.Replace(withoutPortMappings(fixture), privateMarker+".example:8729", router, 1) + "mode: switch-only\n"
	stateDir := filepath.Join(dir, "state")
	store, err := identity.Open(stateDir, "http://192.0.2.10:8080/inform")
	if err != nil {
		t.Fatal(err)
	}
	if err = store.Close(); err != nil {
		t.Fatal(err)
	}
	before, err := os.ReadFile(filepath.Join(stateDir, "identity.json"))
	if err != nil {
		t.Fatal(err)
	}
	path := writeFixture(t, dir, "switch.yaml", []byte(cfg))
	var stdout, stderr bytes.Buffer
	if code := run(t.Context(), []string{"-config", path}, &stdout, &stderr); code != 1 {
		t.Fatal("gateway state accepted in switch-only")
	}
	after, err := os.ReadFile(filepath.Join(stateDir, "identity.json"))
	if err != nil || !bytes.Equal(before, after) {
		t.Fatal("gateway state was modified")
	}
}
