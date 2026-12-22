package routeros

import (
	"context"

	"statferry/internal/telemetry"
)

// RouterOS marks an interface it automatically shut down as `disabled`
// (older versions: `disable`). Merely enabling the feature does not
// establish an active fault, and an admin-disabled port is not eligible.
func parseLoopProtection(row map[string]string) bool {
	switch row["loop-protect-status"] {
	case "disabled", "disable":
		return (row["disabled"] == "false" || row["disabled"] == "no") &&
			(row["running"] == "false" || row["running"] == "no")
	default:
		return false
	}
}

func (s session) observeLoopProtection(ctx context.Context, interfaces []telemetry.Interface, inventory []PhysicalPort, names map[string]int, mapping companionResolution, bridge string) {
	if !mapping.wanResolved {
		return
	}
	claims := make(map[string]int, len(mapping.slots))
	for _, name := range mapping.slots {
		claims[name]++
	}
	// A port renamed to another physical port's factory name can match
	// either identity. Do not attach an alarm to such a mapping.
	aliases := make(map[string]string, len(inventory))
	for _, port := range inventory {
		if port.DefaultName != "" && port.DefaultName != port.Name {
			aliases[port.DefaultName] = port.Name
		}
	}
	protected := make(map[string]bool)
	for _, port := range inventory {
		if port.loopProtected && port.LinkState == "down" && !port.IdentityAmbiguous && port.DefaultName != "" &&
			claims[port.Name] == 1 && names[port.Name] == 1 && aliases[port.Name] == "" &&
			(port.DefaultName == port.Name || names[port.DefaultName] == 0) {
			protected[port.Name] = true
		}
	}
	if len(protected) == 0 {
		return
	}
	members := mapping.members
	if members == nil {
		members = s.bridgeMembers(bridge)
	}
	if ctx.Err() != nil {
		return
	}
	for i := range interfaces {
		port := &interfaces[i]
		port.LoopProtected = port.LinkState == telemetry.LinkDown && protected[port.Name] && members[port.Name] == 1
	}
}
