package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"encoding/json"
	"encoding/pem"
	"fmt"
	"io"
	"math"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"slices"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/identity"
)

func TestMeasuredServiceRecoversFromSeparatePeerOutages(t *testing.T) {
	const sessionKey = "0123456789abcdef0123456789abcdef"
	const baseWANRX = 9007199254740997
	const baseWANTX = 13
	const rxDelta, txDelta = 3, 11
	dir, config := configFixture(t)
	var unavailable, rejectNextInform, routerRestored, countersAdvanced atomic.Bool
	var recoveredPolls atomic.Uint64
	router, ca := routerPollingFixture(t, func() []routerStep {
		if !unavailable.Load() {
			tx := "17"
			if countersAdvanced.Load() {
				tx = "29"
			} else if routerRestored.Load() {
				tx = "23"
			}
			steps := measuredPollSteps(tx)
			if tx == "29" {
				n := recoveredPolls.Add(1)
				wan := steps[len(steps)-1].replies[0]
				wan[3] = "=rx-byte=" + strconv.FormatUint(baseWANRX+rxDelta*n, 10)
				wan[4] = "=tx-byte=" + strconv.FormatUint(baseWANTX+txDelta*n, 10)
			}
			if tx == "23" {
				// The first recovered WAN projection has two rows with the same
				// identity. One is incomplete, while the LAN row is usable.
				stats := &steps[len(steps)-1]
				stats.replies = append([][]string{{"!re", "=name=wan-test", "=rx-byte=9"}}, stats.replies...)
			}
			steps = append(steps, netwatchConfigStep(nil))
			if tx != "23" {
				steps = append(steps, activeRoutesStep(nil))
			}
			return steps[1:]
		}
		return nil
	})
	writeFixture(t, dir, "ca.pem", ca)
	config = strings.Replace(config, privateMarker+".example:8729", router, 1) + "polling: {interval: 1s, timeout: 500ms}\n"
	type inform struct {
		MAC       string            `json:"mac"`
		Uptime    *int              `json:"uptime"`
		Resources map[string]string `json:"system-stats"`
		WAN       []struct {
			RX     *uint64  `json:"rx_bytes"`
			TX     *uint64  `json:"tx_bytes"`
			RXRate *float64 `json:"rx_bytes-r"`
			TXRate *float64 `json:"tx_bytes-r"`
			Total  *float64 `json:"bytes-r"`
		} `json:"if_table"`
		Ports []struct {
			Slot   int      `json:"port_idx"`
			TX     *uint64  `json:"tx_bytes"`
			RXRate *float64 `json:"rx_rate"`
			TXRate *float64 `json:"tx_rate"`
		} `json:"port_table"`
	}
	informs := make(chan inform, 8)
	retries := make(chan inform, 8)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodPost || r.URL.Path != "/inform" {
			t.Error("unexpected controller request")
			w.WriteHeader(http.StatusBadRequest)
			return
		}
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error("could not read inform request")
			return
		}
		packet, err := wire.Decode(body, sessionKey)
		if err != nil {
			t.Error("could not decode fixture inform")
			return
		}
		var received inform
		if err := json.Unmarshal(packet.Payload, &received); err != nil {
			t.Error("invalid fixture inform payload")
			return
		}
		if rejectNextInform.Swap(false) {
			countersAdvanced.Store(true)
			w.WriteHeader(http.StatusServiceUnavailable)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		if countersAdvanced.Load() {
			retries <- received
		} else {
			informs <- received
		}
	}))
	t.Cleanup(controller.Close)
	url := controller.URL + "/inform"
	config = strings.Replace(config, "http://192.0.2.10:8080/inform", url, 1)
	path := writeFixture(t, dir, "config.yaml", []byte(config))
	statePath := filepath.Join(dir, "state")
	state, err := identity.Open(statePath, url)
	if err != nil {
		t.Fatal(err)
	}
	mac := state.Current().MAC
	saveErr := state.SaveSession(identity.Session{Key: sessionKey, Mode: identity.GCM, Adopted: true})
	if closeErr := state.Close(); saveErr != nil || closeErr != nil {
		t.Fatalf("could not prepare the fixture session: %v, %v", saveErr, closeErr)
	}

	ctx, stop := context.WithTimeout(t.Context(), 85*time.Second)
	var stdout, stderr bytes.Buffer
	exit := make(chan int, 1)
	go func() { exit <- run(ctx, []string{"-config", path}, &stdout, &stderr) }()
	defer func() {
		stop()
		select {
		case code := <-exit:
			for _, marker := range []string{`"telemetry":"measured"`, "RouterOS poll incomplete", "RouterOS polling resumed", "service stopped"} {
				if !t.Failed() && !strings.Contains(stderr.String(), marker) {
					t.Errorf("missing redacted lifecycle event %q", marker)
				}
			}
			if code != 0 || strings.Contains(stderr.String(), privateMarker) || strings.Contains(stderr.String(), sessionKey) || strings.Contains(stderr.String(), url) {
				t.Error("bridge shutdown failed or diagnostic leaked private fixture data")
			}
		case <-time.After(2 * time.Second):
			t.Error("bridge did not stop promptly")
		}
	}()
	await := func(source <-chan inform, measured bool, wantTX uint64) {
		t.Helper()
		for {
			select {
			case received := <-source:
				if received.MAC != mac {
					t.Fatal("inform changed the persisted device identity")
				}
				if (received.Resources != nil) != measured {
					if source == retries {
						t.Fatal("first accepted retry omitted measured telemetry")
					}
					continue
				}
				if len(received.WAN) != 1 || len(received.Ports) != 2 || received.Ports[1].Slot != 1 {
					t.Fatal("inform lost the configured WAN or LAN layout")
				}
				wan, port := received.WAN[0], received.Ports[0]
				if !measured {
					if received.Uptime != nil || wan.RX != nil || received.Ports[1].TX != nil ||
						wan.RXRate != nil || wan.TXRate != nil || wan.Total != nil || port.RXRate != nil || port.TXRate != nil {
						t.Fatal("outage inform reported stale measurements")
					}
					return
				}
				if received.Resources["cpu"] != "41" || received.Resources["mem"] != "75" ||
					received.Uptime == nil || *received.Uptime != 173 ||
					received.Ports[1].TX == nil || *received.Ports[1].TX != wantTX {
					t.Fatal("API-SSL measurements did not reach the inform payload intact")
				}
				if wantTX == 23 {
					if wan.RX != nil || wan.TX != nil || wan.RXRate != nil || wan.TXRate != nil {
						t.Fatal("published counters or rates for an ambiguous WAN source")
					}
				} else if wantTX == 29 {
					if wan.RX == nil || wan.TX == nil || *wan.RX <= baseWANRX || *wan.TX <= baseWANTX ||
						(*wan.RX-baseWANRX)*txDelta != (*wan.TX-baseWANTX)*rxDelta {
						t.Fatal("retry did not use matching WAN counters from a recovered poll")
					}
					if wan.RXRate == nil || wan.TXRate == nil || wan.Total == nil ||
						*wan.RXRate <= 0 || *wan.TXRate <= 0 ||
						math.Abs(*wan.RXRate / *wan.TXRate - float64(rxDelta)/txDelta) > 1e-9 ||
						*wan.Total != *wan.RXRate+*wan.TXRate {
						t.Fatal("WAN rates did not preserve RX/TX direction and total")
					}
					if port.Slot != 5 || port.RXRate == nil || port.TXRate == nil ||
						*port.RXRate != 8**wan.RXRate || *port.TXRate != 8**wan.TXRate {
						t.Fatal("physical WAN row did not express the same rates in bits per second")
					}
				} else if wan.RX == nil || *wan.RX != baseWANRX {
					t.Fatal("missing or imprecise WAN counter")
				}
				return
			case <-ctx.Done():
				t.Fatalf("timed out waiting for inform with measured telemetry %t", measured)
			}
		}
	}
	await(informs, true, 17)
	unavailable.Store(true)
	await(informs, false, 0)
	routerRestored.Store(true)
	unavailable.Store(false)
	await(informs, true, 23)

	// Advance the source only after the controller rejects an exchange.
	// The first accepted retry must carry a poll taken during the outage.
	rejectNextInform.Store(true)
	await(retries, true, 29)
}

