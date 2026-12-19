package unifi

import (
	"bytes"
	"context"
	"encoding/binary"
	"encoding/json"
	"errors"
	"io"
	"log/slog"
	"net/http"
	"os"
	"strings"
	"testing"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/config"
	"statferry/internal/identity"
)

const (
	controller = "http://192.0.2.10:8080/inform"
	adoptedKey = "1234567890abcdef1234567890abcdef"
	otherKey   = "abcdef1234567890abcdef1234567890"
)

type fakeTransport func(*http.Request) (*http.Response, error)

func (f fakeTransport) RoundTrip(req *http.Request) (*http.Response, error) { return f(req) }

func TestInformAdoptionAndRestart(t *testing.T) {
	dir, state := openTestState(t)
	initial := state.Current()
	ports := []config.Port{{Slot: 1, Role: "lan"}, {Slot: 5, Role: "wan"}}
	client := New(state, ports)
	type step struct {
		key       string
		gcm       bool
		adopted   bool
		cfg       string
		reply     string
		wantAfter identity.Session
	}
	steps := []step{
		{wire.DefaultKey, false, false, "0", "", identity.Session{Mode: identity.CBC}},
		{wire.DefaultKey, false, false, "0", `{"_type":"cmd","cmd":"set-adopt","key":"` + adoptedKey + `","uri":"` + controller + `"}`,
			identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.CBC}},
		{adoptedKey, false, true, "0", `{"_type":"setparam","mgmt_cfg":"authkey=` + otherKey + `\ncfgversion=one\nuse_aes_gcm=true"}`,
			identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "one"}},
		{adoptedKey, true, true, "one", `{"_type":"setstate","cfgversion":"two","port_table":[],"system-stats":{"cpu":"99"}}`,
			identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "two"}},
	}
	when := client.started.Add(10 * time.Second)
	for _, step := range steps {
		client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
			body := checkRequest(t, req, step.key, step.gcm, initial, step.adopted, step.cfg)
			if step.reply == "" {
				return response(http.StatusNotFound, nil), nil
			}
			mac := [6]byte(body[8:14])
			return response(http.StatusOK, makeReply(t, mac, step.key, step.gcm, step.reply)), nil
		})
		if err := client.exchange(t.Context(), when); err != nil || state.Current().Session != step.wantAfter {
			t.Fatalf("exchange failed or did not commit expected state: %v", err)
		}
	}
	if err := state.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := identity.Open(dir, controller)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	restarted := New(reopened, ports)
	restarted.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
		checkRequest(t, req, adoptedKey, true, initial, true, "two")
		return response(http.StatusNoContent, nil), nil
	})
	if err := restarted.exchange(t.Context(), restarted.started.Add(10*time.Second)); err != nil {
		t.Fatal(err)
	}
}

func TestInformRejectsRepliesWithoutChangingState(t *testing.T) {
	_, state := openTestState(t)
	prior := identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "one"}
	if err := state.SaveSession(prior); err != nil {
		t.Fatal(err)
	}
	for _, test := range []struct {
		name string
		body string
		gcm  bool
		want error
	}{
		{"different destination", `{"_type":"cmd","cmd":"set-adopt","key":"` + otherKey + `","uri":"http://192.0.2.99/inform"}`, true, errReply},
		{"management destination change", `{"_type":"setparam","mgmt_cfg":"cfgversion=two\ninform_url=http://192.0.2.99/inform"}`, true, errReply},
		{"factory reset", `{"_type":"cmd","cmd":"setdefault"}`, true, errReply},
		{"restart command", `{"_type":"cmd","cmd":"reboot"}`, true, errReply},
		{"firmware request", `{"_type":"upgrade","version":"5.0.17","url":"https://updates.example.invalid/device.bin"}`, true, errReply},
		{"unexpected route command", `{"_type":"cmd","cmd":"update-firewall"}`, true, errReply},
		{"invalid key", `{"_type":"cmd","cmd":"set-adopt","key":"bad"}`, true, errReply},
		{"invalid management update", `{"_type":"setparam","mgmt_cfg":"cfgversion=two\nuse_aes_gcm=maybe"}`, true, errReply},
		{"GCM downgrade reply", `{"_type":"setparam","mgmt_cfg":"cfgversion=two\nuse_aes_gcm=false"}`, true, errReply},
		{"CBC frame after negotiation", `{"_type":"setstate","cfgversion":"two"}`, false, errFrame},
	} {
		t.Run(test.name, func(t *testing.T) {
			client := New(state, nil)
			client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
				buf, err := io.ReadAll(req.Body)
				if err != nil {
					t.Fatal(err)
				}
				_ = req.Body.Close()
				return response(http.StatusOK, makeReply(t, [6]byte(buf[8:14]), adoptedKey, test.gcm, test.body)), nil
			})
			if err := client.exchange(t.Context(), time.Now()); !errors.Is(err, test.want) || state.Current().Session != prior {
				t.Fatalf("invalid reply changed state or returned wrong error: %v", err)
			}
		})
	}
}

func TestManagementKeyCanAdopt(t *testing.T) {
	record := identity.Record{InformURL: controller, Session: identity.Session{Mode: identity.CBC}}
	next, err := nextSession(record, []byte(`{"_type":"setparam","cfgversion":"two","mgmt_cfg":"authkey=`+adoptedKey+`\nuse_aes_gcm=true"}`))
	if err != nil || next != (identity.Session{Adopted: true, Key: adoptedKey, Mode: identity.GCM, ConfigVersion: "two"}) {
		t.Fatalf("management adoption failed: %v", err)
	}
}

