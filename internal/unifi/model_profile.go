package unifi

import "statferry/internal/profile"

func applyModelProfile(fields map[string]any, model profile.Model) {
	fields["model_display"], fields["version"] = model.Display, model.Firmware
}

// modelPortRow deliberately includes only static geometry. A configured
// uplink position is not evidence of a link, traffic or a downstream client.
func modelPortRow(port profile.Port, uplink int) map[string]any {
	return map[string]any{
		"ifname": port.Interface, "name": port.Label, "port_idx": port.Slot,
		"media": port.Media, "is_uplink": port.Slot == uplink,
	}
}