func routerTLSFixture(t *testing.T, serve func(net.Conn)) (string, []byte) {
	t.Helper()
	return routerTLSFixtureMode(t, serve, false)
}
func routerTLSFixtureMode(t *testing.T, serve func(net.Conn), concurrent bool) (string, []byte) {

	t.Helper()
	public, private, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)},
		KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, public, private)
	if err != nil {
		t.Fatal(err)
	}
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{{Certificate: [][]byte{der}, PrivateKey: private}}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	var clients sync.WaitGroup
	go func() {
		defer close(done)
		for {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(time.Second))
			if concurrent {
				clients.Go(func() { defer conn.Close(); serve(conn) })
			} else {
				serve(conn)
				conn.Close()
			}
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
		clients.Wait()
	})
	return listener.Addr().String(), pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}

func serveMeasuredFixture(t *testing.T, conn net.Conn, extra ...routerStep) {
	t.Helper()
	serveMeasuredCounters(t, conn, "17", extra...)
}

func serveMeasuredCounters(t *testing.T, conn net.Conn, lanTX string, extra ...routerStep) {
	t.Helper()
	serveRouterFixture(t, conn, append(measuredPollSteps(lanTX), extra...))
}

func measuredPollSteps(lanTX string) []routerStep {
	return []routerStep{
		{[]string{"/login", "=name=" + privateMarker, "=password=" + privateMarker}, [][]string{{"!done"}}},
		{[]string{"/system/resource/print", "=.proplist=cpu-load,total-memory,free-memory,uptime"}, [][]string{
			{"!re", "=cpu-load=41", "=total-memory=2048", "=free-memory=512", "=uptime=2m53s"}, {"!done"},
		}},
		{[]string{"/interface/print", "=stats=", "=.proplist=name,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,rx-drop,tx-drop"}, [][]string{
			{"!re", "=name=wan-test", "=running=true", "=rx-byte=9007199254740997", "=tx-byte=13"},
			{"!re", "=name=lan-test", "=running=true", "=rx-byte=15", "=tx-byte=" + lanTX}, {"!done"},
		}},
	}
}

