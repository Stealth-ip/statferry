# ADR 0021 — Explicit uplink for a bridged RB5009

**Status** — Implemented; physical Layer 2 and Cloud Gateway UI acceptance pending.

## Decision

Extend switch-only mode with an opt-in `switch.uplink` matching an RB5009
factory port identity. The selected physical port must have one enabled,
valid membership in a verified bridge. An optional wired-client bridge
selector must agree with it. The existing complete nine-port inventory
still determines virtual slots independently of active link state.
Reject ambiguous physical identities or memberships and active logical
members on the selected bridge. Take no routing-table evidence in this
path, so neither a management default route through the bridge nor its
absence changes the result. The existing route-based mode is unchanged
when the option is omitted.

Measure physical port counters and sensors as before. Scope downstream
client and neighbor evidence to the selected bridge; do not classify
upstream-learned hosts as downstream clients or infer any peer identity.
Revalidate the selected uplink, bridge, direct members and slot map each
poll. Withdraw port evidence rather than silently changing the layout.
Neither the RouterOS configuration nor existing Flex identity is changed.
The offline check validates syntax; doctor verifies the same live mapping
as startup without inform or adoption.

## Evidence and limits

Loopback TLS RouterOS fixtures and encrypted inform check a renamed SFP
with a bridged management default, copper without a default, all nine port
counters, uplink flags and fields, scoped downstream clients, measurement
withdrawal and recovery when membership disappears, and the previous
routed switch-only path. Startup and doctor both reject incompatible
membership, bridge selection and physical inventory. These tests do not
verify adoption or rendering on a real Cloud Gateway controller.
