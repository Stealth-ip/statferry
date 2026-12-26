package proxmox

import (
	"encoding/json"
	"errors"
	"testing"
)

func TestCurrentNetworkConfigurations(t *testing.T) {
	for _, tt := range []struct {
		value string
		kind  GuestKind
		ok    bool
		mac   string
	}{
		{"virtio=02:00:00:00:00:01,bridge=vmbr0,tag=3,trunks=4-7;10", QEMU, true, "02:00:00:00:00:01"},
		{"model=virtio,macaddr=02:00:00:00:00:02,bridge=vmbr0", QEMU, true, "02:00:00:00:00:02"},
		{"virtio,bridge=vmbr0", QEMU, true, ""},
		{"eth0,bridge=vmbr0,hwaddr=02:00:00:00:00:03,type=veth", LXC, true, "02:00:00:00:00:03"},
		{"virtio=02:00:00:00:00:01,bridge=vmbr0,bridge=vmbr1", QEMU, false, ""},
		{"virtio=02:00:00:00:00:01,bridge=vmbr0,tag=4095", QEMU, false, ""},
		{"virtio=02:00:00:00:00:01,bridge=vmbr0,trunks=4-7;6", QEMU, false, ""},
		{"virtio=ff:ff:ff:ff:ff:ff,bridge=vmbr0", QEMU, false, ""},
		{"virtio=02:00:00:00:00:01,bridge=vmbr0,macaddr=02:00:00:00:00:02", QEMU, false, ""},
	} {
		nic, keep, err := parseNIC(tt.value, NICKey{SourceID: "lab-source", Kind: tt.kind, VMID: 100, Index: 1}, []string{"vmbr0"})
		if tt.ok {
			if !keep || err != nil || nic.MAC != tt.mac {
				t.Fatalf("valid config rejected: %v", err)
			}
		} else if !errors.Is(err, ErrResponse) {
			t.Fatal("invalid config accepted")
		}
	}
	for _, raw := range []string{`{"net0":"virtio=02:00:00:00:00:01,bridge=vmbr0","net0":"virtio=02:00:00:00:00:02,bridge=vmbr0"}`, `{"net01":"virtio=02:00:00:00:00:01,bridge=vmbr0"}`, `{"net1":[]}`} {
		if _, _, _, err := parseConfig(json.RawMessage(raw), "lab-source", QEMU, 100, []string{"vmbr0"}); !errors.Is(err, ErrResponse) {
			t.Fatal("malformed netN accepted")
		}
	}
}