type routerStep struct {
	request []string
	replies [][]string
}

// routerPollingFixture authenticates once and selects the response for each
// poll when the next request arrives. A nil response simulates a lost peer.
func routerPollingFixture(t *testing.T, next func() []routerStep, afterLLDP ...routerStep) (string, []byte) {
	t.Helper()
	return routerTLSFixture(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if !serveRouterSteps(t, conn, reader, measuredPollSteps("")[:1]) {
			return
		}
		if err := conn.SetDeadline(time.Time{}); err != nil {
			return
		}
		for {
			if _, err := reader.Peek(1); err != nil {
				return
			}
			steps := next()
			if len(steps) != 0 && !rejectsAccounting(steps) {
				steps = append(steps, emptyLLDPStep(), emptySTPStep())
			}
			if len(steps) == 0 || !serveRouterSteps(t, conn, reader, steps) {
				return
			}
			if len(afterLLDP) > 0 && !rejectsAccounting(steps) && !serveRouterSteps(t, conn, reader, afterLLDP) {
				return
			}
		}
	})
}

func emptyLLDPStep() routerStep {
	return routerStep{[]string{"/ip/neighbor/lldp/print", "=.proplist=interface,mac-address,lldp-chassis-id-subtype,lldp-chassis-id,lldp-port-id-subtype,lldp-port-id,lldp-port-description,lldp-system-name,lldp-ttl"}, [][]string{{"!done"}}}
}

func emptySTPStep() routerStep {
	return routerStep{[]string{"/interface/bridge/port/print", "=.proplist=.id,bridge,interface,disabled,invalid"}, [][]string{{"!done"}}}
}

func rejectsAccounting(steps []routerStep) bool {
	for _, step := range steps {
		if step.request[0] == "/interface/print" {
			return slices.ContainsFunc(step.replies, func(row []string) bool { return row[0] == "!trap" })
		}
	}
	return false
}

func serveRouterFixture(t *testing.T, conn net.Conn, steps []routerStep) {
	t.Helper()
	reader := bufio.NewReader(conn)
	if serveRouterSteps(t, conn, reader, steps) {
		if _, err := reader.ReadByte(); err == nil {
			t.Error("bridge wrote additional commands to RouterOS")
		}
	}
}

func serveRouterSteps(t *testing.T, conn net.Conn, reader *bufio.Reader, steps []routerStep) bool {
	t.Helper()
	for _, step := range steps {
		got, err := readFixtureSentence(reader)
		if err != nil {
			return false // Cancellation may close a poll before its next request.
		}
		if !slices.Equal(got, step.request) {
			t.Errorf("unexpected request at %s", step.request[0])
			return false
		}
		for _, reply := range step.replies {
			var sentence []byte
			for _, word := range reply {
				sentence = append(append(sentence, byte(len(word))), word...)
			}
			if _, err := conn.Write(append(sentence, 0)); err != nil {
				return false
			}
		}
	}
	return true
}

func readFixtureSentence(reader *bufio.Reader) ([]string, error) {
	var words []string
	for {
		prefix, err := reader.ReadByte()
		if err != nil || prefix == 0 {
			return words, err
		}
		length := int(prefix)
		// Projected fields (including the detailed LLDP query) can exceed
		// the single-byte length prefix. Decode the RouterOS API framing.
		switch {
		case prefix < 0x80:
		case prefix < 0xc0:
			low, err := reader.ReadByte()
			if err != nil {
				return nil, err
			}
			length = int(prefix&0x3f)<<8 | int(low)
		case prefix < 0xe0:
			var low [2]byte
			if _, err := io.ReadFull(reader, low[:]); err != nil {
				return nil, err
			}
			length = int(prefix&0x1f)<<16 | int(low[0])<<8 | int(low[1])
		default:
			return nil, fmt.Errorf("unsupported fixture word length prefix %x", prefix)
		}
		if length == 0 || length > 32<<10 {
			return nil, fmt.Errorf("invalid fixture word length %d", length)
		}
		word := make([]byte, length)
		if _, err := io.ReadFull(reader, word); err != nil {
			return nil, err
		}
		words = append(words, string(word))
	}
}

