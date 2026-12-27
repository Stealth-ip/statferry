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
	for _, name := range []string{"valid", "stale", "duplicate IP", "untagged", "declared native", "native mismatch", "explicit tag wins", "other VLAN", "trunk", "static mismatch", "duplicate static", "router owns wire row"} {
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
			row.Client.VLAN = 40
			rows := []SwitchClientRow{row}
			g := guest(proxmox.QEMU, 100, 0, multiMAC, proxmox.Running)
			g.NICs[0].VLAN = 40
			if name == "untagged" {
				g.NICs[0].VLAN = 0
				row.Client.VLAN = 1
				rows[0] = row
			}
			if name == "declared native" || name == "native mismatch" || name == "explicit tag wins" {
				g.NICs[0].NativeVLAN = 20
				if name != "explicit tag wins" {
					g.NICs[0].VLAN = 0
				}
				if name == "declared native" {
					row.Client.VLAN = 20
					rows[0] = row
				}
			}
			if name == "other VLAN" {
				g.NICs[0].VLAN = 20
			}
			if name == "trunk" {
				g.NICs[0].NativeVLAN = 40
				g.NICs[0].Trunks = []proxmox.VLANRange{{First: 1, Last: 2}}
			}
			if name == "duplicate IP" {
				dup := routerRow("02:00:00:00:00:10", 3)
				dup.Client.IPv4 = ip
				dup.Client.VLAN = row.Client.VLAN
				rows = append(rows, dup)
			}
			var other []proxmox.Guest
			if name == "static mismatch" || name == "duplicate static" {
				g = guest(proxmox.LXC, 100, 0, multiMAC, proxmox.Running)
				g.NICs[0].ConfiguredIPv4 = netip.MustParseAddr("192.0.2.11")
				g.NICs[0].VLAN = 40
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
			wantIP := name == "valid" || name == "declared native" || name == "explicit tag wins"
			if client == nil || client.IPv4.IsValid() != wantIP || wantIP && (client.IPv4 != ip || client.VLAN != row.Client.VLAN) {
				t.Fatal("RouterOS address not isolated to fresh, unique same-VLAN owned guest")
			}
		})
	}
}

func TestPVEAddressConflictsIncludeEveryFreshClaim(t *testing.T) {
	for _, name := range []string{"consistent", "same-node management collision", "other-node management collision", "other-node overflow stopped collision", "router duplicate across slots", "router guest contradiction", "router management contradiction", "stale duplicate"} {
		t.Run(name, func(t *testing.T) {
			c, scopes := dynamicClientFixture(t, true, "router-a")
			epoch := registerRouter(t, c, "router-a", "02:00:00:00:09:01")
			c.MarkRouterAttempt("router-a")
			c.MarkPVEAttempt()

			now := time.Now()
			mgmt := netip.MustParseAddr("192.0.2.10")
			ip := netip.MustParseAddr("192.0.2.20")
			otherIP := netip.MustParseAddr("192.0.2.30")
			first := guest(proxmox.LXC, 100, 0, multiMAC, proxmox.Running)
			first.NICs[0].ConfiguredIPv4 = ip
			a := multiInv(scopes, 0, now, first)
			a.ManagementIPv4 = proxmox.ManagementIPv4{Bridge: "vmbr0", Addr: mgmt}
			b := multiInv(scopes, 1, now)
			var routerRows []SwitchClientRow
			wantMgmt, wantGuest := true, true
			switch name {
			case "same-node management collision":
				a.Guests[0].NICs[0].ConfiguredIPv4 = mgmt
				wantMgmt, wantGuest = false, false
			case "other-node management collision":
				b.ManagementIPv4 = proxmox.ManagementIPv4{Bridge: "vmbr0", Addr: ip}
				wantGuest = false
			case "other-node overflow stopped collision", "stale duplicate":
				for j := range 49 {
					g := guest(proxmox.LXC, 200+j, 0, "", proxmox.Stopped)
					if j == 48 {
						g.NICs[0].MAC = "02:00:00:00:00:41"
						g.NICs[0].ConfiguredIPv4 = ip
					}
					b.Guests = append(b.Guests, g)
				}
				if name == "stale duplicate" {
					b.ObservedAt = now.Add(-11 * time.Second)
				} else {
					wantGuest = false
				}
				b = multiInv(scopes, 1, b.ObservedAt, b.Guests...)
			case "router duplicate across slots":
				for i, mac := range []string{"02:00:00:00:00:42", "02:00:00:00:00:43"} {
					row := routerRow(mac, i+2)
					row.Client.IPv4 = ip
					routerRows = append(routerRows, row)
				}
				wantGuest = false
			case "router guest contradiction":
				row := routerRow(multiMAC, 2)
				row.Client.IPv4 = otherIP
				routerRows = append(routerRows, row)
				wantGuest = false
			case "router management contradiction":
				row := routerRow(scopes[0].KnownMAC, 2)
				row.Client.IPv4 = otherIP
				routerRows = append(routerRows, row)
				wantMgmt = false
			}
			c.ObserveRouter("router-a", epoch, 1, now, routerRows)
			multiObserve(t, c, 1, b)
			multiObserve(t, c, 0, a)

			d := c.Discovery(0, now)
			s, finish, _ := c.Prepare(0, now)
			defer finish(true)
			if (d.ManagementIPv4 == mgmt) != wantMgmt || (s.ManagementIPv4 == mgmt) != wantMgmt {
				t.Fatal("incorrect discovery/adopted management address conflict suppression")
			}
			if len(s.Slots) != 1 || s.Slots[0].LogicalClient == nil ||
				(s.Slots[0].LogicalClient.IPv4.IsValid()) != wantGuest {
				t.Fatal("IP ambiguity was not isolated from logical port ownership")
			}
		})
	}
}
