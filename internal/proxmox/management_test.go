package proxmox

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"
)

func TestManagementIPv4BridgeConfig(t *testing.T) {
	for _, tc := range []struct{ name, raw, want string }{
		{"linux", `{"type":"bridge","method":"static","cidr":"192.0.2.22/24","address":"192.0.2.22"}`, "192.0.2.22"},
		{"ovs", `{"type":"OVSBridge","method":"static","cidr":"192.0.2.23/24","iface":"vmbr0"}`, "192.0.2.23"},
		{"mismatch", `{"type":"bridge","method":"static","cidr":"192.0.2.22/24","address":"192.0.2.24"}`, ""},
		{"other bridge", `{"type":"bridge","method":"static","cidr":"192.0.2.22/24","iface":"vmbr1"}`, ""},
		{"ambiguous", `{"type":"bridge","method":"static","cidr":"192.0.2.22/24","cidr":"192.0.2.23/24"}`, ""},
		{"dhcp", `{"type":"bridge","method":"dhcp","cidr":"192.0.2.22/24"}`, ""},
		{"not bridge", `{"type":"eth","method":"static","cidr":"192.0.2.22/24"}`, ""},
		{"subnet", `{"type":"bridge","method":"static","cidr":"192.0.2.0/24"}`, ""},
		{"broadcast", `{"type":"bridge","method":"static","cidr":"192.0.2.255/24"}`, ""},
		{"IPv6", `{"type":"bridge","method":"static","cidr":"2001:db8::22/64"}`, ""},
	} {
		t.Run(tc.name, func(t *testing.T) {
			ip := parseManagementIPv4(json.RawMessage(tc.raw), "vmbr0")
			if tc.want == "" && ip.IsValid() || tc.want != "" && ip.String() != tc.want {
				t.Fatal("incorrect configured bridge IPv4")
			}
		})
	}
}

func TestManagementIPv4OptionalDeniedOrUnscoped(t *testing.T) {
	for _, scoped := range []bool{true, false} {
		t.Run(fmt.Sprint(scoped), func(t *testing.T) {
			hit := make(chan bool, 1)
			responses := fixtureResponses()
			settings, polling := fixture(t, func(w http.ResponseWriter, r *http.Request) {
				if r.URL.Path == nodePath+"/network/vmbr0" {
					hit <- true
					w.WriteHeader(http.StatusForbidden)
					return
				}
				if value, ok := responses[r.URL.RequestURI()]; ok {
					fmt.Fprintf(w, `{"data":%s}`, value)
					return
				}
				t.Error("unapproved request")
				w.WriteHeader(http.StatusNotFound)
			})
			if !scoped {
				settings.Bridges = []string{"vmbr0", "vmbr1"}
			}
			a, err := New("lab-source", settings, polling)
			if err != nil {
				t.Fatal(err)
			}
			defer a.Close()
			inv, err := a.Poll(t.Context())
			if err != nil || inv.ManagementIPv4.Addr.IsValid() || len(inv.Guests) != 3 || (len(hit) == 1) != scoped {
				t.Fatal("optional management address affected required inventory or exceeded bridge scope")
			}
		})
	}
}

func TestConfiguredIPv4OnlyForScopedStaticLXC(t *testing.T) {
	for _, tc := range []struct {
		kind         GuestKind
		config, want string
	}{
		{LXC, "name=eth0,bridge=vmbr0,hwaddr=02:00:00:00:00:10,ip=192.0.2.22/24", "192.0.2.22"},
		{LXC, "name=eth0,bridge=vmbr0,hwaddr=02:00:00:00:00:10,ip=dhcp", ""},
		{LXC, "name=eth0,bridge=vmbr0,hwaddr=02:00:00:00:00:10,ip=manual", ""},
		{LXC, "name=eth0,bridge=vmbr0,hwaddr=02:00:00:00:00:10,ip=192.0.2.22/24,trunks=20", "192.0.2.22"},
		{LXC, "name=eth0,bridge=vmbr0,ip=192.0.2.22/24", ""},
		{QEMU, "virtio=02:00:00:00:00:10,bridge=vmbr0,ip=192.0.2.22/24", ""},
	} {
		nic, keep, err := parseNIC(tc.config, NICKey{SourceID: "source", Kind: tc.kind, VMID: 100}, []string{"vmbr0"})
		if err != nil || !keep || tc.want == "" && nic.ConfiguredIPv4.IsValid() || tc.want != "" && nic.ConfiguredIPv4.String() != tc.want {
			t.Fatal("static IPv4 escaped NIC scope or was lost")
		}
	}
}