func TestMeasuredWANRatesAfterRejectedPollAndReset(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	type rateState uint8
	const (
		omitted rateState = iota
		positive
		idle
	)
	type observation struct {
		rx, tx   string
		rates    rateState
		rejected bool
	}
	samples := []observation{
		{rx: "100", tx: "200", rates: omitted},
		{rx: "110", tx: "220", rates: positive},
		{rx: "120", tx: "240", rejected: true},
		{rx: "130", tx: "260", rates: omitted},
		{rx: "140", tx: "280", rates: positive},
		{rx: "5", tx: "300", rates: omitted},
		{rx: "5", tx: "300", rates: idle},
	}
	dir, cfg := configFixture(t)
	var polls atomic.Int32
	router, ca := routerPollingFixture(t, func() []routerStep {
		index := min(int(polls.Add(1))-1, len(samples)-1)
		sample := samples[index]
		steps := measuredPollSteps(strconv.Itoa(index + 1))
		steps[1].replies[0][4] = fmt.Sprintf("=uptime=%ds", 173+index)
		stats := &steps[len(steps)-1]
		wan := stats.replies[0]
		wan[3], wan[4] = "=rx-byte="+sample.rx, "=tx-byte="+sample.tx
		if sample.rejected {
			stats.replies = [][]string{wan, {"!trap", "=message=fixture rejected accounting query"}, {"!done"}}
		} else {
			steps = append(steps, routerStep{
				[]string{"/ip/dhcp-client/print", "=.proplist=interface,status,disabled,address", "?interface=wan-test"},
				[][]string{{"!re", "=interface=wan-test", "=status=bound", "=disabled=false", "=address=192.0.2.5/24"}, {"!done"}},
			}, netwatchConfigStep(nil), activeRoutesStep(nil))
		}
		return steps[1:]
	})
	type inform struct {
		Uptime int `json:"uptime"`
		Ports  []struct {
			Slot   int      `json:"port_idx"`
			TX     uint64   `json:"tx_bytes"`
			RXRate *float64 `json:"rx_rate"`
			TXRate *float64 `json:"tx_rate"`
		} `json:"port_table"`
		Rates    []map[string]json.RawMessage `json:"if_table"`
		Networks []struct {
			Name  string                     `json:"name"`
			Stats map[string]json.RawMessage `json:"stats"`
		} `json:"network_table"`
	}
	informs := make(chan inform, 8)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		packet, err := wire.Decode(body, key)
		if err != nil {
			t.Error("could not decode fixture inform")
			return
		}
		var message inform
		if err := json.Unmarshal(packet.Payload, &message); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		select {
		case informs <- message:
		case <-r.Context().Done():
		}
	}))
	defer controller.Close()

	url := controller.URL + "/inform"
	writeFixture(t, dir, "ca.pem", ca)
	cfg = strings.Replace(cfg, privateMarker+".example:8729", router, 1)
	cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", url, 1)
	cfg = strings.Replace(cfg, "unifi:\n", "unifi:\n  inform_interval: 5s\n", 1)
	// Each source sample spans an inform interval. Fresh resource uptime
	// identifies the poll even when its interface query was rejected.
	cfg += "report_wan_lease: true\npolling: {interval: 8s, timeout: 500ms}\n"
	path := writeFixture(t, dir, "config.yaml", []byte(cfg))
	state, err := identity.Open(filepath.Join(dir, "state"), url)
	if err != nil {
		t.Fatal(err)
	}
	saveErr := state.SaveSession(identity.Session{Adopted: true, Key: key, Mode: identity.GCM})
	if closeErr := state.Close(); saveErr != nil || closeErr != nil {
		t.Fatalf("prepare adopted gateway: save %v, close %v", saveErr, closeErr)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 75*time.Second)
	exit := make(chan int, 1)
	go func() { exit <- run(ctx, []string{"-config", path}, io.Discard, io.Discard) }()
	defer func() {
		cancel()
		select {
		case code := <-exit:
			if code != 0 {
				t.Errorf("service exit %d", code)
			}
		case <-time.After(2 * time.Second):
			t.Error("service did not stop")
		}
	}()
	for want, sample := range samples {
		for {
			select {
			case message := <-informs:
				if len(message.Rates) != 1 || len(message.Ports) != 2 || message.Ports[1].Slot != 1 {
					t.Fatal("missing WAN or LAN fixture row")
				}
				poll := message.Uptime - 172
				if poll < want+1 {
					continue
				}
				if poll != want+1 {
					t.Fatalf("skipped fixture poll %d, got %d", want+1, poll)
				}
				wan := message.Rates[0]
				if sample.rejected {
					if wan["ip"] != nil || wan["netmask"] != nil {
						t.Fatal("published a DHCP lease after a rejected interface query")
					}
					if wan["rx_bytes"] != nil || wan["tx_bytes"] != nil || message.Ports[0].TX != 0 || message.Ports[1].TX != 0 {
						t.Fatal("published counters from a rejected accounting query")
					}
				} else if string(wan["rx_bytes"]) != sample.rx || string(wan["tx_bytes"]) != sample.tx {
					t.Fatalf("poll %d reported incorrect WAN counters", poll)
				}
				if !sample.rejected && (string(wan["ip"]) != `"192.0.2.5"` || string(wan["netmask"]) != `"255.255.255.0"`) {
					t.Fatal("assigned DHCP lease did not reach the measured inform")
				}
				for _, name := range []string{"rx_bytes-r", "tx_bytes-r", "bytes-r"} {
					rate, exists := wan[name]
					switch sample.rates {
					case omitted:
						if exists {
							t.Errorf("poll %d published %s=%s without a baseline", poll, name, rate)
						}
					case positive:
						var n float64
						if err := json.Unmarshal(rate, &n); err != nil || n <= 0 {
							t.Errorf("active poll did not publish a positive %s", name)
						}
					case idle:
						if string(rate) != "0" {
							t.Errorf("idle poll reported %s=%s, want explicit zero", name, rate)
						}
					}
				}
				physical := message.Ports[0]
				if physical.Slot != 5 || len(message.Networks) != 2 || message.Networks[1].Name != "eth4" {
					t.Fatal("missing mapped WAN port or network")
				}
				network := message.Networks[1].Stats
				for direction, portRate := range map[string]*float64{"rx": physical.RXRate, "tx": physical.TXRate} {
					networkRate, present := network[direction+"_rate"]
					switch sample.rates {
					case omitted:
						if present || portRate != nil {
							t.Errorf("poll %d published %s rates without a baseline", poll, direction)
						}
					case positive:
						var n float64
						if err := json.Unmarshal(networkRate, &n); err != nil || n <= 0 || portRate == nil || *portRate != 8*n {
							t.Errorf("active poll reported inconsistent %s rates", direction)
						}
					case idle:
						if string(networkRate) != "0" || portRate == nil || *portRate != 0 {
							t.Errorf("idle poll did not report explicit %s zeros", direction)
						}
					}
				}
			case <-ctx.Done():
				t.Fatalf("no inform for fixture poll %d", want+1)
			}
			break
		}
	}
}

