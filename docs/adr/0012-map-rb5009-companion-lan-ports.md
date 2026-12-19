# ADR 0012 — Map RB5009 companion LAN ports

**Status** — Accepted.

Measured companion mode requests the RouterOS board name. On RB5009
UG and UPr boards, the collector maps Ethernet factory names
`ether1` through `ether8` to matching Flex slots. The current RouterOS
name joins counter, negotiated link, PoE and wired-client observations.
The collector shares one Ethernet inventory for these joins on the RB5009.

Automatic mapping requires an unambiguous physical identity and a single
eligible bridge-port membership. If wired-client collection specifies a
bridge, that bridge supplies the membership scope. The configured WAN
sources and the single active IPv4 default route in the main table must
resolve to physical interfaces. A WAN path can pass through a VLAN or
PPPoE client. Missing routing, conflicting memberships, and unsupported
underlays leave automatic slots without measurements.

Explicit mappings reserve their slots and sources. The exact current name
takes precedence over an unambiguous factory-name alias on the RB5009.
After resolving aliases, conflicting explicit companion slots are left
unmapped and reserved; a gateway source takes precedence over a companion
claim. Resolved WAN sources are excluded from the companion. Other boards retain
their explicitly configured behavior. The gateway mappings and PoE profile
rules retain their existing inputs.
