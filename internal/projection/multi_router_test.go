package projection

import (
	"testing"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/proxmox"
	"statferry/internal/telemetry"
)

func routerTestBinding(id string) identity.Binding {
	return identity.Binding{SourceKind: "routeros", SourceID: id, ProjectionID: id + "-switch", SourceEndpoint: "routeros+tls://" + id + ".example.invalid:8729"}
}
func registerRouter(t *testing.T, c *PVEMulti, id, mac string) uint64 {
	t.Helper()
	epoch, err := c.RegisterRouter(identity.Record{Model: profile.Flex25G8PoE, MAC: mac, Binding: routerTestBinding(id)}, 10*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	return epoch
}
func routerRow(mac string, slot int) SwitchClientRow {
	return SwitchClientRow{Slot: slot, Client: telemetry.WiredClient{MAC: mac, Interface: "lan", VLAN: 1}}
}
func dynamicClientFixture(t *testing.T, prefer bool, routerIDs ...string) (*PVEMulti, []PVEMultiScope) {
	t.Helper()
	c := NewDynamicPVEMulti()
	if err := c.ConfigureClientOwnership(prefer, routerIDs, true); err != nil {
		t.Fatal(err)
	}
	scopes := multiScopes("")
	for _, s := range scopes {
		i, err := c.AddScope(s)
		if err != nil {
			t.Fatal(err)
		}
		if err = c.Register(i, identity.Record{Model: profile.Switch48G2, MAC: s.KnownMAC, Binding: s.Binding}); err != nil {
			t.Fatal(err)
		}
	}
	return c, scopes
}
func TestCompactClientOwnershipDefaultAndPVEPreferredExactHandoff(t *testing.T) {
	for _, prefer := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "pve-preferred"}[prefer], func(t *testing.T) {
			c, scopes := dynamicClientFixture(t, prefer, "router-a")
			epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
			row := routerRow(multiMAC, 2)
			rows := []SwitchClientRow{row}
			now := time.Now()
			c.ObserveRouter("router-a", epoch, 1, now, rows)
			// No client-bearing frame before all first bounded source attempts.
			c.MarkRouterAttempt("router-a")
			if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 0 {
				t.Fatal("initial barrier leaked a client")
			} else {
				ack(true)
			}
			c.MarkPVEAttempt()
			if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 1 {
				t.Fatal("unambiguous Router candidate denied")
			} else {
				ack(false)
			}
			g := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
			multiObserve(t, c, 0, multiInv(scopes, 0, now, g))
			if s, ack, _ := c.Prepare(0, now); hasLogical(s) {
				t.Fatal("PVE overlapped pending Router claim")
			} else {
				ack(true)
			}
			if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 0 {
				t.Fatal("competing Router candidate leaked")
			} else {
				ack(false)
			}
			if s, ack, _ := c.Prepare(0, now); hasLogical(s) {
				t.Fatal("failed omission released old claim")
			} else {
				ack(true)
			}
			_, ack := c.PrepareRouter("router-a", epoch, 1, now, rows)
			ack(true)
			if s, finish, _ := c.Prepare(0, now); hasLogical(s) != prefer {
				t.Fatal("wrong overlap policy after accepted omission")
			} else {
				finish(true)
			}
			if !prefer {
				// Default permits PVE only when the physical competing evidence is gone.
				c.ObserveRouter("router-a", epoch, 2, now.Add(time.Second), nil)
				if s, ack, _ := c.Prepare(0, now.Add(time.Second)); !hasLogical(s) {
					t.Fatal("uncontested PVE denied")
				} else {
					ack(false)
				}
			}
			// Physical Router evidence can return after PVE stops, but previous
			// PVE client ownership must be confirmed omitted first.
			c.Withdraw(0)
			later := now.Add(2 * time.Second)
			c.ObserveRouter("router-a", epoch, 3, later, rows)
			if allowed, ack := c.PrepareRouter("router-a", epoch, 3, later, rows); len(allowed) != 0 {
				t.Fatal("Router overlapped previous PVE claim")
			} else {
				ack(true)
			}
			_, bad, _ := c.Prepare(0, later)
			bad(false)
			if allowed, ack := c.PrepareRouter("router-a", epoch, 3, later, rows); len(allowed) != 0 {
				t.Fatal("failed PVE omission released Router")
			} else {
				ack(true)
			}
			_, good, _ := c.Prepare(0, later)
			good(true)
			if allowed, ack := c.PrepareRouter("router-a", epoch, 3, later, rows); len(allowed) != 1 {
				t.Fatal("accepted PVE omission did not release Router")
			} else {
				ack(true)
			}
		})
	}
}
func TestCompactMultiRouterAndConfiguredPVEDuplicatesFailClosed(t *testing.T) {
	c, scopes := dynamicClientFixture(t, true, "router-a", "router-b")
	a := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
	b := registerRouter(t, c, "router-b", "02:00:00:00:09:02")
	c.MarkRouterAttempt("router-a")
	c.MarkRouterAttempt("router-b")
	c.MarkPVEAttempt()
	now := time.Now()
	rows := []SwitchClientRow{routerRow(multiMAC, 2)}
	c.ObserveRouter("router-a", a, 1, now, rows)
	c.ObserveRouter("router-b", b, 1, now, rows)
	g := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
	multiObserve(t, c, 0, multiInv(scopes, 0, now, g))
	if s, ack, _ := c.Prepare(0, now); hasLogical(s) {
		t.Fatal("preferred PVE won despite multiple physical owners")
	} else {
		ack(true)
	}
	for id, epoch := range map[string]uint64{"router-a": a, "router-b": b} {
		if allowed, ack := c.PrepareRouter(id, epoch, 1, now, rows); len(allowed) != 0 {
			t.Fatal("duplicate Router row leaked")
		} else {
			ack(true)
		}
	}
	c.WithdrawRouter("router-b", b)
	// A single stopped configured PVE guest is not a logical competitor.
	stopped := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Stopped)
	multiObserve(t, c, 0, multiInv(scopes, 0, now.Add(time.Second), stopped))
	if allowed, ack := c.PrepareRouter("router-a", a, 1, now.Add(time.Second), rows); len(allowed) != 1 {
		t.Fatal("single stopped config suppressed measured Router client")
	} else {
		ack(true)
	}
	// Duplicate configured MAC even when stopped on the second node is ambiguous.
	duplicate := guest(proxmox.LXC, 200, 0, multiMAC, proxmox.Stopped)
	multiObserve(t, c, 1, multiInv(scopes, 1, now.Add(time.Second), duplicate))
	if allowed, ack := c.PrepareRouter("router-a", a, 1, now.Add(time.Second), rows); len(allowed) != 0 {
		t.Fatal("duplicate stopped PVE config not suppressed")
	} else {
		ack(true)
	}
}
func TestCompactRouterGenerationAndRestartKeepClaims(t *testing.T) {
	c, scopes := dynamicClientFixture(t, true, "router-a")
	epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
	c.MarkRouterAttempt("router-a")
	c.MarkPVEAttempt()
	now := time.Now()
	rows := []SwitchClientRow{routerRow(multiMAC, 2)}
	c.ObserveRouter("router-a", epoch, 1, now, rows)
	if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 1 {
		t.Fatal("missing first candidate")
	} else {
		ack(false)
	}
	c.ObserveRouter("router-a", epoch, 2, time.Time{}, nil)
	// An old capture cannot replace explicit withdrawal.
	c.ObserveRouter("router-a", epoch, 1, now, rows)
	if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 0 {
		t.Fatal("old capture resurrected row")
	} else {
		ack(false)
	}
	epoch2 := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
	if epoch2 == epoch {
		t.Fatal("old worker epoch reused")
	}
	g := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
	multiObserve(t, c, 0, multiInv(scopes, 0, now, g))
	if s, ack, _ := c.Prepare(0, now); hasLogical(s) {
		t.Fatal("restart lost old claim")
	} else {
		ack(true)
	}
	c.ObserveRouter("router-a", epoch2, 1, now, nil)
	_, ack := c.PrepareRouter("router-a", epoch2, 1, now, nil)
	ack(true)
	if s, finish, _ := c.Prepare(0, now); !hasLogical(s) {
		t.Fatal("new worker accepted omission did not release")
	} else {
		finish(true)
	}
}

