package projection

import (
	"net/netip"
	"testing"
	"time"

	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/proxmox"
)

func TestPVEStaticAddressesAreScopedAndWithdrawn(t *testing.T) {
	scope := multiScopes("")[0]
	scope.Binding.Bridge = "vmbr0"
	scope.Binding.BridgeMAC = scope.KnownMAC
	p, err := NewPVE(identity.Record{MAC: scope.KnownMAC, Model: profile.Switch48G2, Binding: scope.Binding}, time.Minute, "")
	if err != nil {
		t.Fatal(err)
	}
	now := time.Now()
	ip := netip.MustParseAddr("192.0.2.30")
	mgmt := netip.MustParseAddr("192.0.2.5")
	lxc := guest(proxmox.LXC, 100, 0, "02:00:00:00:00:01", proxmox.Running)
	lxc.NICs[0].Key.SourceID = scope.Binding.SourceID
	lxc.NICs[0].ConfiguredIPv4 = ip
	dup := guest(proxmox.LXC, 101, 0, "02:00:00:00:00:02", proxmox.Stopped)
	dup.NICs[0].Key.SourceID = scope.Binding.SourceID
	dup.NICs[0].ConfiguredIPv4 = ip
	for _, tc := range []struct {
		bridge              string
		guests              []proxmox.Guest
		wantMgmt, wantGuest bool
	}{
		{"vmbr0", []proxmox.Guest{lxc}, true, true},
		{"vmbr1", []proxmox.Guest{lxc}, false, true},
		{"vmbr0", []proxmox.Guest{lxc, dup}, true, false},
		{"", []proxmox.Guest{lxc}, false, true},
	} {
		now = now.Add(time.Second)
		inv := proxmox.Inventory{SourceID: scope.Binding.SourceID, Node: scope.Binding.Node, ObservedAt: now,
			Guests: tc.guests, ManagementIPv4: proxmox.ManagementIPv4{Bridge: tc.bridge, Addr: mgmt}}
		if _, err := p.Observe(inv, now); err != nil {
			t.Fatal(err)
		}
		s := p.Snapshot(now)
		if (s.ManagementIPv4 == mgmt) != tc.wantMgmt || s.Slots[0].LogicalClient == nil ||
			(s.Slots[0].LogicalClient.IPv4 == ip) != tc.wantGuest {
			t.Fatal("incorrect management or guest evidence")
		}
	}
	if s := p.Snapshot(now.Add(2 * time.Minute)); s.ManagementIPv4.IsValid() || s.Fresh || len(s.Slots) != 0 {
		t.Fatal("expired addresses survived")
	}
}

func TestCompactGuestIPv4UsesFreshJoinedRouterEvidence(t *testing.T) {
	for _, name := range []string{"valid", "stale", "duplicate IP", "other VLAN", "trunk", "static mismatch", "duplicate static", "router owns wire row"} {
		t.Run(name, func(t *testing.T) {
			preferPVE := name != "router owns wire row"
			c, scopes := dynamicClientFixture(t, preferPVE, "router-a")
			epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
			c.MarkRouterAttempt("router-a")
			c.MarkPVEAttempt()
			now := time.Now()
			ip := netip.MustParseAddr("192.0.2.10")
			row := routerRow(multiMAC, 2)
			row.Client.IPv4 = ip
			rows := []SwitchClientRow{row}
			g := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
			if name == "other VLAN" {
				g.NICs[0].VLAN = 20
			}
			if name == "trunk" {
				g.NICs[0].Trunks = []proxmox.VLANRange{{First: 1, Last: 2}}
			}
			if name == "duplicate IP" {
				dup := routerRow("02:00:00:00:00:10", 3)
				dup.Client.IPv4 = ip
				rows = append(rows, dup)
			}
			var other []proxmox.Guest
			if name == "static mismatch" || name == "duplicate static" {
				g = guest(proxmox.LXC, 100, 0, multiMAC, proxmox.Running)
				g.NICs[0].ConfiguredIPv4 = netip.MustParseAddr("192.0.2.11")
				if name == "duplicate static" {
					g.NICs[0].ConfiguredIPv4 = ip
					dup := guest(proxmox.LXC, 101, 0, "02:00:00:00:00:12", proxmox.Stopped)
					dup.NICs[0].ConfiguredIPv4 = ip
					other = append(other, dup)
				}
			}
			routerAt := now
			if name == "stale" {
				routerAt = now.Add(-15 * time.Second)
			}
			c.ObserveRouter("router-a", epoch, 1, routerAt, rows)
			multiObserve(t, c, 0, multiInv(scopes, 0, now, append([]proxmox.Guest{g}, other...)...))
			s, finish, _ := c.Prepare(0, now)
			defer finish(true)
			client := s.Slots[0].LogicalClient
			if name == "router owns wire row" {
				if client != nil {
					t.Fatal("IPv4 bypassed the logical ownership gate")
				}
				return
			}
			if client == nil || (client.IPv4.IsValid() != (name == "valid")) || (name == "valid" && client.IPv4 != ip) {
				t.Fatal("RouterOS address not isolated to fresh, unique same-VLAN owned guest")
			}
		})
	}
}
