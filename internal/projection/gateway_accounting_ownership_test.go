package projection

import (
	"net/netip"
	"testing"
	"time"

	"statferry/internal/proxmox"
	"statferry/internal/telemetry"
)

func TestGatewayAccountingPVEHandoff(t *testing.T) {
	c, scopes := dynamicClientFixture(t, true, "router-a")
	epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
	now := time.Now()
	other := "02:00:00:00:00:99"
	binding := func(mac, ip string) telemetry.ConntrackTotal {
		return telemetry.ConntrackTotal{Binding: telemetry.ConntrackBinding{MAC: mac, IP: netip.MustParseAddr(ip), Interface: "lan", VLAN: 1}, Upload: 100, Download: 700}
	}
	rows := []telemetry.ConntrackTotal{binding(multiMAC, "192.0.2.10"), binding(other, "192.0.2.99")}
	switchRows := []SwitchClientRow{routerRow(multiMAC, 2), routerRow(other, 2)}
	c.ObserveRouter("router-a", epoch, 1, now, switchRows)
	c.MarkRouterAttempt("router-a")
	prepare := func(at time.Time, want int, ack bool) {
		t.Helper()
		allowed, finish := c.PrepareGatewayAccounting("router-a", epoch, at, at, rows)
		if len(allowed) != want {
			t.Fatalf("got %d rows, want %d", len(allowed), want)
		}
		if want == 1 && allowed[0] != rows[1] {
			t.Fatal("unrelated client counters changed")
		}
		finish(ack)
	}
	prepare(now, 0, true) // first PVE attempt barrier
	c.MarkPVEAttempt()
	prepare(now, 2, false) // response may have been lost
	g := guest(proxmox.LXC, 100, 0, multiMAC, proxmox.Running)
	multiObserve(t, c, 0, multiInv(scopes, 0, now, g))
	s, finish, _ := c.Prepare(0, now)
	if hasLogical(s) {
		t.Fatal("PVE overlapped potential gateway row")
	}
	finish(true)
	prepare(now, 1, false) // failed withdrawal retains old claim
	s, finish, _ = c.Prepare(0, now)
	if hasLogical(s) {
		t.Fatal("failed gateway omission released ownership")
	}
	finish(true)
	prepare(now, 1, true)
	s, finish, _ = c.Prepare(0, now)
	if !hasLogical(s) {
		t.Fatal("PVE blocked after gateway withdrawal")
	}
	finish(true)
	// Repeated gateway publication may not steal a current PVE MAC.
	for i := 0; i < 4; i++ {
		prepare(now, 1, true)
		s, finish, _ = c.Prepare(0, now)
		if !hasLogical(s) {
			t.Fatal("PVE lost stable ownership")
		}
		finish(true)
	}
	// A withdrawal from PVE must be acknowledged before fallback accounting.
	c.Withdraw(0)
	later := now.Add(time.Second)
	c.ObserveRouter("router-a", epoch, 2, later, switchRows)
	prepare(later, 1, true)
	_, finish, _ = c.Prepare(0, later)
	finish(false)
	prepare(later, 1, true)
	_, finish, _ = c.Prepare(0, later)
	finish(true)
	prepare(later, 1, true)                           // transient inventory loss is not proof of removal
	multiObserve(t, c, 0, multiInv(scopes, 0, later)) // complete fresh inventory confirms removal
	prepare(later, 2, true)
	// No-current-sample frames preserve prior accounting claims; they are
	// not an explicit table replacement.
	if got, done := c.PrepareGatewayAccounting("router-a", epoch, later, later, nil); got != nil {
		t.Fatal("ordinary empty sample unexpectedly cleared accounting")
	} else {
		done(false)
	}
	// When a PVE owner arrives during that gap, a real empty withdrawal is
	// necessary, even with no fresh comparable counter samples.
	multiObserve(t, c, 0, multiInv(scopes, 0, later, g))
	if got, done := c.PrepareGatewayAccounting("router-a", epoch, later, later, nil); got == nil || len(got) != 0 {
		t.Fatal("missing explicit competing-claim withdrawal")
	} else {
		done(true)
	}
	s, finish, _ = c.Prepare(0, later)
	if !hasLogical(s) {
		t.Fatal("PVE blocked after empty withdrawal")
	}
	finish(true)
	// A stale captured router generation cannot publish rows.
	prepare(now, 0, true)
}
