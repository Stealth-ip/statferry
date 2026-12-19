# ADR 0007 — Publish wired clients from bridge hosts

## Status

Opt-in experimental implementation. Native Clients, Port Manager Connection,
and Topology validation remain open for T12.

## Decision

When `companion.wired_clients` is configured, finish the standard measured
poll with two read-only projections on the same bounded API-SSL session.
Reuse `/interface/ethernet/print` to verify that learned interfaces are up
and physical. Send `/interface/bridge/host/print` with `bridge`,
`on-interface`, `mac-address`, `vid`, `dynamic`, `local`, `disabled`, and
`invalid`. Keep dynamic, non-local unicast observations from the configured
bridge. Discard ambiguous locations and VLANs for the same MAC within the
bridge and deduplicate identical observations. Use the projected VLAN ID
when present. Map an absent or zero VLAN ID only with an explicitly configured
untagged VLAN. [RouterOS bridge hosts table](https://help.mikrotik.com/docs/spaces/ROS/pages/328068/Bridging%2Band%2BSwitching#BridgingandSwitching-HostsTable).

Include rows only on exact mapped, up Lite 8 PoE LAN slots. Use the
controller-tested `port_table[].mac_table` shape with the observed `mac`
and `vlan`, `static: false`, and `age: 0` for a learned entry present in the
current poll. The latter represents a sampled forwarding entry. RouterOS
does not supply the time of the client's last packet in this projection.
Send an explicit empty array for configured ports with no fresh client
evidence. Retain the standard telemetry and polling status if an optional
request fails. Keep the feature off by default.

A mapped physical LAN port may also carry a directly routed IPv4 subnet.
On each poll, a reachable ARP entry in the main VRF can publish a routed
client if a valid connected prefix matches and RouterOS names the port as
both the configured and actual interface. Conflicting ARP associations and
MAC addresses claimed by bridge forwarding data are excluded. Routed
entries carry the observed IP and VLAN 0 in the companion inform. A later
poll without reachable evidence withdraws the entry from the inform.
DHCP alone supplies no routed presence evidence. Existing manual LAN
mappings may specify routed ports outside the bridge.

## Consequences

The forwarding table locates a client through an Ethernet port, including
paths through a downstream switch. This scope establishes forwarding evidence.
Remote ports, direct attachment, and client traffic remain outside these
observations. With an explicit untagged VLAN, the measured poll adds an IPv4
address to an existing MAC row on that VLAN when reachable ARP on the same
bridge in VRF main establishes an unambiguous binding. A current DHCP lease
can also establish the address when its active server is bound to the same
bridge and an agreeing ARP entry confirms the MAC, address, and VRF. A
permanent ARP entry alone is insufficient. ARP failure, stale ARP without
a matching lease, and conflicting assignments leave the bridge MAC and
port evidence available.
Client MAC addresses, VLAN IDs, and those IPv4 addresses leave the collector
in the companion inform to its bound controller. Keep them out of adoption
state and logs.

On Network 10.5.67 (build 35187), `stat/sta` showed one synthetic wired client
on the reported slot and updated the slot after a move. Its `last_seen` froze
when empty arrays replaced the entry and it disappeared after 304.5 to 308.6
seconds in the timed trial. RouterOS applies its own aging first, so an
entry can remain present on the router after traffic stops. The UniFi
interval was measured from the first accepted clear after the probe stopped
refreshing the entry. See the
[compatibility evidence](../COMPATIBILITY.md#unifi-companion-wired-client-informs).

Fixtures exercise the fixed query, single shared poll, optional failure,
source ambiguity, filtering, and positive and empty informs. Validate the
RouterOS projection on the designated CHR and verify native presentation in
an isolated controller site before expanding the compatibility claim.