func TestInformDoesNotFollowRedirectOrReadOversizedBody(t *testing.T) {
	_, state := openTestState(t)
	client := New(state, nil)
	client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
		if req.URL.String() != controller {
			t.Fatal("inform followed redirect")
		}
		_ = req.Body.Close()
		resp := response(http.StatusTemporaryRedirect, nil)
		resp.Header.Set("Location", "http://192.0.2.99/inform")
		return resp, nil
	})
	if err := client.exchange(t.Context(), time.Now()); !errors.Is(err, errHTTP) {
		t.Fatalf("redirect was not rejected: %v", err)
	}
	client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		return response(http.StatusOK, make([]byte, maxFrameBytes+1)), nil
	})
	if err := client.exchange(t.Context(), time.Now()); !errors.Is(err, errFrame) {
		t.Fatalf("oversized HTTP response was not rejected: %v", err)
	}
}

func TestRunCancelsInFlight(t *testing.T) {
	_, state := openTestState(t)
	client := New(state, nil)
	entered := make(chan struct{})
	client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
		defer req.Body.Close()
		close(entered)
		<-req.Context().Done()
		return nil, req.Context().Err()
	})
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	done := make(chan error, 1)
	go func() { done <- client.Run(ctx, slog.New(slog.DiscardHandler), 10*time.Second) }()
	select {
	case <-entered:
		cancel()
	case <-ctx.Done():
		t.Fatal("inform did not start")
	}
	select {
	case err := <-done:
		if err != nil {
			t.Fatal(err)
		}
	case <-time.After(time.Second):
		t.Fatal("inform did not stop on cancellation")
	}
}

func TestRunUsesInformInterval(t *testing.T) {
	_, state := openTestState(t)
	client := New(state, nil)
	ctx, cancel := context.WithTimeout(t.Context(), 2*time.Second)
	defer cancel()
	exchanges := 0
	client.http.Transport = fakeTransport(func(req *http.Request) (*http.Response, error) {
		_ = req.Body.Close()
		exchanges++
		if exchanges == 2 {
			cancel()
		}
		return response(http.StatusNoContent, nil), nil
	})
	if err := client.Run(ctx, slog.New(slog.DiscardHandler), 10*time.Millisecond); err != nil {
		t.Fatal(err)
	}
	if exchanges != 2 {
		t.Fatalf("inform exchanges = %d, want 2", exchanges)
	}
}

func openTestState(t *testing.T) (string, *identity.Store) {
	t.Helper()
	dir := t.TempDir()
	if err := os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	state, err := identity.Open(dir, controller)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = state.Close() })
	return dir, state
}

func response(status int, body []byte) *http.Response {
	return &http.Response{StatusCode: status, Header: make(http.Header), Body: io.NopCloser(bytes.NewReader(body))}
}

func makeReply(t *testing.T, mac [6]byte, key string, gcm bool, body string) []byte {
	t.Helper()
	packet := wire.Packet{MAC: mac, Payload: []byte(body)}
	encode := packet.Encode
	if gcm {
		encode = packet.EncodeGCM
	}
	encoded, err := encode(key)
	if err != nil {
		t.Fatal(err)
	}
	return encoded
}

func checkRequest(t *testing.T, req *http.Request, key string, gcm bool, record identity.Record, adopted bool, cfg string) []byte {
	t.Helper()
	defer req.Body.Close()
	if req.Method != http.MethodPost || req.URL.String() != controller || req.Header.Get("Content-Type") != "application/x-binary" {
		t.Fatal("unexpected request destination or envelope")
	}
	frame, err := io.ReadAll(req.Body)
	if err != nil || len(frame) < headerLen {
		t.Fatal("missing inform frame")
	}
	if (binary.BigEndian.Uint16(frame[14:16])&flagGCM != 0) != gcm {
		t.Fatal("incorrect encryption mode")
	}
	packet, err := wire.Decode(frame, key)
	if err != nil {
		t.Fatal("request cannot be decoded")
	}
	var payload struct {
		MAC     string          `json:"mac"`
		Serial  string          `json:"serial"`
		Model   string          `json:"model"`
		State   int             `json:"state"`
		Default bool            `json:"default"`
		Cfg     string          `json:"cfgversion"`
		Ports   json.RawMessage `json:"port_table"`
		Stats   json.RawMessage `json:"system-stats"`
		Uplink  string          `json:"uplink"`
		AuthKey string          `json:"x_authkey"`
	}
	if err := json.Unmarshal(packet.Payload, &payload); err != nil || payload.MAC != record.MAC ||
		payload.Serial != record.Serial || payload.Model != identity.Model || payload.Cfg != cfg ||
		payload.AuthKey != key || payload.Default == adopted {
		t.Fatal("incorrect outgoing identity or session")
	}
	if adopted {
		if payload.State != 4 || payload.Uplink != "eth4" ||
			!strings.Contains(string(payload.Ports), `"rx_bytes":51200`) || !strings.Contains(string(payload.Stats), `"cpu":"2"`) {
			t.Fatal("outgoing synthetic measurements or uplink were replaced")
		}
	} else if payload.State != 1 || len(payload.Stats) != 0 {
		t.Fatal("incorrect pending payload")
	}
	return frame
}