func TestMeasuredWANPhysicalPortLifecycle(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	stages := []struct {
		name                                 string
		rate                                 string
		wantSpeed                            string
		media                                string
		copper, ambiguous, down, unavailable bool
		module                               []string
		rx, tx, temperature                  string
		vendor                               string
	}{
		{name: "initial", rate: "1Gbps", wantSpeed: "1000", media: "SFP+",
			module: []string{"=sfp-module-present=yes", "=sfp-rx-power=-16.75dBm", "=sfp-tx-power=0 dBm", "=sfp-temperature=0C",
				"=sfp-vendor-name= Fixture Optics ", "=sfp-vendor-serial=fixture-private"},
			rx: "-16.75", tx: "0", temperature: "0", vendor: "Fixture Optics"},
		{name: "switched to copper", copper: true},
		{name: "module absent", media: "SFP+", module: []string{"=sfp-module-present=no", "=sfp-rx-power=-16.75"}},
		{name: "partial optics", rate: "2.5Gbps", wantSpeed: "2500", media: "SFP+",
			module: []string{"=sfp-module-present=true", "=sfp-rx-power=NaN", "=sfp-tx-power=-3.25", "=sfp-temperature=unsupported"},
			tx:     "-3.25"},
		{name: "ambiguous WAN", ambiguous: true},
		{name: "down", down: true},
		{name: "poll unavailable", unavailable: true},
		{name: "restored telemetry", rate: "1Gbps", wantSpeed: "1000", media: "SFP+",
			module: []string{"=sfp-temperature=47.5 °C"}, temperature: "47.5"},
	}
	dir, cfg := configFixture(t)
	var phase atomic.Int32
	router, ca := routerTLSFixture(t, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if !serveRouterSteps(t, conn, reader, measuredPollSteps("")[0:1]) {
			return
		}
		for {
			if err := conn.SetDeadline(time.Now().Add(3 * time.Second)); err != nil {
				return
			}
			index := int(phase.Load())
			stage := stages[index]
			if stage.unavailable {
				return
			}
			running := "=running=" + strconv.FormatBool(!stage.down)
			steps := measuredPollSteps(strconv.Itoa(index + 1))[1:]
			steps[len(steps)-1].replies[0][2] = running
			steps = append(steps, netwatchConfigStep(nil))
			route := routerStep{
				[]string{"/ip/route/print", "?active=true", "?routing-table=main", "=.proplist=dst-address,active,routing-table,immediate-gw"},
				[][]string{{"!done"}},
			}
			if !stage.down {
				route.replies = append([][]string{{"!re", "=active=true", "=routing-table=main",
					"=dst-address=0.0.0.0/0", "=immediate-gw=192.0.2.1%wan-test"}}, route.replies...)
			}
			if stage.ambiguous {
				route.replies = append(route.replies[:1], []string{"!re", "=active=true", "=routing-table=main",
					"=dst-address=0.0.0.0/0", "=immediate-gw=192.0.2.2%wan-other"}, []string{"!done"})
			}
			if !stage.down {
				steps = append(steps, route)
			}
			if !stage.down && !stage.ambiguous {
				defaultName := "sfp-sfpplus1"
				if stage.copper {
					defaultName = "ether1"
				}
				steps = append(steps, routerStep{
					[]string{"/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled"},
					[][]string{{"!re", "=.id=*1", "=name=wan-test", "=default-name=" + defaultName, running}, {"!done"}},
				})
				if !stage.copper {
					row := []string{"!re", "=name=wan-test", "=status=link-ok", "=full-duplex=true"}
					if stage.rate != "" {
						row = append(row, "=rate="+stage.rate)
					}
					steps = append(steps, routerStep{
						[]string{"/interface/ethernet/monitor", "=numbers=*1", "=once=", "=.proplist=name,status,rate,full-duplex,sfp-module-present,sfp-rx-power,sfp-tx-power,sfp-temperature,sfp-vendor-name"},
						[][]string{append(row, stage.module...), {"!done"}},
					})
				}
			}
			if !serveRouterSteps(t, conn, reader, append(steps, emptyLLDPStep(), emptySTPStep())) {
				return
			}
		}
	})

	type port struct {
		Slot        int             `json:"port_idx"`
		IfName      string          `json:"ifname"`
		Name        string          `json:"name"`
		Uplink      bool            `json:"is_uplink"`
		TX          int             `json:"tx_bytes"`
		Speed       json.RawMessage `json:"speed"`
		Up          *bool           `json:"up"`
		Duplex      *bool           `json:"full_duplex"`
		Media       string          `json:"media"`
		RXPower     json.RawMessage `json:"sfp_rxpower"`
		TXPower     json.RawMessage `json:"sfp_txpower"`
		Temperature json.RawMessage `json:"sfp_temperature"`
		Vendor      string          `json:"sfp_vendor"`
		Serial      string          `json:"sfp_serial"`
	}
	type inform struct {
		GatewayCaps int                          `json:"usg_caps"`
		GeoInfo     map[string]map[string]string `json:"geo_info"`
		Ports       []port                       `json:"port_table"`
		Interfaces  []struct {
			Name  string `json:"name"`
			Slots []int  `json:"physical_ports"`
		} `json:"if_table"`
		ConfigPorts []struct {
			Name    string `json:"name"`
			IfName  string `json:"ifname"`
			Network string `json:"networkgroup"`
		} `json:"config_port_table"`
	}
	informs := make(chan inform, 8)
	controller := httptest.NewServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		body, err := io.ReadAll(r.Body)
		if err != nil {
			t.Error(err)
			return
		}
		packet, err := wire.Decode(body, key)
		if err != nil {
			t.Error("could not decode fixture inform")
			return
		}
		var message inform
		if err := json.Unmarshal(packet.Payload, &message); err != nil {
			t.Error(err)
			return
		}
		w.WriteHeader(http.StatusNoContent)
		select {
		case informs <- message:
		case <-r.Context().Done():
		}
	}))
	defer controller.Close()

	url := controller.URL + "/inform"
	writeFixture(t, dir, "ca.pem", ca)
	cfg = strings.Replace(cfg, privateMarker+".example:8729", router, 1)
	cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", url, 1)
	cfg = strings.Replace(cfg, "unifi:\n", "unifi:\n  inform_interval: 5s\n", 1)
	cfg = strings.Replace(cfg, "counter_source: wan-test}", "counter_source: wan-test, isp_name: Example ISP}", 1)
	cfg += "polling: {interval: 1s, timeout: 500ms}\n"
	path := writeFixture(t, dir, "config.yaml", []byte(cfg))
	state, err := identity.Open(filepath.Join(dir, "state"), url)
	if err != nil {
		t.Fatal(err)
	}
	saveErr := state.SaveSession(identity.Session{Adopted: true, Key: key, Mode: identity.GCM})
	if closeErr := state.Close(); saveErr != nil || closeErr != nil {
		t.Fatalf("prepare adopted gateway: save %v, close %v", saveErr, closeErr)
	}

	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	exit := make(chan int, 1)
	var traceLog bytes.Buffer
	go func() {
		exit <- run(ctx, []string{"-config", path, "-trace-port-speed"}, io.Discard, &traceLog)
	}()
	defer func() {
		cancel()
		select {
		case code := <-exit:
			if code != 0 {
				t.Errorf("service exit %d", code)
			}
			log := traceLog.String()
			for _, want := range []string{`"msg":"inform port speeds"`, `"slot":5,"channel":"wan","speed_present":true,"media":"SFP+","speed_mbps":1000`, `"slot":5,"channel":"wan","speed_present":false`, `"source_freshness":"missing"`} {
				if !strings.Contains(log, want) {
					t.Errorf("missing trace evidence %s", want)
				}
			}
			for _, private := range []string{key, url, privateMarker, "wan-test", "inform_url", "x_authkey"} {
				if strings.Contains(log, private) {
					t.Error("trace exposed private data")
				}
			}
		case <-time.After(2 * time.Second):
			t.Error("service did not stop")
		}
	}()
	for index, stage := range stages {
		phase.Store(int32(index))
		for {
			select {
			case message := <-informs:
				if len(message.GeoInfo) != 1 || message.GeoInfo["WAN"]["isp_name"] != "Example ISP" {
					t.Fatal("inform did not carry the configured WAN provider")
				}
				ports := message.Ports
				if len(ports) < 2 || ports[0].Slot != 5 || ports[1].Slot != 1 {
					t.Fatal("inform did not carry the configured ports")
				}
				// The LAN counter identifies the fixture stage, even if the
				// negotiated WAN speed equals a previous stage's speed.
				wantMarker := index + 1
				if stage.unavailable {
					wantMarker = 0
				}
				if ports[1].TX != wantMarker {
					continue
				}
				wantCaps := 0
				if stage.media == "SFP+" {
					wantCaps = 1 << 21
				}
				if message.GatewayCaps != wantCaps {
					t.Errorf("%s: gateway capabilities = %d, want %d", stage.name, message.GatewayCaps, wantCaps)
				}
				wantPortCount := 2
				if wantCaps != 0 {
					wantPortCount = 3
				}
				if len(ports) != wantPortCount || len(message.ConfigPorts) != wantPortCount {
					t.Fatal("inform did not match the eligible SFP layout")
				}
				if index == 0 || stage.copper {
					wantLANName := "lan"
					if wantCaps != 0 {
						wantLANName = "eth0"
					}
					lan := ports[1]
					if lan.IfName != "eth0" || lan.Name != wantLANName || lan.Uplink ||
						message.ConfigPorts[1].IfName != lan.IfName ||
						message.ConfigPorts[1].Name != wantLANName || message.ConfigPorts[1].Network != "LAN" {
						t.Fatal("LAN slot 1 did not publish eth0 with LAN role")
					}
					if len(message.Interfaces) != 1 || message.Interfaces[0].Name != "eth4" ||
						!slices.Equal(message.Interfaces[0].Slots, []int{5}) {
						t.Fatal("if_table did not remain scoped to the configured WAN")
					}
				}
				wan := ports[0]
				if string(wan.Speed) != stage.wantSpeed {
					t.Errorf("%s: speed %q, want %q", stage.name, wan.Speed, stage.wantSpeed)
				}
				if wan.Media != stage.media {
					t.Errorf("%s: media %q, want %q", stage.name, wan.Media, stage.media)
				}
				if string(wan.RXPower) != stage.rx || string(wan.TXPower) != stage.tx ||
					string(wan.Temperature) != stage.temperature || wan.Vendor != stage.vendor || wan.Serial != "" {
					t.Errorf("%s: unexpected SFP fields: Rx %q, Tx %q, temperature %q, vendor %q, serial %q",
						stage.name, wan.RXPower, wan.TXPower, wan.Temperature, wan.Vendor, wan.Serial)
				}
				if stage.unavailable {
					if wan.Up != nil || wan.TX != 0 {
						t.Errorf("%s: stale WAN counters or link", stage.name)
					}
				} else if wan.Up == nil || *wan.Up == stage.down || wan.TX == 0 {
					t.Errorf("%s: missing WAN link or counters", stage.name)
				}
				if stage.media == "SFP+" {
					if wan.Duplex == nil || !*wan.Duplex {
						t.Errorf("%s: missing measured physical duplex", stage.name)
					}
				} else if wan.Duplex != nil {
					t.Errorf("%s: unexpected duplex", stage.name)
				}
			case <-ctx.Done():
				t.Fatalf("no inform for %s", stage.name)
			}
			break
		}
	}
}

