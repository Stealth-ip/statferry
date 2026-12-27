package proxmox

import (
	"crypto/ecdsa"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/pem"
	"errors"
	"fmt"
	"math/big"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"sync/atomic"
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
)

const lldpBridgeMAC = "00:00:5e:00:53:11"
const lldpParentMAC = "00:00:5e:00:53:22"
const lldpFixtureLabels = `{schema="1",bridge="vmbr0",bridge_mac="00:00:5e:00:53:11",ifname="eno1",chassis_subtype="mac",chassis_id="00:00:5e:00:53:22",port_subtype="mac",port_id="00:00:5E:00:53:22",port_description="Port 3",ttl_seconds="120"}`

func lldpFixtureSample(ts time.Time) string {
	return fmt.Sprintf("%s%s %d\n", lldpMetric, lldpFixtureLabels, ts.Unix())
}

func TestLLDPSnapshotAmbiguityFreshnessAndOpaquePort(t *testing.T) {
	now := time.Unix(1_797_000_000, 0)
	sample := lldpFixtureSample(now)
	with := func(old, new string) string { return strings.Replace(sample, old, new, 1) }
	for _, c := range []struct {
		name, body string
		valid      bool
	}{
		{"valid with irrelevant samples", "ignored 1\n" + sample + "ignored_total 27\n", true},
		{"node_exporter scientific value", with("1797000000", "1.797e+09"), true},
		{"same snapshot up to deadline", lldpFixtureSample(now.Add(-19 * time.Second)), true},
		{"stale or replayed after expiry", lldpFixtureSample(now.Add(-20 * time.Second)), false},
		{"future", lldpFixtureSample(now.Add(time.Second)), false},
		{"zero TTL", with(`ttl_seconds="120"`, `ttl_seconds="0"`), false},
		{"self", with(`chassis_id="00:00:5e:00:53:22"`, `chassis_id="00:00:5e:00:53:11"`), false},
		{"binding mismatch", with(`ifname="eno1"`, `ifname="eno2"`), false},
		{"schema mismatch", with(`schema="1"`, `schema="2"`), false},
		{"extra label", with(`schema="1"`, `schema="1",unexpected="x"`), false},
		{"duplicate label", with(`schema="1"`, `schema="1",schema="1"`), false},
		{"duplicate neighbor", sample + sample, false},
		{"multiple different neighbors", sample + with("Port 3", "Port 2"), false},
		{"metrics timestamp rejected", strings.TrimSpace(sample) + " 123\n", false},
		{"non-ASCII rejected", with("Port 3", "\u202ePort 3"), false},
		{"oversized label rejected", with("Port 3", strings.Repeat("a", 129)), false},
		{"failed textfile scrape", sample + "node_textfile_scrape_error 1\n", false},
		{"line count", strings.Repeat("#\n", maxLLDPRows) + sample, false},
		{"missing", "node_scrape_collector_success{collector=\"textfile\"} 1\n", false},
	} {
		t.Run(c.name, func(t *testing.T) {
			got, err := parseLLDPSnapshot([]byte(c.body), "vmbr0", lldpBridgeMAC, "eno1", now)
			if (err == nil) != c.valid {
				t.Fatalf("unexpected result: %+v / %v", got, err)
			}
			if c.valid && (got.PortID != "00:00:5E:00:53:22" || got.PortDescription != "Port 3" || got.ChassisMAC != lldpParentMAC ||
				!got.MatchesHint(&config.PVEUplink{ParentMAC: lldpParentMAC, ParentPort: 3}) ||
				got.MatchesHint(&config.PVEUplink{ParentMAC: lldpParentMAC, ParentPort: 2})) {
				t.Fatal("incorrect opaque wire evidence or conflict decision")
			}
		})
	}
}