func TestCompactDeclaredBridgeAdmissionWaitsOldPhysicalClientOmission(t *testing.T) {
	c, _ := dynamicClientFixture(t, true, "router-a")
	epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
	c.MarkPVEAttempt()
	c.MarkRouterAttempt("router-a")
	now := time.Now()
	rows := []SwitchClientRow{routerRow(multiMAC, 2)}
	c.ObserveRouter("router-a", epoch, 1, now, rows)
	if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 1 {
		t.Fatal("fixture missing old client claim")
	} else {
		ack(false)
	}
	binding := identity.Binding{SourceKind: "proxmox", SourceID: "new-pve", ProjectionID: "new-switch", Node: "new", SourceEndpoint: "https://pve.example.invalid:8006/api2/json", Bridge: "vmbr0", BridgeMAC: multiMAC}
	c.ReserveKnownMACs([]string{multiMAC})
	if err := c.ReservePVEDeviceMAC(multiMAC, binding); err == nil {
		t.Fatal("PVE device admitted while old physical row pending")
	}
	if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 0 {
		t.Fatal("reserved physical device row leaked")
	} else {
		ack(true)
	}
	if err := c.ReservePVEDeviceMAC(multiMAC, binding); err != nil {
		t.Fatal("verified bridge physical learning blocked after omission", err)
	}
	binding.Bridge = ""
	binding.BridgeMAC = ""
	if err := c.ReservePVEDeviceMAC(multiMAC, binding); err == nil {
		t.Fatal("generated virtual MAC collision accepted")
	}
}
func TestEligibleSwitchRowsExactMappingAndFreshness(t *testing.T) {
	tracker, _ := telemetry.NewTracker(5 * time.Second)
	now := time.Now()
	ports := []config.LANPort{{Slot: 1, CounterSource: "uplink"}, {Slot: 2, CounterSource: "up"}, {Slot: 3, CounterSource: "down"}}
	makeClient := func(mac, name string) telemetry.WiredClient {
		return telemetry.WiredClient{MAC: mac, Interface: name, VLAN: 1}
	}
	tracker.Observe(telemetry.Sample{ObservedAt: now, Interfaces: []telemetry.Interface{{Name: "uplink", LinkState: telemetry.LinkUp}, {Name: "up", LinkState: telemetry.LinkUp}, {Name: "down", LinkState: telemetry.LinkDown}}, WiredClients: []telemetry.WiredClient{makeClient("02:00:00:00:01:01", "uplink"), makeClient(multiMAC, "up"), makeClient("02:00:00:00:01:03", "down"), makeClient("02:00:00:00:01:04", "unmapped")}})
	rows := EligibleSwitchClientRows(tracker.Snapshot(now), ports, 1)
	if len(rows) != 1 || rows[0].Slot != 2 || rows[0].Client.MAC != multiMAC {
		t.Fatalf("wrong exact rows %+v", rows)
	}
	if got := EligibleSwitchClientRows(tracker.Snapshot(now.Add(6*time.Second)), ports, 1); len(got) != 0 {
		t.Fatal("stale client emitted")
	}
}

