package routeros

import (
	"bufio"
	"context"
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"io"
	"math"
	"math/big"
	"net"
	"os"
	"path/filepath"
	"slices"
	"strconv"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/telemetry"
)

const (
	resourceProjection  = "=.proplist=cpu-load,total-memory,free-memory,uptime"
	interfaceProjection = "=.proplist=name,running,disabled,rx-byte,tx-byte,rx-packet,tx-packet,rx-error,tx-error,rx-drop,tx-drop"
)

func TestPollReadOnly(t *testing.T) {
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if !expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") ||
			!replyWith(t, conn, "!done") ||
			!expect(t, reader, "/system/resource/print", resourceProjection) ||
			!replyWith(t, conn, "!re", "=uptime=2w3d4h5m6s", "=total-memory=4096", "=cpu-load=0", "=free-memory=4096") ||
			!replyWith(t, conn, "!done") ||
			!expect(t, reader, "/interface/print", "=stats=", interfaceProjection) ||
			!replyWith(t, conn, "!re", "=name=wan=one", "=running=true", "=disabled=false", "=rx-byte=18446744073709551615", "=tx-byte=0") ||
			!replyWith(t, conn, "!re", "=name=lan", "=running=false", "=rx-byte=1", "=tx-byte=2") ||
			!replyWith(t, conn, "!re", "=name=down", "=disabled=true", "=rx-byte=0", "=tx-byte=0") ||
			!replyWith(t, conn, "!re", "=name=missing", "=rx-byte=3") ||
			!replyWith(t, conn, "!re", "=name=malformed", "=rx-byte=-1", "=tx-byte=2") ||
			!replyWith(t, conn, "!re", "=name=unknown-link", "=rx-byte=0", "=tx-byte=0") ||
			!replyWith(t, conn, "!done") {
			return
		}
		if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
			t.Errorf("unexpected traffic after allowlisted queries: %v", err)
		}
	})
	sample, err := collector.Poll(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	resource := telemetry.Resources{CPUPercent: 0, MemoryTotalBytes: 4096, MemoryFreeBytes: 4096, Uptime: 412*time.Hour + 5*time.Minute + 6*time.Second}
	interfaces := []telemetry.Interface{
		{Name: "wan=one", RXBytes: math.MaxUint64, LinkState: telemetry.LinkUp},
		{Name: "lan", RXBytes: 1, TXBytes: 2, LinkState: telemetry.LinkDown},
		{Name: "down", LinkState: telemetry.LinkDisabled},
		{Name: "unknown-link"},
	}
	if sample.ObservedAt.IsZero() || sample.Resources == nil || *sample.Resources != resource || !slices.Equal(sample.Interfaces, interfaces) {
		t.Fatalf("unexpected sample: %+v, resources %+v", sample, sample.Resources)
	}
}

func TestPollUnverifiedCertificate(t *testing.T) {
	for _, name := range []string{"unknown-authority", "wrong-identity"} {
		t.Run(name, func(t *testing.T) {
			matchingName := name != "wrong-identity"
			collector := fixtureCollector(t, matchingName, func(conn net.Conn) {
				if _, err := readSentence(bufio.NewReader(conn)); err == nil {
					t.Error("sent login after verification failed")
				}
			})
			if name == "unknown-authority" {
				collector.tls.RootCAs = x509.NewCertPool()
			}
			sample, err := collector.Poll(t.Context())
			if !errors.Is(err, errConnect) || !sample.ObservedAt.IsZero() {
				t.Fatalf("want redacted connect error and empty observation, got %v", err)
			}
		})
	}
}

func TestPollAuthenticationRejected(t *testing.T) {
	for _, status := range []string{"!trap", "!fatal", "!done"} {
		t.Run(status, func(t *testing.T) {
			collector := fixtureCollector(t, true, func(conn net.Conn) {
				reader := bufio.NewReader(conn)
				if expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") {
					replyWith(t, conn, status, "=ret=fixture-private-reply")
					if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
						t.Error("continued after a rejected login")
					}
				}
			})
			sample, err := collector.Poll(t.Context())
			if !errors.Is(err, errLogin) || !sample.ObservedAt.IsZero() {
				t.Fatalf("want redacted login error and empty observation, got %v", err)
			}
		})
	}
}

