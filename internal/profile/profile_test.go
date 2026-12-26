package profile

import (
	"fmt"
	"testing"
)

func TestBuiltInGeometry(t *testing.T) {
	for _, tt := range []struct {
		model, firmware string
		count, uplink   int
	}{
		{GatewayFiber, "6.0.19.36570", 7, 6},
		{Flex25G8PoE, "7.4.12.1073", 10, 10},
		{Switch48G2, "7.5.15.17146", 52, 48},
	} {
		t.Run(tt.model, func(t *testing.T) {
			p, ok := Lookup(tt.model)
			if !ok || p.Code != tt.model || p.Display == "" || p.Firmware != tt.firmware ||
				p.PortCount != tt.count || p.LogicalUplink != tt.uplink {
				t.Fatalf("unexpected built-in profile: %+v", p)
			}
			for slot := 1; slot <= p.PortCount; slot++ {
				port, ok := p.Port(slot)
				if !ok || port.Slot != slot || port.Interface != fmt.Sprintf("eth%d", slot-1) || port.Label != fmt.Sprintf("Port %d", slot) {
					t.Fatalf("wrong port %d: %+v", slot, port)
				}
				switch p.Code {
				case GatewayFiber:
					if p.CopperWAN != 5 || p.SFPWAN != 7 || (slot == 6 || slot == 7) && port.Media != "SFP+" {
						t.Fatal("gateway WAN and peer geometry changed")
					}
				case Flex25G8PoE:
					wantRole, wantMedia, wantPoE := Access, "2.5GbE", 7
					switch slot {
					case 9:
						wantRole, wantMedia, wantPoE = AlternateCombo, "10GbE", 0
					case 10:
						wantRole, wantMedia, wantPoE = Uplink, "SFP+", 0
					}
					if port.Role != wantRole || port.Media != wantMedia || port.PoECaps != wantPoE {
						t.Fatalf("wrong Flex port %d: %+v", slot, port)
					}
				case Switch48G2:
					wantRole, wantMedia := Access, "GE"
					switch {
					case slot == 48:
						wantRole = Uplink
					case slot > 48:
						wantRole, wantMedia = Unassigned, "SFP"
					}
					if port.Role != wantRole || port.Media != wantMedia || port.PoECaps != 0 {
						t.Fatalf("wrong USL48 port %d: %+v", slot, port)
					}
				}
			}
			for _, slot := range []int{-1, 0, p.PortCount + 1} {
				if _, ok := p.Port(slot); ok {
					t.Fatalf("out-of-range port %d accepted", slot)
				}
			}
		})
	}
	if _, ok := Lookup("unknown"); ok {
		t.Fatal("unknown model fell back to a built-in profile")
	}
}
