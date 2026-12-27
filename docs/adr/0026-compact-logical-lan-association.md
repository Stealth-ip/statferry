# ADR 0026 — Compact paired gateway logical LAN evidence

**Status:** local implementation, native acceptance pending.

The native controller can associate gateway LAN client counter records with
a downstream logical switch only when the virtual LAN interface and native
network match. An isolated synthetic Network 11.1.61 comparison confirmed
that matching LAN interface names, IPv4 prefix and logical up state can
retain native graph updates without emulating negotiated link speed,
duplex, PHY state, or aggregate LAN counters. This is not evidence that
node-wide Proxmox counters represent routed client traffic.

For the compact paired gateway only, use current automatic RouterOS
bridge discovery and a unique running bridge interface. Read one scoped
address list with the existing verified read-only API session, require
one directly assigned enabled valid IPv4 host prefix and exactly one
matching directly connected active main-table route. Treat missing,
denied, conflicting or stale evidence as unavailable. The observation
is typed, ephemeral and scoped to that source; do not persist it.

When both existing gateway/Flex identities are adopted and the reserved
logical gateway port is unambiguous, describe the same model-supported
logical interface consistently across port, interface, configuration
and network rows. Keep the original adoption/management IP, model,
identity and WAN assignment; use logical up state only, not measured
physical link state or synthetic speed. No client counter publication
or traffic collection is part of this decision. Legacy, gateway-only
and switch-only operation stay unchanged.

The controller's native network configuration is a separate fact; an
inform payload does not prove that the source prefix matches it. A
later client-accounting feature must independently establish the native
association and suppress publication when unknown or contradictory.
The controller must not change source configuration. No additional
source credentials, new config fields, host helper, persistent data
or controller write API is required for this stage.
