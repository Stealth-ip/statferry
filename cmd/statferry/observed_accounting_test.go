package main

import (
	"bytes"
	"context"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"
	"statferry/internal/profile"
	"statferry/internal/telemetry"
)

func TestCompactObservedAccountingNativeGateEndToEnd(t *testing.T) {
	for _, interval := range []time.Duration{5 * time.Second, 10 * time.Second} {
		t.Run(interval.String(), func(t *testing.T) { testCompactObservedAccounting(t, interval) })
	}
}
func testCompactObservedAccounting(t *testing.T, interval time.Duration) {
	const key = "0123456789abcdef0123456789abcdef"
	const apiPassword = "read-only-fixture-password!"
	const token = "fixture-session-token"
	const site = "default"
	const siteID = "00000000-0000-0000-0000-000000000001"
	const networkID = "00000000-0000-0000-0000-000000000004"
	const guest = "02:00:00:00:00:24"
	const peer = "02:00:00:00:00:2a"
	const apiBase = "/proxy/network/api"
	var missing, deny atomic.Bool
	var flowReads, proofReads atomic.Int64
	var proofReady atomic.Bool
	start := time.Now()
	// Exactly one current reachable FDB+ARP binding exists. Separate sampler
	// uses only scoped queries and independent source reconnects.
	override := func(req []string) ([][]string, bool) {
		switch req[0] {
		case "/system/resource/print":
			if len(req) == 2 && strings.Contains(req[1], "uptime") {
				row := []string{"!re", "=cpu-load=1", "=total-memory=4096", "=free-memory=2048", fmt.Sprintf("=uptime=%ds", 3600+int(time.Since(start)/time.Second))}
				if strings.Contains(req[1], "board-name") {
					row = append(row, "=board-name=RB5009UPr+S+IN")
				}
				return [][]string{row, {"!done"}}, true
			}
		case "/ip/settings/print":
			if !proofReady.Load() || !slices.Equal(req, []string{"/ip/settings/print", "=.proplist=ipv4-fasttrack-active,ipv4-fasttrack-packets,ipv4-fasttrack-bytes"}) {
				t.Error("unverified or unexpected offload query")
			}
			return [][]string{{"!re", "=ipv4-fasttrack-active=false", "=ipv4-fasttrack-packets=0", "=ipv4-fasttrack-bytes=0"}, {"!done"}}, true
		case "/ip/firewall/connection/print":
			if !proofReady.Load() {
				t.Error("conntrack read before native HTTPS proof")
			}
			if len(req) == 2 && req[1] == "=count-only=" {
				return [][]string{{"!done", "=ret=1"}}, true
			}
			if len(req) == 3 && req[1] == "=count-only=" && (req[2] == "?fasttrack=true" || req[2] == "?hw-offload=true") {
				return [][]string{{"!done", "=ret=0"}}, true
			}
			filters := []string{"?src-address=192.0.2.24", "?protocol=tcp", "?protocol=udp", "?#|", "?-connection-mark", "?connection-mark=no-mark", "?connection-mark=", "?#||", "?srcnat=true", "?dstnat=false", "?confirmed=true", "?seen-reply=true", "?fasttrack=false", "?hw-offload=false", "?expected=false", "?dying=false", "?uses-helper=false", "?#&&&&&&&&&&&"}
			if len(req) < 2 || !slices.Equal(req[2:], filters) {
				t.Error("unscoped test conntrack request")
				return [][]string{{"!trap"}, {"!done"}}, true
			}
			if req[1] == "=count-only=" {
				return [][]string{{"!done", "=ret=1"}}, true
			}
			if !strings.HasPrefix(req[1], "=.proplist=.id,protocol,src-address,src-port,") {
				t.Error("unbounded records")
				return [][]string{{"!trap"}, {"!done"}}, true
			}
			n := flowReads.Add(1)
			return [][]string{{"!re", "=.id=*10", "=protocol=tcp", "=src-address=192.0.2.24", "=src-port=49152", "=dst-address=8.8.8.8", "=dst-port=443", "=reply-src-address=8.8.8.8", "=reply-src-port=443", "=reply-dst-address=1.1.1.15", "=reply-dst-port=49152", "=srcnat=true", "=dstnat=false", "=fasttrack=false", "=hw-offload=false", "=expected=false", "=confirmed=true", "=dying=false", "=uses-helper=false", "=seen-reply=true", fmt.Sprintf("=orig-bytes=%d", n*100), fmt.Sprintf("=repl-bytes=%d", n*700), fmt.Sprintf("=orig-packets=%d", n), fmt.Sprintf("=repl-packets=%d", n), "=orig-fasttrack-bytes=0", "=repl-fasttrack-bytes=0", "=orig-fasttrack-packets=0", "=repl-fasttrack-packets=0"}, {"!done"}}, true
		case "/ip/arp/print":
			if len(req) > 2 {
				if !slices.Equal(req[2:], []string{"?address=192.0.2.24", "?interface=lan-test", "?vrf=main", "?#&&"}) {
					t.Error("unscoped ARP recheck")
				}
				return [][]string{{"!re", "=interface=lan-test", "=vrf=main", "=status=reachable", "=complete=true", "=disabled=false", "=invalid=false", "=published=false", "=address=192.0.2.24", "=mac-address=" + guest}, {"!done"}}, true
			}
		}
		return nil, false
	}
	router, rca := mappingRouterFixtureWithReplies(t, &missing, true, "", false, "ownership-companion-fixture", override, func([]string) {})
	var mu sync.Mutex
	devices := map[string]string{}
	online := map[string]bool{}
	var accountingRows []struct {
		rx, tx float64
		at     time.Time
	}
	var ordinary, omission, companionRows int
	var invalidPublished bool
	var controllerURL atomic.Value
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		raw, e := io.ReadAll(r.Body)
		if e != nil {
			t.Error(e)
			return
		}
		packet, e := wire.Decode(raw, key)
		if e != nil {
			packet, e = wire.Decode(raw, wire.DefaultKey)
		}
		if e != nil {
			t.Error("invalid frame")
			return
		}
		var msg map[string]any
		if json.Unmarshal(packet.Payload, &msg) != nil {
			t.Error("invalid payload")
			return
		}
		model, _ := msg["model"].(string)
		mac, _ := msg["mac"].(string)
		mu.Lock()
		defer mu.Unlock()
		devices[model] = mac
		if msg["default"] == true {
			packet.Payload = []byte(fmt.Sprintf(`{"_type":"cmd","cmd":"set-adopt","key":%q,"uri":%q}`, key, controllerURL.Load().(string)))
			encoded, _ := packet.Encode(wire.DefaultKey)
			w.Write(encoded)
			return
		}
		if msg["cfgversion"] == "0" {
			packet.Payload = []byte(`{"_type":"setparam","mgmt_cfg":"cfgversion=known\nuse_aes_gcm=true"}`)
			encoded, _ := packet.Encode(key)
			w.Write(encoded)
			return
		}
		online[model] = true
		present := false
		rows, _ := msg["port_table"].([]any)
		if model == profile.GatewayFiber {
			ordinary++
			for _, r := range rows {
				row := r.(map[string]any)
				if table, ok := row["mac_table"].([]any); ok && len(table) > 0 {
					if row["ifname"] != "eth5" || len(table) != 1 || row["speed"] != nil || row["rx_bytes"] != nil {
						t.Error("incorrect gateway accounting port")
					}
					x := table[0].(map[string]any)
					if x["mac"] != guest || x["ip"] != "192.0.2.24" || x["vlan"] != float64(1) {
						t.Error("incorrect eligible binding")
					}
					rx, rok := x["rx_bytes"].(float64)
					tx, tok := x["tx_bytes"].(float64)
					if !rok || !tok {
						t.Error("missing observed totals")
					}
					accountingRows = append(accountingRows, struct {
						rx, tx float64
						at     time.Time
					}{rx, tx, time.Now()})
					present = true
					if !proofReady.Load() {
						invalidPublished = true
					}
				}
			}
			if !present {
				omission++
			}
		} else if model == profile.Flex25G8PoE {
			for _, r := range rows {
				row := r.(map[string]any)
				if table, ok := row["mac_table"].([]any); ok {
					for _, v := range table {
						x := v.(map[string]any)
						if x["mac"] == guest {
							companionRows++
							if x["rx_bytes"] != nil || x["tx_bytes"] != nil {
								t.Error("traffic added to companion")
							}
						}
					}
				}
			}
		}
		packet.Payload = []byte(`{"_type":"noop"}`)
		encoded, _ := packet.EncodeGCM(key)
		w.Write(encoded)
	}))
	defer controller.Close()
	controllerURL.Store(controller.URL + "/inform")
	api := httptest.NewTLSServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		mu.Lock()
		defer mu.Unlock()
		if !online[profile.GatewayFiber] || !online[profile.Flex25G8PoE] {
			t.Error("API before pair live")
			w.WriteHeader(403)
			return
		}
		if r.URL.Path == "/api/auth/login" {
			var body map[string]any
			if r.Method != "POST" || r.Header.Get("Cookie") != "" || json.NewDecoder(r.Body).Decode(&body) != nil || len(body) != 3 || body["username"] != "reader" || body["password"] != apiPassword || body["rememberMe"] != false {
				t.Error("wrong login")
				w.WriteHeader(403)
				return
			}
			http.SetCookie(w, &http.Cookie{Name: "TOKEN", Value: token, Secure: true, HttpOnly: true})
			_ = json.NewEncoder(w).Encode(map[string]any{})
			return
		}
		if r.Method != "GET" || r.Header.Get("Cookie") != "TOKEN="+token || r.Header.Get("X-API-KEY") != "" || r.URL.RawQuery != "" {
			t.Error("wrong scoped read")
			w.WriteHeader(403)
			return
		}
		if deny.Load() {
			proofReady.Store(false)
			w.WriteHeader(403)
			return
		}
		g := devices[profile.GatewayFiber]
		page := func(rows []any) map[string]any {
			return map[string]any{"meta": map[string]any{"rc": "ok"}, "data": rows}
		}
		def := map[string]any{"_id": networkID, "site_id": siteID, "enabled": true, "purpose": "corporate", "networkgroup": "LAN", "vlan_enabled": false, "ip_subnet": "192.0.2.1/24"}
		var body any
		switch r.URL.Path {
		case "/api/users/self":
			body = map[string]any{"role": "custom", "isOwner": false, "isSuperAdmin": false, "permissions": map[string]any{"network.management": []string{"readonly"}}}
		case apiBase + "/self/sites":
			body = page([]any{map[string]any{"name": site, "_id": siteID}})
		case apiBase + "/s/" + site + "/stat/device-basic":
			body = page([]any{map[string]any{"mac": g, "model": profile.GatewayFiber, "state": 1, "adopted": true, "disabled": false}, map[string]any{"mac": peer, "model": profile.Flex25G8PoE, "state": 1, "adopted": true, "disabled": false}})
		case apiBase + "/s/" + site + "/rest/networkconf":
			body = page([]any{def, map[string]any{"_id": "00000000-0000-0000-0000-000000000009", "site_id": siteID, "enabled": true, "purpose": "wan", "vlan_enabled": false}})
		case apiBase + "/s/" + site + "/rest/networkconf/" + networkID:
			body = page([]any{def})
			proofReady.Store(true)
			proofReads.Add(1)
		default:
			t.Error("unexpected read endpoint")
			w.WriteHeader(500)
			return
		}
		_ = json.NewEncoder(w).Encode(body)
	}))
	defer api.Close()
	dir := t.TempDir()
	os.Chmod(dir, 0700)
	ca := writeFixture(t, dir, "ca", rca)
	apica := writeFixture(t, dir, "api-ca", pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: api.Certificate().Raw}))
	pass := writeFixture(t, dir, "pass", []byte(privateMarker))
	apiPass := writeFixture(t, dir, "reader-password", []byte(apiPassword))
	body := fmt.Sprintf(`version: 3
state_root: %s
polling: {interval: %s, timeout: 4s}
controller:
  inform_url: %s
  api: {endpoint: %s, username: reader, password_file: %s, ca_file: %s}
sources:
  router:
    kind: routeros
    endpoint: %s
    ca_file: %s
    auth: {id: %q, secret_file: %s}
    mode: gateway
    companion: {identity_mac: '%s', wired_clients: {untagged_vlan: 1}}
    client_accounting: conntrack-observed
`, filepath.Join(dir, "state"), interval, controllerURL.Load(), api.URL, apiPass, apica, router, ca, privateMarker, pass, peer)
	path := writeFixture(t, dir, "config", []byte(body))
	var out, logs bytes.Buffer
	if code := run(t.Context(), []string{"-config", path, "-doctor"}, &out, &logs); code != 0 || flowReads.Load() != 0 || proofReads.Load() != 0 {
		t.Fatalf("doctor not source-only: %d %s", code, out.String())
	}
	ctx, cancel := context.WithTimeout(t.Context(), 110*time.Second)
	defer cancel()
	done := make(chan int, 1)
	go func() { done <- run(ctx, []string{"-config", path}, &out, &logs) }()
	wait := func(check func() bool) bool {
		deadline := time.Now().Add(75 * time.Second)
		for ctx.Err() == nil && time.Now().Before(deadline) {
			mu.Lock()
			ok := check()
			mu.Unlock()
			if ok {
				return true
			}
			time.Sleep(30 * time.Millisecond)
		}
		return false
	}
	if !wait(func() bool { return len(accountingRows) >= 2 && companionRows > 0 }) {
		cancel()
		<-done
		t.Fatalf("no accounting rows under %s; proof=%d reads=%d logs=%s", interval, proofReads.Load(), flowReads.Load(), logs.String())
	}
	mu.Lock()
	first, second := accountingRows[0], accountingRows[1]
	if first.rx <= 0 || first.tx <= 0 || second.rx <= first.rx || second.tx <= first.tx || first.rx != 7*first.tx || second.rx != 7*second.tx {
		t.Error("wrong observed orientation or monotonic cumulative values")
	}
	if ordinary <= len(accountingRows) || omission == 0 {
		t.Error("unknown frames were not omitted")
	}
	before := ordinary
	mu.Unlock()
	// Prevent an in-flight already authorized response from being judged as
	// denial: wait for fresh proof/counter sampling before switching to deny,
	// then verify omission after denial has actually been observed.
	deny.Store(true)
	if !wait(func() bool { return ordinary >= before+3 && !proofReady.Load() }) {
		cancel()
		<-done
		t.Fatal("normal telemetry did not continue after denied proof")
	}
	cancel()
	if code := <-done; code != 0 {
		t.Fatalf("runtime failure: %d %s", code, logs.String())
	}
	mu.Lock()
	defer mu.Unlock()
	// The proof withdrawal must not publish once the denied GET has responded.
	if invalidPublished {
		t.Error("accounting published without current native proof")
	}
	var acceptedLogAt time.Time
	for _, line := range strings.Split(logs.String(), "\n") {
		var entry struct {
			Time time.Time `json:"time"`
			Msg  string    `json:"msg"`
			Rows int       `json:"accounting_rows"`
		}
		if json.Unmarshal([]byte(line), &entry) != nil || entry.Msg != "observed accounting inform accepted" {
			continue
		}
		if entry.Rows != 1 || entry.Time.IsZero() || (!acceptedLogAt.IsZero() && entry.Time.Sub(acceptedLogAt) < time.Minute) {
			t.Fatal("accepted diagnostic invalid or not throttled")
		}
		acceptedLogAt = entry.Time
	}
	if acceptedLogAt.IsZero() {
		t.Fatal("accepted rendered accounting diagnostic missing")
	}
	if strings.Contains(logs.String(), apiPassword) || strings.Contains(logs.String(), token) || strings.Contains(logs.String(), privateMarker) {
		t.Fatal("credential leaked")
	}
}

