# ADR 0023 — Stateless ordered Proxmox logical inventory

**Status:** Accepted for the experimental Proxmox projection. Supersedes
the Proxmox-specific append-only slot and no-client decisions in
[ADR 0022](0022-compiled-in-source-adapters.md). RouterOS behavior, model
profiles and identity bindings are unchanged.

## Context and decision

USL48 is a logical view of the selected node's current inventory, not
a physical managed switch. An append-only 47-slot reservation made the
display progressively empty when guests migrated, disappeared or changed
and required storing guest position metadata. The desired view instead
shows current inventory in numeric VMID/net-index order and uses a
logical wired-client association for eligible configured MACs.

On a complete poll, sort every visible, selected, non-template guest NIC
on an allowed bridge by numerical VMID then interface index. Allocate
the first 47 to copper ports 1–47; copper 48 is the logical host uplink,
SFP 49–52 are unused. Current stopped and uncertain NICs retain positions
in this snapshot, but removed and migrated-away NICs are absent from the
next complete inventory. An explicit source `guest_ids` remains a strict
membership constraint; omitting it permits dynamic ACL-visible inventory.
Overflow is counted rather than silently adding a second device.

No guest position is saved. Keep the existing versioned identity/adoption
record bound to its exact controller, node, source and optional declared
bridge MAC. Earlier slot artifacts are ignored and never rewritten,
deleted or opened. Restart preserves the controller identity while the
current layout is populated anew.

A fresh running configured NIC with a valid unique unicast MAC and no
administrative link-down yields a static logical client row. Duplicate
configured MACs across the whole selected inventory, including stopped and
overflow NICs, and conflicts with self/parent identities are suppressed.
No host-side FDB, SSH, host process, guest shell, new ACL or API is needed.
A logical client is deliberately not a claim that the MAC is learned or
that traffic, physical carrier, physical network association or IP is measured.
The eligible static row also drives logical link-up for port highlighting;
omitted or 0 `link_down` on a confirmed running configured NIC is logically
connected, not measured carrier. Ineligible or ownership-withheld rows
never assert positive link. The UniFi projection can encode this logical
state with nominal 1 GbE on eligible guest slots only for native
highlighting; it is not measured or configured link speed. Uplink speed
and duplex are not inferred.
A singular configured access tag or operator-declared native VLAN is
reflected. Unknown untagged or ambiguous trunk rows use conventional
VLAN 1 solely to encode the logical record.
Existing optional LXC namespace observations remain private diagnostics.

## Traffic and controller semantics

Fresh QEMU TAP byte counts remain measurements for the assigned NIC.
A measured rate requires consecutive same-epoch samples of that NIC in
the *same* virtual slot. Reassignment resets the baseline; no rate is
computed across different occupants. The controller owns its per-port
history and can derive a discontinuity when a slot is reused.

A fresh inventory is required for every logical row. Stopped/uncertain,
disabled, conflicting, removed and stale clients are withdrawn from the
inform, never refreshed using old values. UniFi may retain a previous
client until its own aging timeout. A synthetic native Network 11.1.61
test demonstrated that static MAC rows without positive link state
created the expected wired associations and compacted port labels;
former client records remained visible for at least 30 seconds with
frozen last-seen. There is no controller database or configuration
mutation to force expiration. Native browser rendering is not claimed
from these API observations alone.

See the [Proxmox preflight and configuration guide](../PROXMOX.md) for
scope, compatibility, limitations and experimental deployment.
