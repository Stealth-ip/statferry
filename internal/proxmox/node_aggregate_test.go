package proxmox

import (
	"fmt"
	"net/http"
	"strconv"
	"strings"
	"testing"
	"time"
)

func TestParseNodeAggregate(t *testing.T) {
	now := time.Unix(1700000008, 0)
	row := func(id, metric, kind, value string, stamp int64) string {
		return fmt.Sprintf(`{"id":%q,"metric":%q,"type":%q,"value":%s,"timestamp":%d}`, id, metric, kind, value, stamp)
	}
	in := row("node/a", "net_in", "derive", "0", now.Unix()-3)
	out := row("node/a", "net_out", "derive", "123456", now.Unix()-3)
	up := row("node/a", "uptime", "gauge", "1000", now.Unix()-3)
	other := row("node/b", "net_in", "derive", "999", now.Unix()-3)
	cases := []struct {
		name  string
		rows  []string
		valid bool
	}{
		{"valid exact node", []string{other, in, out, up}, true},
		{"missing", []string{in, up}, false},
		{"duplicate", []string{in, out, up, in}, false},
		{"wrong type", []string{strings.Replace(in, "derive", "gauge", 1), out, up}, false},
		{"mixed timestamp", []string{row("node/a", "net_in", "derive", "20", now.Unix()), out, up}, false},
		{"negative", []string{row("node/a", "net_in", "derive", "-1", now.Unix()-3), out, up}, false},
		{"null", []string{row("node/a", "net_in", "derive", "null", now.Unix()-3), out, up}, false},
		{"fractional", []string{row("node/a", "net_in", "derive", "1.5", now.Unix()-3), out, up}, false},
		{"overflow JS integer", []string{row("node/a", "net_in", "derive", "9007199254740992", now.Unix()-3), out, up}, false},
		{"stale", []string{in, out, up}, false},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			at := now
			if c.name == "stale" {
				at = now.Add(time.Minute)
			}
			s := parseNodeAggregate([]byte(`{"data":[`+strings.Join(c.rows, ",")+`]}`), "a", at)
			if (s != nil) != c.valid {
				t.Fatalf("valid=%t want %t", s != nil, c.valid)
			}
			if s != nil && (s.RXBytes != 0 || s.TXBytes != 123456 || s.UptimeSeconds != 1000) {
				t.Fatal(s)
			}
		})
	}
}

func TestSameAggregateBoot(t *testing.T) {
	at := time.Unix(1700000000, 0)
	s := &NodeAggregate{At: at, UptimeSeconds: 1000}
	uptime := uint64(1005)
	inv := Inventory{NodeUptimeSeconds: &uptime, NodeStatusStartedAt: at.Add(5 * time.Second), NodeStatusObservedAt: at.Add(6 * time.Second)}
	if !sameAggregateBoot(s, &inv) {
		t.Fatal("same boot rejected")
	}
	uptime = 1
	if sameAggregateBoot(s, &inv) {
		t.Fatal("reboot accepted")
	}
}

func TestObserveAggregateExactRequestAndDenial(t *testing.T) {
	at := time.Now().Truncate(time.Second)
	var calls int
	settings, polling := fixture(t, func(w http.ResponseWriter, r *http.Request) {
		calls++
		q := r.URL.Query()
		stamp, err := strconv.ParseInt(q.Get("start-time"), 10, 64)
		if r.Method != "GET" || r.URL.Path != "/api2/json/cluster/metrics/export" || r.Header.Get("Authorization") != authHeader ||
			len(q) != 3 || q.Get("node-list") != "node-a" || q.Get("history") != "0" || err != nil || stamp > time.Now().Add(-39*time.Second).Unix() || stamp < at.Add(-41*time.Second).Unix() {
			t.Error("unexpected request scope")
			w.WriteHeader(400)
			return
		}
		if calls == 2 {
			w.WriteHeader(403)
			return
		}
		fmt.Fprintf(w, `{"data":{"data":[{"id":"node/node-a","metric":"net_in","type":"derive","timestamp":%d,"value":111},{"id":"node/node-a","metric":"net_out","type":"derive","timestamp":%d,"value":222},{"id":"node/node-a","metric":"uptime","type":"gauge","timestamp":%d,"value":1000}]}}`, at.Unix(), at.Unix(), at.Unix())
	})
	settings.Node = "node-a"
	a, err := New("lab-source", settings, polling)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	uptime := uint64(1000)
	inv := Inventory{Node: "node-a", SourceID: "lab-source", ObservedAt: at, NodeUptimeSeconds: &uptime, NodeStatusStartedAt: at, NodeStatusObservedAt: at}
	a.ObserveNodeAggregate(t.Context(), &inv)
	if inv.NodeAggregate == nil || inv.NodeAggregate.RXBytes != 111 || inv.NodeAggregate.TXBytes != 222 {
		t.Fatal("missing optional aggregate")
	}
	a.ObserveNodeAggregate(t.Context(), &inv)
	if inv.NodeAggregate != nil || calls != 2 || !inv.ObservedAt.Equal(at) {
		t.Fatal("denial retained prior counter or altered inventory")
	}
}
