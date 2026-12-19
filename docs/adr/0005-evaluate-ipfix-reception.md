# ADR 0005 — Optional IPFIX reception

**Status** — Accepted for MU-18 as a diagnostic.

## Context

RouterOS Traffic Flow can export an IPFIX view of flows accounted for by the
router. This covers a different observation point from API-SSL interface
counters. FastTrack and hardware forwarding can bypass the flow exporter.
Inspecting packets on RouterOS itself can change the forwarding path. See
the [Traffic Flow manual](https://manual.mikrotik.com/docs/diagnostics-monitoring-and-troubleshooting/traffic-flow/)
and [RouterOS packet flow](https://manual.mikrotik.com/docs/firewall-and-quality-of-service/packet-flow-in-routeros/).

## Decision

Start a passive UDP listener in the measured StatFerry process only when
configured. The operator configures the RouterOS exporter separately.
Require a literal IPv4 listener and restrict parsing to the configured IPv4
exporter source. Source filtering is an isolation aid. IPFIX over this UDP
path provides neither peer authentication nor encryption.

Decode version 10 fixed-length data using scoped, expiring templates. Track
at most 64 definitions by source UDP port, observation domain and template
ID across one configured exporter. Limit datagrams to 8192 bytes and
supported templates to 64 fields. Require the four standard information
elements `octetDeltaCount`, `packetDeltaCount`, `ingressInterface`, and
`egressInterface`. Other field values are skipped. Options, variable-length
layouts and unrecognized template IDs do not supply observations. No
additional module or catalog data is required. See [RFC 7011](https://www.rfc-editor.org/rfc/rfc7011.html)
and the [IANA information-element registry](https://www.iana.org/assignments/ipfix/ipfix.xhtml).

An operator maps confirmed export indices to existing port slots. Aggregate
observed flow-record, packet and IP-octet deltas by ordered pair of mapped
slots and count observations with unmapped indices separately. Publish only
30-second aggregate log windows and the final partial window on shutdown.
The windows are based on collector arrival, so an expired flow can include
packets from earlier windows. Raw datagrams are transient and the process
does not persist endpoint fields or send flow data to the controller.
API-SSL retains responsibility for bridge telemetry, including all live port
counters and resource readings.

## Consequences

IPFIX can describe flow coverage for a verified lab observation point.
It supplies approximate observations rather than an audit trail. UDP can
lose, duplicate or reorder packets. A definition expires 15 minutes after
reception and older export times are ignored after a template update.
Datagrams with the same export second can still be ambiguous after a
template change. Scope findings to the exporting version, selected
interfaces and forwarding mode. Keep firewall policy and IPFIX reception
on the isolated management path. See the [operator guide](../DEVELOPMENT.md#optional-ipfix-observation).