func TestPollPartialDataAfterTrap(t *testing.T) {
	gateways := []string{"192.0.2.1%wan", "192.0.2.1%wan", "192.0.2.1%wan", "192.0.2.2%other,192.0.2.1%wan", "192.0.2.1%wan,192.0.2.2%other"}
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if !expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") || !replyWith(t, conn, "!done") {
			return
		}
		for i, gateway := range gateways {
			if !expect(t, reader, "/system/resource/print", resourceProjection+",board-name") ||
				!replyWith(t, conn, "!trap", "=message=fixture-private-reply") ||
				!replyWith(t, conn, "!done") || !expect(t, reader, "/interface/print", "=stats=", interfaceProjection) ||
				!replyWith(t, conn, "!re", "=name=wan", "=running=true", "=rx-byte=0", "=tx-byte=0") ||
				!replyWith(t, conn, "!done") ||
				!expect(t, reader, "/tool/netwatch/print", "?type=icmp", "=.proplist=.id,host,type,interval,disabled") ||
				!replyWith(t, conn, "!re", "=.id=*1", "=host=198.51.100.1", "=type=icmp", "=interval=1m") ||
				!replyWith(t, conn, "!done") ||
				!expect(t, reader, "/tool/netwatch/print", "=stats=", "?type=icmp", "=.proplist=.id,type,host,status,disabled,done-tests,failed-tests,rtt-avg,response-count") ||
				!replyWith(t, conn, "!re", "=.id=*1", "=host=198.51.100.1", "=type=icmp", "=status=up", "=done-tests="+strconv.Itoa(i+1), "=failed-tests=0", "=rtt-avg=1ms", "=response-count=3") ||
				!replyWith(t, conn, "!done") ||
				!expect(t, reader, "/ip/route/print", "?active=true", "?routing-table=main", "=.proplist=dst-address,active,routing-table,immediate-gw") ||
				!replyWith(t, conn, "!re", "=dst-address=0.0.0.0/0", "=active=true", "=routing-table=main", "=immediate-gw="+gateway) ||
				!replyWith(t, conn, "!done") ||
				!expect(t, reader, "/system/health/print", "=.proplist=name,value,type") ||
				!replyWith(t, conn, "!trap", "=message=sensors unavailable") || !replyWith(t, conn, "!done") {
				return
			}
		}
	})
	collector.ObserveCompanionLAN(nil, nil)
	collector.ObserveWANMonitor("wan")
	for i := range gateways {
		sample, err := collector.Poll(t.Context())
		if !errors.Is(err, errResourcesUnavailable) || sample.ObservedAt.IsZero() || sample.Resources != nil ||
			sample.DeviceTemperatureC != nil || sample.CompanionLAN != nil || len(sample.Interfaces) != 1 {
			t.Fatalf("poll %d: want counter sample without resources or board mapping, got %+v, %v", i+1, sample, err)
		}
		want := 1
		if i == 0 || i >= 3 {
			want = 0
		}
		if got := len(sample.WANMonitor.Targets); got != want {
			t.Errorf("poll %d: got %d SLA targets, want %d", i+1, got, want)
		}
	}
}

func TestPollDeadlineAndCancel(t *testing.T) {
	for _, cancelEarly := range []bool{false, true} {
		name := "deadline"
		if cancelEarly {
			name = "cancel"
		}
		t.Run(name, func(t *testing.T) {
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			collector := fixtureCollector(t, true, func(conn net.Conn) {
				reader := bufio.NewReader(conn)
				if expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") {
					if cancelEarly {
						cancel()
					}
					_, _ = reader.ReadByte()
				}
			})
			want := context.DeadlineExceeded
			if cancelEarly {
				want = context.Canceled
			} else {
				collector.polling.Timeout = 200 * time.Millisecond
			}
			_, err := collector.Poll(ctx)
			if !errors.Is(err, want) {
				t.Fatalf("got %v, want %v", err, want)
			}
		})
	}
}

