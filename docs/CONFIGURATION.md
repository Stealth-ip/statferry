# Optional configuration

Start with the [gateway quick start](../README.md#quick-start). Enable or
validate one optional feature at a time in the test site.

## WAN telemetry

With one mapped WAN in measured mode, StatFerry automatically discovers
enabled RouterOS ICMP Netwatch probes. It uses the unique active longest-prefix
IPv4 route in the main table to check that each target uses the mapped WAN.
Blank and ordinary comments work. Existing `wan_monitor.comment` and
`wan_monitor.target` values remain accepted in YAML and have no effect on
discovery. There is no primary probe.

Each target uses its own Netwatch interval and counters. StatFerry reports
RTT after a fresh completion with replies and availability after at least three
observed completion intervals. Startup, host changes, counter resets and gaps
in sampling require fresh evidence. A changed target warms up independently.
Routes through other interfaces, duplicate targets and probes without usable
measurements are excluded. Scoped hosts and routing outside the IPv4 main table
are outside this measurement path.

Per-target availability is sent in the detailed monitor list. The alerting
list carries measured passing targets, or measured failures once every eligible
target has a fresh failure. This keeps a mixed result from being treated as a
WAN-wide failure. The WAN uptime field reflects the observed span with fresh
passing probes. During startup, StatFerry waits for enough reachability evidence
because UniFi labels an SLA object without uptime as down. Interface link state
comes from RouterOS interface telemetry.

StatFerry automatically reports the active SFP WAN's media, negotiated
speed and duplex, plus the available optical receive and transmit power
(dBm), module temperature (°C), and vendor. The existing WAN counter source
must match the single active IPv4 default route in the RouterOS main table,
and the Ethernet inventory and monitor must confirm the physical link.
Missing optical readings are omitted from the inform for that poll.

`report_wan_media: true` also enables physical reporting for copper WANs
and omits unconfirmed link properties from the WAN port row. WAN counters
are collected independently. `routeros.port_speed` controls optional
negotiated speed and duplex reporting for other mapped ports.

When StatFerry confirms a single active SFP WAN, an adopted Gateway Fiber
on Network 11 can offer the SFP WAN port in Internet Settings, provided the
virtual port layout supports it. Select the port for WAN1 in Network to
change the assignment. StatFerry saves the virtual slot and controller
configuration version together and continues to read the same RouterOS
interface. The saved assignment survives restarts and missed polls. A LAN
slot or the reserved Flex uplink cannot be assigned to WAN.
The legacy `unifi.virtual_wan_reassignment` YAML key is accepted for
compatibility and its value has no effect.

Set `report_wan_lease: true` at the top level to include the currently bound
IPv4 DHCP lease for a single mapped WAN in adopted gateway informs. The
controller receives the assigned address, which may be private or shared
address space. StatFerry makes no public egress lookup.

StatFerry can report the network operator for the first two mapped WAN ports
from a bundled IPv4-to-ASN snapshot. Automatic lookup requires one active
default route in RouterOS's main table and one public DHCP address on the
route's mapped, up interface. Private, CGNAT, special-purpose, ambiguous and
unknown addresses leave the automatic name unset. Lookup stays local and
works with `report_wan_lease` disabled.

Set `isp_name` on a mapped WAN port to give UniFi a manual name or a
subscriber-facing brand. This value takes precedence over the technical AS
description from the snapshot. The inform carries the name through the
existing `geo_info.<WAN group>.isp_name` field. ASN stays local and logo
selection is controller-dependent.
See the [snapshot and inform details](adr/0013-resolve-wan-operator-offline.md).

## Optional Flex companion

The optional Flex 2.5G 8 PoE companion represents up to eight Ethernet LAN ports
alongside the existing UXG-Fiber. In a test deployment, keep the current
`routeros` and `unifi` settings, make `ports` WAN-only, and add `companion`.
On an identified RB5009, you can omit `companion.ports`. StatFerry fills
empty Flex slots 1–8 from the corresponding RouterOS Ethernet `default-name`
(`ether1`–`ether8`). It requires bridge membership and a resolvable active
IPv4 default route in the main table. When `wired_clients.bridge` is set,
automatic mapping requires membership in that bridge. Configured WAN
interfaces and the resolved WAN path are excluded. Unresolved or conflicting
discovery leaves automatic slots without measurements.

Explicit companion mappings take precedence for their slots. If two explicit
slots resolve to the same physical Ethernet port, StatFerry leaves both
conflicting slots without measurements rather than duplicating counters or
clients. Use `-inspect-ports` to identify each physical LAN interface. On an RB5009,
a `counter_source` can also use an unambiguous Ethernet `default-name`
when no interface has that exact current name. Other boards use explicit
mappings. The following example specifies all eight slots manually.

With the existing `rb5009upr-48v` PoE profile, the adopted Flex reports the
PoE-Out limit in whole watts for the RB5009 indoor board's active power input.
The budget requires a fresh poll that identifies one energized input and
returns its per-input PoE-Out limit.

```yaml
ports:
  - {slot: 5, role: wan, counter_source: wan-test}
companion:
  state_dir: /var/lib/statferry-lan
  ports:
    - {slot: 1, counter_source: lan-test-8}
    - {slot: 2, counter_source: lan-test-1}
    - {slot: 3, counter_source: lan-test-2}
    - {slot: 4, counter_source: lan-test-3}
    - {slot: 5, counter_source: lan-test-4}
    - {slot: 6, counter_source: lan-test-5}
    - {slot: 7, counter_source: lan-test-6}
    - {slot: 8, counter_source: lan-test-7}
```

Build a local image with this feature, create a dedicated Docker volume with
`docker volume create statferry-lan-state`, and add the following mount to
the run command while retaining the existing gateway volume and inform URL.

```sh
--mount type=volume,src=statferry-lan-state,dst=/var/lib/statferry-lan
```

Once the gateway is back Online, adopt the pending Flex 2.5G 8 PoE in the same
test site. When replacing a Lite 8 PoE, use a separate Flex companion volume
and keep the gateway volume and existing WAN mapping. Retain the Lite volume
and its configuration for rollback. The optional logical uplink uses gateway
position 6 and the SFP+ side of the Flex combo uplink. The configured link
describes topology and does not report measured uplink speed.

This is a measured-mode experiment. The shared-poll mapping and independent
sessions have fixture coverage. Controller adoption and display with this
runtime and physical end-to-end validation are tracked in
[ADR 0006](adr/0006-evaluate-eight-port-unifi-layout.md).

The gateway and companion are a logical representation of the same router:

```text
RouterOS API-SSL -> StatFerry -> UniFi test site
                                |- UXG-Fiber: WAN and router health
                                `- Flex 2.5G 8 PoE: individual LAN ports
```

## Optional wired-client publication

To send learned wired-client MAC addresses and VLAN IDs to the test site,
add the following optional section under `companion` in measured mode.

```yaml
  wired_clients:
    bridge: bridge-test
    untagged_vlan: 1
```

Use the name of the bridge that owns the mapped physical LAN ports. Set
`untagged_vlan` only when entries without a VLAN ID belong to that VLAN in
the test site. Without a fallback, StatFerry skips such entries. A learned
forwarding path can pass through another switch. RouterOS applies its own
aging to these entries before StatFerry can observe their removal. Once
StatFerry clears an entry, UniFi also applies its own retention. Network
10.5.67 kept a synthetic client active in its API for about five minutes
after clearing. Native Clients and Connection display depend on the controller build.
For a client already present in the forwarding table, StatFerry can include
an IPv4 address from matching, unambiguous RouterOS DHCP or ARP evidence.
For a mapped routed LAN port, StatFerry publishes a client only when the
current poll has a reachable neighbor on the directly connected subnet.
A permanent ARP entry or a DHCP lease alone does not prove that a client is
active. StatFerry does not keep a history of these observations. See
[ADR 0007](adr/0007-publish-wired-clients-from-bridge-hosts.md).