func TestCompactRouterOwnershipDisputePreservesIndependentPVETAPRates(t *testing.T) {
	for _, prefer := range []bool{false, true} {
		t.Run(map[bool]string{false: "default", true: "pve-preferred"}[prefer], func(t *testing.T) {
			c, scopes := dynamicClientFixture(t, prefer, "router-a")
			epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
			c.MarkRouterAttempt("router-a")
			c.MarkPVEAttempt()
			now := time.Now()
			rows := []SwitchClientRow{routerRow(multiMAC, 2)}
			c.ObserveRouter("router-a", epoch, 1, now, rows)
			if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 1 {
				t.Fatal("fixture no initial Router claim")
			} else {
				ack(false)
			}
			inv := func(at time.Time, sec, rx, tx uint64) proxmox.Inventory {
				x := trafficInv(at, 3000+sec, 100+sec, 42, rx, tx)
				x.SourceID = scopes[0].Binding.SourceID
				x.Guests[0].NICs[0].Key.SourceID = x.SourceID
				x.Guests[0].NICs[0].MAC = multiMAC
				return x
			}
			multiObserve(t, c, 0, inv(now, 0, 20, 30))
			snap, ack, _ := c.Prepare(0, now)
			if s := snap.Slots[0]; s.LogicalClient != nil || s.Conflict || s.Traffic == nil || s.Traffic.HasRates || s.Traffic.RXBytes != 20 || s.Traffic.TXBytes != 30 {
				t.Fatalf("logical dispute lost first measured counters: %+v", s)
			}
			ack(true)
			later := now.Add(2 * time.Second)
			c.ObserveRouter("router-a", epoch, 2, later, rows)
			multiObserve(t, c, 0, inv(later, 2, 100, 230))
			snap, ack, _ = c.Prepare(0, later)
			if s := snap.Slots[0]; s.LogicalClient != nil || s.Conflict || s.Traffic == nil || !s.Traffic.HasRates || s.Traffic.RXBitsPerSecond != 320 || s.Traffic.TXBitsPerSecond != 800 {
				t.Fatalf("display ownership dispute reset independent TAP rates: %+v", s)
			}
			ack(true)
		})
	}
}

func TestCompactDeclaredRouterPhysicalIdentityWaitsOldClientButNotRawAdjacency(t *testing.T) {
	c, scopes := dynamicClientFixture(t, true, "router-a")
	epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
	c.MarkPVEAttempt()
	c.MarkRouterAttempt("router-a")
	now := time.Now()
	rows := []SwitchClientRow{routerRow(multiMAC, 2)}
	c.ObserveRouter("router-a", epoch, 1, now, rows)
	if allowed, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(allowed) != 1 {
		t.Fatal("fixture no initial client claim")
	} else {
		ack(false)
	}
	declared := routerTestBinding("new-router")
	declared.DeviceMAC = multiMAC
	c.ReserveKnownMACs([]string{multiMAC})
	if err := c.ReserveRouterDeviceMAC(multiMAC, declared); err == nil {
		t.Fatal("declared physical switch admitted over unresolved client claim")
	}
	if rows, ack := c.PrepareRouter("router-a", epoch, 1, now, rows); len(rows) != 0 {
		t.Fatal("reserved device still emitted as client")
	} else {
		ack(true)
	}
	if err := c.ReserveRouterDeviceMAC(multiMAC, declared); err != nil {
		t.Fatal("normal raw physical learning prevented declared switch after omission", err)
	}
	// A configured PVE guest using that identity MAC is still a conflict,
	// unlike ordinary measured upstream physical FDB learning.
	multiObserve(t, c, 0, multiInv(scopes, 0, now, guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)))
	if err := c.ReserveRouterDeviceMAC(multiMAC, declared); err == nil {
		t.Fatal("declared identity collision with PVE guest accepted")
	}
}
