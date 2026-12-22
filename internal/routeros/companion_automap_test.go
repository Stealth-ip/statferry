package routeros

import (
	"bufio"
	"fmt"
	"net"
	"net/netip"
	"testing"
	"time"

	"statferry/internal/config"
)

func TestCompanionLANUnresolvedDefaultRoute(t *testing.T) {
	lan := companionLAN{
		ports:   []config.LANPort{{Slot: 4, CounterSource: "explicit"}},
		gateway: []config.Port{{Role: "wan", CounterSource: "copper-wan"}},
	}
	ports := []PhysicalPort{
		{Name: "copper-wan", DefaultName: "ether1"},
		{Name: "automatic", DefaultName: "ether2"},
		{Name: "backup-wan", DefaultName: "ether3"},
	}
	names := map[string]int{"copper-wan": 1, "automatic": 1, "backup-wan": 1, "explicit": 1}
	defaultRoute := netip.MustParsePrefix("0.0.0.0/0")
	for _, tc := range []struct {
		name   string
		routes []activeRoute
	}{
		{name: "missing"},
		{name: "ambiguous default", routes: []activeRoute{
			{defaultRoute, "192.0.2.1%copper-wan"},
			{defaultRoute, "192.0.2.2%backup-wan"},
		}},
		{name: "ambiguous next hop", routes: []activeRoute{
			{defaultRoute, "192.0.2.1%copper-wan,192.0.2.2%backup-wan"},
		}},
	} {
		t.Run(tc.name, func(t *testing.T) {
			// A zero session also verifies that unresolved routing skips the bridge query.
			if got := lan.resolve(session{}, ports, names, tc.routes, "").slots; got != ([8]string{3: "explicit"}) {
				t.Fatalf("slots = %v, want explicit slot only", got)
			}
		})
	}
}

func TestCompanionLANMapsAllFactorySlots(t *testing.T) {
	client, server := net.Pipe()
	defer client.Close()
	defer server.Close()
	deadline := time.Now().Add(2 * time.Second)
	_ = client.SetDeadline(deadline)
	_ = server.SetDeadline(deadline)

	wan := PhysicalPort{Name: "provider", DefaultName: "sfp-sfpplus1"}
	ports := []PhysicalPort{wan}
	names := map[string]int{wan.Name: 1}
	var want [8]string
	for i := range want {
		name := fmt.Sprintf("renamed-%d", i+1)
		want[i] = name
		names[name] = 1
		ports = append(ports, PhysicalPort{Name: name, DefaultName: fmt.Sprintf("ether%d", i+1)})
	}
	result := make(chan error, 1)
	go func() {
		request, err := readSentence(bufio.NewReader(server))
		if err != nil {
			result <- err
			return
		}
		if len(request) != 2 || request[0] != "/interface/bridge/port/print" {
			result <- fmt.Errorf("unexpected membership query %v", request)
			return
		}
		for _, name := range want {
			if err := writeSentence(server, "!re", "=bridge=lan-bridge", "=interface="+name); err != nil {
				result <- err
				return
			}
		}
		result <- writeSentence(server, "!done")
	}()
	lan := companionLAN{gateway: []config.Port{{Role: "wan", CounterSource: wan.Name}}}
	routes := []activeRoute{{netip.MustParsePrefix("0.0.0.0/0"), "192.0.2.1%" + wan.Name}}
	got := lan.resolve(session{conn: client, reader: bufio.NewReader(client)}, ports, names, routes, "lan-bridge").slots
	if err := <-result; err != nil {
		t.Fatal(err)
	}
	if got != want {
		t.Fatalf("slots = %v, want %v", got, want)
	}
}

// Alias resolution is compared by physical source, not by the strings in YAML.
func TestCompanionLANOmitsConflictingExplicitAliases(t *testing.T) {
	lan := companionLAN{
		ports: []config.LANPort{
			{Slot: 4, CounterSource: "renamed"},
			{Slot: 5, CounterSource: "ether2"},
			{Slot: 6, CounterSource: "unrelated"},
			{Slot: 7, CounterSource: "gateway"},
		},
		gateway: []config.Port{{Role: "wan", CounterSource: "ether1"}},
	}
	ports := []PhysicalPort{
		{Name: "gateway", DefaultName: "ether1"},
		{Name: "renamed", DefaultName: "ether2"},
		{Name: "unrelated", DefaultName: "ether3"},
	}
	names := map[string]int{"gateway": 1, "renamed": 1, "unrelated": 1}
	// Automatic mapping must not reuse the ambiguous source in factory slot 2;
	// all other physical sources are already reserved, so no query is needed.
	routes := []activeRoute{{netip.MustParsePrefix("0.0.0.0/0"), "192.0.2.1%gateway"}}
	if got := lan.resolve(session{}, ports, names, routes, "").slots; got != ([8]string{5: "unrelated"}) {
		t.Fatalf("slots = %v, want only the unrelated explicit mapping", got)
	}

	// An exact current name is not an alias even when it is another port's
	// factory name. Both explicit mappings can then be published.
	names["ether2"] = 1
	if got := lan.resolve(session{}, ports, names, routes, "").slots; got != ([8]string{3: "renamed", 4: "ether2", 5: "unrelated"}) {
		t.Fatalf("slots = %v, want both distinct names and the unrelated mapping", got)
	}
}
