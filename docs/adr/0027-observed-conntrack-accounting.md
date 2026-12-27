# ADR 0027 — Read-only sampled connection accounting

**Status:** experimental local source and delta core. Native LAN proof,
runtime activation and wire publication intentionally blocked.

Network 11.1.61 mixed adopted gateway sites calculate client/device
graph updates from gateway LAN client cumulative byte counters in
synthetic tests, not from downstream switch counters alone. A real
read-only RouterOS API-SSL controlled TCP download established exact
source/reply counters on one IPv4 SNAT flow. The separate source-address,
source-port, destination-address and destination-port fields were
required; combined address:port filters did not match. This is not
evidence of full per-client history, FastTrack handling, or actual WAN
physical NIC rates.

The only proposed config option is a compact version 3 RouterOS
gateway source with a paired companion and explicit native FDB scope:

```yaml
sources:
  router:
    kind: routeros
    mode: gateway
    # Existing endpoint, CA and auth fields are unchanged.
    companion:
      identity_mac: '02:00:00:00:00:31'
      wired_clients: {untagged_vlan: 1}
    client_accounting: conntrack-observed
```

The option is omitted by default and is invalid for standalone gateway,
switch-only, legacy and other source types. This staged code accepts
the option but intentionally performs no connection-table requests or
counter publication in the service or doctor. Both report inactive
until independent authenticated native LAN configuration matching is
implemented and accepted. Do not deploy this experimental feature as
a working client-traffic bridge.

## Scoped source

Use current compact paired bridge/FDB and unique reachable IPv4 main-table
ARP evidence for each exact native-VLAN client, never a configured guest
IP or DHCP assignment alone. Conflicting, stale or duplicate evidence
does not establish a binding. Require verified DHCP WAN lease, one
connected main LAN route and the unique active default WAN interface.
A distinct verified API-SSL session has an existing 2 MiB transport
budget and a bounded polling deadline. Before and after, require
explicit inactive FastTrack scalar state, unchanged FastTrack counters,
zero exact count-only FastTrack/HW-offloaded connections, and global
connection count at most 4096. Max 128 eligible bindings and 512 scoped
records; take exact count-only before each scoped per-IP/protocol query.
Abort on more records than counted, malformed replies, denial or
unsupported evidence. Never query an unfiltered connection table
for records. Reconfirm the eligible ARP binding, WAN lease, current
route set and uptime; do not log raw flow records.

Only confirmed replied TCP/UDP SNAT, no DNAT, offload, helper, dying,
expected or marked connection, and zero individual FastTrack counters
are eligible. Original source must equal the known client IP; original
destination must match reply source, and translated reply destination
must equal the verified WAN lease address. Unique longest-prefix active
main-table route must resolve to the mapped WAN. This is conservative
source-side evidence, not proof of all routing policy or total traffic.
Unsupported fields or ambiguous route/identity cause non-publication.

## Ephemeral delta core

A process-keyed HMAC of the connection identifier and original/reply
tuples is retained only in memory with current counters and typed
binding; raw remote addresses/ports are not retained by the tracker,
logged, sent to UniFi, or persisted. Compare only adjacent complete
samples with unchanged route/address scope and client attachment,
nondecreasing source uptime and consistent nondecreasing packet/byte
counters. New flows establish a baseline; disappeared or short-lived
flows may not be counted. A gap, rejected observation, reset, changed
binding or ambiguous record cannot generate a delta. Measured zero is
only returned when a comparable flow exists. No sampled delta is
presented as a complete historical client counter. Exact tuple and
identifier reuse could still be indistinguishable; no connection
generation token is known. This is observed sampled traffic, not a
billing/forensic accounting system.

Do not use Proxmox node-wide physical NIC counters as routed per-MAC
bytes. Never enable RouterOS tracking features, add firewall rules,
disable FastTrack, change a network, or install a host helper to make
this source work. Retain existing ownership rules. Further work must
prove the authenticated controller-native matching LAN association
before any sampling is activated or client counters can be emitted.

Protocol references: [RouterOS connection tracking](https://manual.mikrotik.com/docs/firewall-and-quality-of-service/connection-tracking/),
[connection CLI properties](https://manual.mikrotik.com/docs/cli-reference/ip/firewall/connection/).