func netwatchConfigStep(rows [][]string) routerStep {
	return routerStep{
		[]string{"/tool/netwatch/print", "?type=icmp", "=.proplist=.id,host,type,interval,disabled"},
		append(rows, []string{"!done"}),
	}
}

func activeRoutesStep(rows [][]string) routerStep {
	return routerStep{
		[]string{"/ip/route/print", "?active=true", "?routing-table=main", "=.proplist=dst-address,active,routing-table,immediate-gw"},
		append(rows, []string{"!done"}),
	}
}

func TestMeasuredDiscoversWANMonitorWithoutConfig(t *testing.T) {
	const key = "0123456789abcdef0123456789abcdef"
	dir, cfg := configFixture(t)
	var polls atomic.Uint64
	router, ca := routerPollingFixture(t, func() []routerStep {
		done := strconv.FormatUint(polls.Add(1), 10)
		return append(measuredPollSteps("17")[1:],
			netwatchConfigStep([][]string{
				{"!re", "=.id=*1", "=host=192.0.2.1", "=type=icmp", "=interval=1s", "=comment=office"},
				{"!re", "=.id=*2", "=host=192.0.2.2", "=type=icmp", "=interval=2s", "=comment="},
				{"!re", "=.id=*3", "=host=198.51.100.3", "=type=icmp", "=interval=1s", "=comment=lan"},
			}),
			routerStep{[]string{"/tool/netwatch/print", "=stats=", "?type=icmp", "=.proplist=.id,type,host,status,disabled,done-tests,failed-tests,rtt-avg,response-count"},
				[][]string{
					{"!re", "=.id=*1", "=host=192.0.2.1", "=type=icmp", "=status=up", "=done-tests=" + done, "=failed-tests=0", "=rtt-avg=11ms", "=response-count=5"},
					{"!re", "=.id=*2", "=host=192.0.2.2", "=type=icmp", "=status=up", "=done-tests=" + done, "=failed-tests=0", "=rtt-avg=29ms", "=response-count=5"},
					{"!re", "=.id=*3", "=host=198.51.100.3", "=type=icmp", "=status=up", "=done-tests=" + done, "=failed-tests=0", "=rtt-avg=1ms", "=response-count=5"},
					{"!done"},
				}},
			routerStep{[]string{"/ip/route/print", "?active=true", "?routing-table=main", "=.proplist=dst-address,active,routing-table,immediate-gw"},
				[][]string{
					{"!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw=192.0.2.254%wan-test"},
					{"!re", "=dst-address=198.51.100.0/24", "=active=true", "=routing-table=main", "=immediate-gw=lan-test"},
					{"!done"},
				}},
			routerStep{[]string{"/interface/ethernet/print", "=.proplist=.id,name,default-name,running,disabled"}, [][]string{{"!done"}}},
			routerStep{[]string{"/ip/dhcp-client/print", "=.proplist=interface,status,disabled,address", "?interface=wan-test"}, [][]string{{"!done"}}},
		)
	})
	writeFixture(t, dir, "ca.pem", ca)
	type monitor struct {
		Target       string   `json:"target"`
		RTT          float64  `json:"latency_average"`
		Availability *float64 `json:"availability"`
	}
	informs := make(chan []monitor, 4)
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
		var message struct {
			Stats map[string]struct {
				Monitors []monitor `json:"alerting_monitors"`
			} `json:"uptime_stats"`
		}
		if err := json.Unmarshal(packet.Payload, &message); err != nil {
			t.Error(err)
		}
		informs <- message.Stats["WAN"].Monitors
		w.WriteHeader(http.StatusNoContent)
	}))
	t.Cleanup(controller.Close)
	url := controller.URL + "/inform"
	cfg = strings.Replace(cfg, privateMarker+".example:8729", router, 1)
	cfg = strings.Replace(cfg, "http://192.0.2.10:8080/inform", url, 1)
	cfg = strings.Replace(cfg, "unifi:\n", "unifi:\n  inform_interval: 5s\n", 1)
	path := writeFixture(t, dir, "config.yaml", []byte(cfg+"polling: {interval: 1s, timeout: 500ms}\n"))
	state, err := identity.Open(filepath.Join(dir, "state"), url)
	if err != nil {
		t.Fatal(err)
	}
	saveErr := state.SaveSession(identity.Session{Key: key, Mode: identity.GCM, Adopted: true})
	if closeErr := state.Close(); saveErr != nil || closeErr != nil {
		t.Fatalf("prepare identity: %v, %v", saveErr, closeErr)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 13*time.Second)
	exit := make(chan int, 1)
	go func() { exit <- run(ctx, []string{"-config", path}, io.Discard, io.Discard) }()
	defer func() {
		cancel()
		if code := <-exit; code != 0 {
			t.Errorf("measured service exited with code %d", code)
		}
	}()
	for {
		select {
		case targets := <-informs:
			if len(targets) == 0 {
				continue
			}
			if len(targets) != 2 || targets[0].Target != "192.0.2.1" || targets[0].RTT != 11 ||
				targets[1].Target != "192.0.2.2" || targets[1].RTT != 29 {
				t.Fatalf("WAN targets: %+v", targets)
			}
			for _, target := range targets {
				if target.Availability == nil || *target.Availability != 100 {
					t.Fatalf("missing measured availability: %+v", target)
				}
			}
			return
		case <-ctx.Done():
			t.Fatal("no measured SLA inform")
		}
	}
}