func TestObservedAccountingStatusDeduplicatedAndBounded(t *testing.T) {
	var log bytes.Buffer
	worker := newObservedAccounting(nil, nil, time.Minute, slog.New(slog.NewJSONHandler(&log, nil)))
	worker.report(t.Context(), "waiting for accepted paired session", 0)
	worker.report(t.Context(), "waiting for accepted paired session", 0)
	worker.report(t.Context(), "comparable totals ready", 3)
	worker.report(t.Context(), "comparable totals ready", 4)
	worker.report(t.Context(), "waiting for accepted paired session", 0)
	worker.report(t.Context(), "comparable totals ready", 99)
	if strings.Count(log.String(), "observed accounting status") != 2 || !strings.Contains(log.String(), `"comparable_clients":3`) || strings.Contains(log.String(), `"comparable_clients":99`) {
		t.Fatal("transition logs repeated or emitted wrong count")
	}
}

func TestObservedAccountingScheduledHandoff(t *testing.T) {
	fresh := func() telemetry.Snapshot {
		return telemetry.Snapshot{ObservedAt: time.Now(), Freshness: telemetry.Fresh}
	}
	newWorker := func() *observedAccounting { return newObservedAccounting(nil, nil, time.Minute, nil) }
	wait := func(w *observedAccounting, ctx context.Context, d time.Duration) <-chan struct{} {
		done := make(chan struct{})
		go func() { w.awaitScheduledInform(ctx, d); close(done) }()
		return done
	}
	assertWaiting := func(t *testing.T, done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
			t.Fatal("premature handoff")
		case <-time.After(10 * time.Millisecond):
		}
	}
	assertDone := func(t *testing.T, done <-chan struct{}) {
		t.Helper()
		select {
		case <-done:
		case <-time.After(time.Second):
			t.Fatal("handoff stuck")
		}
	}
	t.Run("completed before subscription, including empty", func(t *testing.T) {
		w := newWorker()
		w.offer(fresh(), true)
		w.finish(1)
		assertDone(t, wait(w, t.Context(), time.Second))
	})
	t.Run("pending then completed after subscription", func(t *testing.T) {
		w := newWorker()
		w.offer(fresh(), true)
		done := wait(w, t.Context(), time.Second)
		assertWaiting(t, done)
		w.finish(1)
		assertDone(t, done)
	})
	t.Run("superseded completion must not release current", func(t *testing.T) {
		w := newWorker()
		w.offer(fresh(), true)
		done := wait(w, t.Context(), time.Second)
		assertWaiting(t, done)
		w.offer(fresh(), true)
		w.finish(1)
		assertWaiting(t, done)
		w.finish(2)
		assertDone(t, done)
	})
	t.Run("consumed serial waits for next", func(t *testing.T) {
		w := newWorker()
		w.offer(fresh(), true)
		w.finish(1)
		w.mu.Lock()
		w.consumedSerial = 1
		w.mu.Unlock()
		done := wait(w, t.Context(), time.Second)
		assertWaiting(t, done)
		w.offer(fresh(), true)
		assertWaiting(t, done)
		w.finish(2)
		assertDone(t, done)
	})
	t.Run("stale completion cannot release", func(t *testing.T) {
		w := newWorker()
		s := fresh()
		s.ObservedAt = s.ObservedAt.Add(-6 * time.Second)
		w.offer(s, true)
		w.finish(1)
		done := wait(w, t.Context(), time.Second)
		assertWaiting(t, done)
		w.offer(fresh(), true)
		w.finish(2)
		assertDone(t, done)
	})
	t.Run("failure terminal progress", func(t *testing.T) {
		w := newWorker()
		w.offer(fresh(), false)
		done := wait(w, t.Context(), time.Second)
		assertWaiting(t, done)
		w.finish(1)
		assertDone(t, done)
	})
	t.Run("bounded even when superseded", func(t *testing.T) {
		w := newWorker()
		w.offer(fresh(), true)
		start := time.Now()
		done := wait(w, t.Context(), 50*time.Millisecond)
		assertWaiting(t, done)
		w.offer(fresh(), true)
		assertWaiting(t, done)
		assertDone(t, done)
		if time.Since(start) > 500*time.Millisecond {
			t.Fatal("bound extended")
		}
	})
	t.Run("cancellation", func(t *testing.T) {
		w := newWorker()
		w.offer(fresh(), true)
		ctx, cancel := context.WithCancel(t.Context())
		done := wait(w, ctx, time.Second)
		assertWaiting(t, done)
		cancel()
		assertDone(t, done)
	})
}
