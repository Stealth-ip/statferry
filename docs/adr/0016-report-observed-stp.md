# Report observed bridge-port STP state without controls

## Decision

Use the current RouterOS bridge-port monitor for an unambiguous physical LAN
mapping with a confirmed up link, enabled member and bridge, and STP, RSTP,
or MSTP enabled. Resolve a case-insensitively unique member ID in the current
poll, not a saved RouterOS item index. Use a single projected monitor request
with `once` under the normal poll deadline and response limits.

Accept only an active `in-bridge` result with recognized role and both valid
learning and forwarding flags. Root and designated ports can report forwarding
or learning. A confirmed alternate or backup port with both flags false
reports discarding; false flags on their own are insufficient. MSTP supplies
the common-tree view only. See the official
[bridge-port monitor reference](https://manual.mikrotik.com/docs/cli-reference/interface/bridge/port/monitor/).

Report only `port_table[].stp_state` on an adopted device's mapped physical
LAN slot. Do not advertise STP capability, set port configuration, report
per-VLAN state, or invent state on logical, routed, down or unmapped ports.
Use the current fresh snapshot only; an omitted or failed read drops the
STP observation without affecting independent telemetry. No extra setting
or persistent state is introduced.

## Evidence and limits

A synthetic Flex on UniFi OS Server 6.0.24 / Network 11.1.61 displayed its
discarding port's warning in Port Manager without STP capability. Enabling
the capability made unrelated slots appear as STP participants and exposed
controls that StatFerry cannot implement. The STP column is left unavailable.

Go TLS and loopback inform fixtures cover collection, negative evidence and
the resulting read-only port payload. The controller experiment used
synthetic input; it is not a claim about monitor availability or behavior
on every RouterOS build and board.