func TestRunReusesPollingSessionAndClosesOnStop(t *testing.T) {
	login := func(conn net.Conn, reader *bufio.Reader) bool {
		return expect(t, reader, "/login", "=name=monitor", "=password=fixture value  ") &&
			replyWith(t, conn, "!done")
	}
	cycle := func(conn net.Conn, reader *bufio.Reader, reject bool) bool {
		if !expect(t, reader, "/system/resource/print", resourceProjection) {
			return false
		}
		if reject && !replyWith(t, conn, "!trap", "=message=fixture") {
			return false
		}
		return replyWith(t, conn, "!done") &&
			expect(t, reader, "/interface/print", "=stats=", interfaceProjection) &&
			replyWith(t, conn, "!re", "=name=wan", "=rx-byte=1", "=tx-byte=2") &&
			replyWith(t, conn, "!done")
	}
	closed := make(chan struct{})
	collector := fixtureCollector(t, true, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if login(conn, reader) && cycle(conn, reader, false) && cycle(conn, reader, true) {
			cycle(conn, reader, false)
		}
		// The peer closes the first session after three complete polls.
	}, func(conn net.Conn) {
		reader := bufio.NewReader(conn)
		if login(conn, reader) && cycle(conn, reader, false) {
			if _, err := reader.ReadByte(); !errors.Is(err, io.EOF) {
				t.Errorf("want EOF on Run cancellation, got %v", err)
			}
		}
		close(closed)
	})
	// Shorten the fixture's validated interval to exercise Run's retry loop.
	collector.polling.Interval = 10 * time.Millisecond
	ctx, cancel := context.WithTimeout(t.Context(), 3*time.Second)
	defer cancel()
	var got []error
	want := []error{nil, errResourcesUnavailable, nil, errReply, nil}
	collector.Run(ctx, func(sample telemetry.Sample, err error) {
		got = append(got, err)
		if len(got) == len(want) {
			cancel()
		}
	})
	if len(got) != len(want) {
		t.Fatalf("got poll errors %v, want %v", got, want)
	}
	for i, err := range got {
		if !errors.Is(err, want[i]) {
			t.Errorf("poll %d got %v, want %v", i+1, err, want[i])
		}
	}
	select {
	case <-closed:
	case <-time.After(time.Second):
		t.Fatal("reconnected polling session stayed open")
	}
}

func expect(t *testing.T, reader *bufio.Reader, words ...string) bool {
	t.Helper()
	got, err := readSentence(reader)
	if err != nil || !slices.Equal(got, words) {
		t.Errorf("unexpected request at %s: %v", words[0], err)
		return false
	}
	return true
}

func replyWith(t *testing.T, conn net.Conn, words ...string) bool {
	t.Helper()
	if err := writeSentence(conn, words...); err != nil {
		t.Errorf("could not send fixture response: %v", err)
		return false
	}
	return true
}

func fixtureCollector(t *testing.T, matchingName bool, handlers ...func(net.Conn)) *Collector {
	t.Helper()
	cert, root := makeCertificate(t, matchingName)
	listener, err := tls.Listen("tcp4", "127.0.0.1:0", &tls.Config{Certificates: []tls.Certificate{cert}})
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan struct{})
	go func() {
		defer close(done)
		for _, handle := range handlers {
			conn, err := listener.Accept()
			if err != nil {
				return
			}
			_ = conn.SetDeadline(time.Now().Add(5 * time.Second))
			handle(conn)
			conn.Close()
		}
	}()
	t.Cleanup(func() {
		listener.Close()
		<-done
	})
	files := t.TempDir()
	write := func(name, contents string) string {
		path := filepath.Join(files, name)
		if err := os.WriteFile(path, []byte(contents), 0o600); err != nil {
			t.Fatal(err)
		}
		return path
	}
	collector, err := New(config.RouterOS{
		Endpoint: listener.Addr().String(), CAFile: write("ca.pem", string(root)),
		UsernameFile: write("user", "monitor\r\n"), PasswordFile: write("pass", "fixture value  \n"),
	}, config.Polling{Interval: time.Second, Timeout: time.Second})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(collector.Close)
	return collector
}

func makeCertificate(t *testing.T, matchingName bool) (tls.Certificate, []byte) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	template := x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "fixture.example"},
		NotBefore: now.Add(-time.Hour), NotAfter: now.Add(time.Hour),
		BasicConstraintsValid: true, IsCA: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	if matchingName {
		template.IPAddresses = []net.IP{net.ParseIP("127.0.0.1")}
	}
	der, err := x509.CreateCertificate(rand.Reader, &template, &template, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: key}, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der})
}
