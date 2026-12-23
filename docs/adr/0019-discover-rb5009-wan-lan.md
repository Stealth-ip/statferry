# ADR 0019 — Discover the RB5009 WAN and LAN bridge

**Status** — Accepted for development on main; not part of v0.1.0-rc.2.

## Decision

A measured configuration without gateway port entries requests read-only
discovery over the same verified API-SSL transport. A complete active
IPv4 main route response must contain one default with a unique current
interface name and one supported RB5009 physical Ethernet underlay.
VLAN and PPPoE parent chains are followed only when the rows are valid,
acyclic and unique. An unresolved or bridged WAN is not classified.
Ethernet factory names, bridge-port rows and a confirmed bridge inventory
determine one eligible LAN bridge with direct physical members; mixed
logical/physical bridge membership is outside the conservative auto profile
to avoid overlapping accounting sources. A manually selected wired-client
bridge can resolve an otherwise ambiguous bridge choice.

The gateway uses the routing interface as its accounting source, and
gateway-only mode uses the selected bridge aggregate for LAN. With a
Flex companion, the existing factory-name mapper uses the discovered
bridge as membership scope and does not add duplicate gateway LAN
accounting. Physical/link/sensor fields still require separate measured
evidence. Client reporting remains explicit and never infers an untagged
VLAN. A nonempty gateway map keeps the original explicit semantics.

Mapping is resolved before inform startup and revalidated from current
poll evidence. WAN and bridge selection are fixed within one process;
if missing or changed, the poll withdraws port evidence and resets the
affected rate baselines rather than silently selecting another route.
Independent device resource data remain available.

The existing controller-confirmed virtual WAN slot is authoritative.
Fresh automatic adoption starts with the conventional slot 5 and records
only that virtual-layout proof tied to the synthetic identity, under the
existing identity directory lock and with owner-only permissions. The
proof is separate from identity.json to preserve its schema. Explicit
mode invalidates it. An adopted identity without either confirmed
controller slot or default-layout proof must retain explicit port
configuration. No discovered source names, bridge names, or telemetry are
persisted. A reserved logical uplink is never displaced.

## Evidence and limits

The offline check does not reach RouterOS or UniFi. Auto mapping is
RB5009-specific; other models and ambiguous topology need explicit maps.
A VLAN/PPPoE route does not imply a physical SFP measurement. The native
UI, physical SFP/PoE hardware and RouterOS API responses on a populated
RB5009 require isolated hardware acceptance; fixture evidence alone does
not establish that claim.
