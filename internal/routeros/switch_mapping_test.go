package routeros

import (
	"fmt"
	"testing"
)

func TestSwitchPhysicalLayout(t *testing.T) {
	var ports []PhysicalPort
	names := map[string]int{}
	for i := 1; i <= 8; i++ {
		factory := fmt.Sprintf("ether%d", i)
		name := factory
		if i == 3 {
			name = "renamed"
		}
		ports = append(ports, PhysicalPort{Name: name, DefaultName: factory})
		names[name] = 1
	}
	ports = append(ports, PhysicalPort{Name: "provider", DefaultName: "sfp-sfpplus1"})
	names["provider"] = 1
	m := AutoMapping{switchSlots: switchPhysicalSlots(ports, names), wanFactory: "sfp-sfpplus1"}
	got, up, err := m.SwitchLayout()
	if err != nil || len(got) != 9 || up != 10 || got[2].CounterSource != "renamed" || got[8].Slot != 10 {
		t.Fatalf("layout %v uplink %d error %v", got, up, err)
	}
	m.wanFactory = "ether3"
	if _, up, err = m.SwitchLayout(); err != nil || up != 3 {
		t.Fatal("copper uplink not resolved")
	}
	for _, tc := range []struct {
		ports []PhysicalPort
		alias bool
	}{
		{ports[:8], false}, {append(append([]PhysicalPort{}, ports...), ports[2]), false}, {ports, true},
	} {
		if tc.alias {
			names["ether3"] = 1
		}
		m.switchSlots = switchPhysicalSlots(tc.ports, names)
		if _, _, err = m.SwitchLayout(); err == nil {
			t.Fatal("partial or ambiguous inventory accepted")
		}
	}
}