func TestLLDPReadIsFixedGETAndVerifiesMembershipAndTLS(t *testing.T) {
	var networkPhase, exporterPhase, exporterHits atomic.Int32
	pve, polling := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		if r.Method != http.MethodGet || r.Header.Get("Authorization") != authHeader || r.URL.RawQuery != "" {
			t.Error("unexpected PVE LLDP lookup")
		}
		phase := networkPhase.Load()
		switch r.URL.Path {
		case nodePath + "/network/vmbr0":
			switch phase {
			case 1:
				fmt.Fprint(w, `{"data":{"type":"bridge","active":1,"bridge_ports":"eno1 eno2"}}`)
			case 3:
				fmt.Fprint(w, `{"data":{"type":"bridge","active":1,"bridge_ports":"eno1","bridge_ports":"eno2"}}`)
			case 5:
				w.WriteHeader(403)
			case 6:
				fmt.Fprint(w, `{"data":{"iface":"vmbr1","type":"bridge","active":1,"bridge_ports":"eno1"}}`)
			case 7:
				fmt.Fprint(w, `{"data":{"type":"bridge","active":1,"bridge_ports":"eno2"}}`)
			case 8:
				fmt.Fprint(w, `{"data":{"type":"bridge","active":0,"bridge_ports":"eno1"}}`)
			default:
				fmt.Fprint(w, `{"data":{"type":"bridge","active":1,"bridge_ports":"eno1"}}`)
			}
		case nodePath + "/network/eno1":
			switch phase {
			case 2:
				fmt.Fprint(w, `{"data":{"type":"bond","exists":1,"active":1}}`)
			case 9:
				w.WriteHeader(403)
			case 10:
				fmt.Fprint(w, `{"data":{"type":"eth","exists":0,"active":1}}`)
			case 11:
				fmt.Fprint(w, `{"data":{"iface":"eno2","type":"eth","exists":1,"active":1}}`)
			default:
				fmt.Fprint(w, `{"data":{"type":"eth","exists":1,"active":1}}`)
			}
		case nodePath + "/network":
			switch phase {
			case 4:
				fmt.Fprint(w, `{"data":[{"iface":"eno1","type":"eth","exists":1,"active":1},{"iface":"vmbr1","type":"bridge","bridge_ports":"eno1"}]}`)
			case 12:
				w.WriteHeader(403)
			case 13:
				fmt.Fprint(w, `{"data":[{"iface":"vmbr0","type":"bridge","active":1,"bridge_ports":"eno1"},{"iface":"eno1","type":"eth","exists":1,"active":1}]}`)
			case 14:
				fmt.Fprint(w, `{"data":[{"iface":"eno1","type":"eth"}]}`)
			default:
				// Real PVE 9 ACL response: the selected bridge is hidden.
				fmt.Fprint(w, `{"data":[{"iface":"eno1","type":"eth","exists":1,"active":1}]}`)
			}
		default:
			t.Error("unexpected PVE LLDP path")
			w.WriteHeader(404)
		}
	})
	now := time.Now()
	server := httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		exporterHits.Add(1)
		if r.Method != http.MethodGet || r.URL.RequestURI() != "/metrics?collect%5B%5D=textfile" ||
			r.Header.Get("Authorization") != "" || r.Header.Get("Cookie") != "" {
			t.Error("wrong observer method/path/query or disclosed PVE credentials")
		}
		switch exporterPhase.Load() {
		case 0:
			fmt.Fprint(w, lldpFixtureSample(now))
		case 1:
			w.Header().Set("Location", "/redirected")
			w.WriteHeader(http.StatusTemporaryRedirect)
		case 2:
			fmt.Fprint(w, strings.Repeat("#", maxLLDPBody+1))
		case 3:
			fmt.Fprint(w, "unrelated 1\n")
		case 4:
			fmt.Fprint(w, lldpFixtureSample(now.Add(-time.Minute)))
		case 5:
			w.Header().Set("Content-Encoding", "gzip")
			fmt.Fprint(w, "not needed")
		}
	}))
	cert := makeLLDPLocalCertificate(t)
	server.TLS = &tls.Config{Certificates: []tls.Certificate{cert}}
	server.StartTLS()
	t.Cleanup(server.Close)
	ca := filepath.Join(t.TempDir(), "ca.pem")
	if err := os.WriteFile(ca, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: cert.Certificate[0]}), 0600); err != nil {
		t.Fatal(err)
	}
	s := config.PVELLDP{ExporterURL: server.URL, Interface: "eno1", CAFile: ca}
	b := identity.Binding{SourceID: "lab-source", Node: pve.Node, Bridge: "vmbr0", BridgeMAC: lldpBridgeMAC}
	open := func(s config.PVELLDP) *LLDPObserver {
		t.Helper()
		o, err := NewLLDPObserver("lab-source", pve, s, b, polling)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(o.Close)
		return o
	}
	o := open(s)
	// The fixture cert is valid for localhost, not the socket's IP.
	if _, err := o.Read(t.Context()); !errors.Is(err, ErrLLDPExporter) || exporterHits.Load() != 0 {
		t.Fatal("hostname mismatch was not enforced:", err)
	}
	s.ExporterURL = strings.Replace(s.ExporterURL, "127.0.0.1", "localhost", 1)
	untrusted := s
	untrusted.CAFile = pve.CAFile
	if _, err := open(untrusted).Read(t.Context()); !errors.Is(err, ErrLLDPExporter) || exporterHits.Load() != 0 {
		t.Fatal("unexpected CA accepted:", err)
	}
	o = open(s)
	if got, err := o.Read(t.Context()); err != nil || got.ChassisMAC != lldpParentMAC {
		t.Fatalf("valid source not read: %+v / %v", got, err)
	}
	initial := exporterHits.Load()
	for n := int32(1); n <= 11; n++ {
		networkPhase.Store(n)
		if _, err := o.Read(t.Context()); !errors.Is(err, ErrLLDPMembership) {
			t.Fatal("accepted unverified bridge member", n, err)
		}
	}
	if exporterHits.Load() != initial {
		t.Fatal("observer scraped without proven direct member")
	}
	for _, n := range []int32{12, 13, 14} {
		networkPhase.Store(n)
		if _, err := o.Read(t.Context()); err != nil {
			t.Fatal("valid exact membership not accepted", n, err)
		}
	}
	initial = exporterHits.Load()
	networkPhase.Store(0)
	for n := int32(1); n <= 5; n++ {
		exporterPhase.Store(n)
		if got, err := o.Read(t.Context()); err == nil || got != (LLDPObservation{}) {
			t.Fatal("unexpected observation in failure phase", n, got, err)
		}
		if exporterHits.Load() != initial+n {
			t.Fatal("redirect followed or unexpected exporter request count", n)
		}
	}
}

func makeLLDPLocalCertificate(t *testing.T) tls.Certificate {
	t.Helper()
	priv, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	cert := &x509.Certificate{
		SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "LLDP test"},
		DNSNames: []string{"localhost"}, NotBefore: time.Now().Add(-time.Hour), NotAfter: time.Now().Add(time.Hour),
		IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign | x509.KeyUsageDigitalSignature,
		ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth},
	}
	der, err := x509.CreateCertificate(rand.Reader, cert, cert, &priv.PublicKey, priv)
	if err != nil {
		t.Fatal(err)
	}
	return tls.Certificate{Certificate: [][]byte{der}, PrivateKey: priv}
}
