package routeros

import (
	"bufio"
	"bytes"
	"errors"
	"strings"
	"testing"
	"time"
)

func TestWordEncodingAndLimits(t *testing.T) {
	if got, err := readSentence(bufio.NewReader(strings.NewReader("\x05!done\x00"))); err != nil || len(got) != 1 || got[0] != "!done" {
		t.Fatalf("known done frame did not decode: %v, %v", got, err)
	}
	for size, prefix := range map[int][]byte{
		127:          {0x7f},
		128:          {0x80, 0x80},
		16383:        {0xbf, 0xff},
		16384:        {0xc0, 0x40, 0x00},
		maxWordBytes: {0xc0, 0x80, 0x00},
	} {
		word := strings.Repeat("x", size)
		var wire bytes.Buffer
		if err := writeSentence(&wire, word); err != nil || !bytes.HasPrefix(wire.Bytes(), prefix) {
			t.Fatalf("size %d has invalid prefix or error: %v", size, err)
		}
		got, err := readSentence(bufio.NewReader(&wire))
		if err != nil || len(got) != 1 || got[0] != word {
			t.Fatalf("size %d did not round trip: %v", size, err)
		}
	}
	for _, invalid := range []string{"\x00", "\xc0\x80\x01", "\xf0\xff\xff\xff\xff", strings.Repeat("\x01x", maxWords+1) + "\x00"} {
		if _, err := readSentence(bufio.NewReader(strings.NewReader(invalid))); !errors.Is(err, errProtocol) {
			t.Fatalf("invalid frame returned %v", err)
		}
	}
}

func TestParseUptime(t *testing.T) {
	for value, want := range map[string]time.Duration{
		"0s": 0, "4m10s": 4*time.Minute + 10*time.Second,
		"1w2d03:04:05": 219*time.Hour + 4*time.Minute + 5*time.Second,
	} {
		got, ok := parseRouterDuration(value)
		if !ok || got != want {
			t.Errorf("uptime %q = %s, %t; want %s", value, got, ok, want)
		}
	}
	for _, value := range []string{"", "1.2s", "-1s", "1m2h", "1:60:00", "18446744073709551615w"} {
		if _, ok := parseRouterDuration(value); ok {
			t.Errorf("accepted invalid uptime %q", value)
		}
	}
}

func TestParseUptimeBounds(t *testing.T) {
	const maxWholeSeconds = 9223372036 * time.Second
	for _, value := range []string{"9223372036s", "153722867m16s"} {
		if got, ok := parseRouterDuration(value); !ok || got != maxWholeSeconds {
			t.Errorf("uptime %q = %s, %t; want %s", value, got, ok, maxWholeSeconds)
		}
	}
	for _, value := range []string{
		"9223372037s",
		"153722867m17s",
		"9223372036854775807s",
		"9223372036854775808s",
		"18446744073709551615s",
	} {
		if got, ok := parseRouterDuration(value); ok || got != 0 {
			t.Errorf("accepted invalid uptime %q: %s, %t", value, got, ok)
		}
	}
}

func TestParseMalformedRead(t *testing.T) {
	if got := parseResources(map[string]string{"cpu-load": "102", "total-memory": "100", "free-memory": "0", "uptime": "0s"}); got != nil {
		t.Fatal("accepted an out-of-range CPU sample")
	}
	if got := parseResources(map[string]string{"cpu-load": "5", "total-memory": "100", "free-memory": "101", "uptime": "0s"}); got != nil {
		t.Fatal("accepted free memory above total memory")
	}
	if fields, ok := properties([]string{"=name=fixture", "=name=ignored"}); ok || fields != nil {
		t.Fatal("accepted duplicate fields in a reply")
	}
}
