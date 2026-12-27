package proxmox

import (
	"bytes"
	"crypto/sha256"
	"encoding/json"
	"net"
	"slices"
	"strconv"
	"strings"
)

// Parse only current netN, template and lock. All other guest config, including
// disk paths, cloud-init settings and SSH keys, is discarded.
func parseConfig(raw json.RawMessage, sourceID string, kind GuestKind, vmid int, bridges []string) ([]NIC, bool, bool, error) {
	d := json.NewDecoder(bytes.NewReader(raw))
	start, err := d.Token()
	if err != nil || start != json.Delim('{') {
		return nil, false, false, ErrResponse
	}
	var nics []NIC
	seen := map[string]bool{}
	template, locked := false, false
	for d.More() {
		t, err := d.Token()
		key, ok := t.(string)
		if err != nil || !ok || seen[key] {
			return nil, false, false, ErrResponse
		}
		seen[key] = true
		var value json.RawMessage
		if d.Decode(&value) != nil {
			return nil, false, false, ErrResponse
		}
		switch key {
		case "template":
			var flag apiBool
			if json.Unmarshal(value, &flag) != nil {
				return nil, false, false, ErrResponse
			}
			template = bool(flag)
		case "lock":
			var lock string
			if json.Unmarshal(value, &lock) != nil {
				return nil, false, false, ErrResponse
			}
			locked = lock != ""
		default:
			if !strings.HasPrefix(key, "net") || len(key) <= 3 || key[3] < '0' || key[3] > '9' {
				continue
			}
			i, err := strconv.Atoi(key[3:])
			if err != nil || i < 0 || i > 255 || strconv.Itoa(i) != key[3:] {
				return nil, false, false, ErrResponse
			}
			var property string
			if json.Unmarshal(value, &property) != nil || property == "" {
				return nil, false, false, ErrResponse
			}
			nic, keep, err := parseNIC(property, NICKey{sourceID, kind, vmid, i}, bridges)
			if err != nil {
				return nil, false, false, err
			}
			if keep {
				nics = append(nics, nic)
			}
		}
	}
	if end, err := d.Token(); err != nil || end != json.Delim('}') {
		return nil, false, false, ErrResponse
	}
	slices.SortFunc(nics, func(a, b NIC) int { return a.Key.Index - b.Key.Index })
	return nics, template, locked, nil
}

func parseNIC(raw string, key NICKey, bridges []string) (NIC, bool, error) {
	if len(raw) > 4096 {
		return NIC{}, false, ErrResponse
	}
	props := map[string]string{}
	for i, part := range strings.Split(raw, ",") {
		k, v, ok := strings.Cut(part, "=")
		if !ok && i == 0 {
			if key.Kind == QEMU {
				k, v, ok = "model", part, true
			} else if key.Kind == LXC {
				k, v, ok = "name", part, true
			}
		}
		if !ok || k == "" || v == "" {
			return NIC{}, false, ErrResponse
		}
		if _, exists := props[k]; exists {
			return NIC{}, false, ErrResponse
		}
		props[k] = v
	}
	bridge := props["bridge"]
	if !slices.Contains(bridges, bridge) {
		return NIC{}, false, nil
	}
	nic := NIC{Key: key, Bridge: bridge, ConfigFingerprint: sha256.Sum256([]byte(raw))}
	mac := props["hwaddr"]
	if key.Kind == QEMU {
		if mac != "" {
			return NIC{}, false, ErrResponse
		}
		mac = props["macaddr"]
		model := props["model"]
		for _, alias := range []string{"virtio", "e1000", "e1000e", "rtl8139", "vmxnet3", "ne2k_pci", "pcnet", "ne2k_isa", "i82551", "i82557b", "i82559er", "igb"} {
			if value, ok := props[alias]; ok {
				if mac != "" || model != "" {
					return NIC{}, false, ErrResponse
				}
				mac, model = value, alias
			}
		}
		if model == "" {
			return NIC{}, false, ErrResponse
		}
	} else if props["name"] == "" || props["type"] != "" && props["type"] != "veth" {
		return NIC{}, false, ErrResponse
	}

	if mac != "" {
		address, err := net.ParseMAC(mac)
		if err != nil || len(address) != 6 || address[0]&1 != 0 || address.String() == "00:00:00:00:00:00" {
			return NIC{}, false, ErrResponse
		}
		nic.MAC = address.String()
	}
	if value, ok := props["tag"]; ok {
		id, err := vlan(value)
		if err != nil {
			return NIC{}, false, err
		}
		nic.VLAN = id
	}
	if value, ok := props["trunks"]; ok {
		for _, part := range strings.Split(value, ";") {
			first, last, hasRange := strings.Cut(part, "-")
			start, err := vlan(first)
			if err != nil {
				return NIC{}, false, err
			}
			end := start
			if hasRange {
				end, err = vlan(last)
				if err != nil || end < start {
					return NIC{}, false, ErrResponse
				}
			}
			nic.Trunks = append(nic.Trunks, VLANRange{First: start, Last: end})
		}
		slices.SortFunc(nic.Trunks, func(a, b VLANRange) int { return a.First - b.First })
		for i := 1; i < len(nic.Trunks); i++ {
			if nic.Trunks[i-1].Last >= nic.Trunks[i].First {
				return NIC{}, false, ErrResponse
			}
		}
	}
	if value, ok := props["link_down"]; ok {
		if value != "0" && value != "1" {
			return NIC{}, false, ErrResponse
		}
		nic.AdministrativelyDown = value == "1"
	}
	if key.Kind == LXC && nic.MAC != "" && len(nic.Trunks) == 0 {
		nic.ConfiguredIPv4 = staticIPv4(props["ip"])
	}
	return nic, true, nil
}
func vlan(value string) (int, error) {
	id, err := strconv.Atoi(value)
	if err != nil || id < 1 || id > 4094 {
		return 0, ErrResponse
	}
	return id, nil
}
