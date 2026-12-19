# ADR 0004 — Optional SNMP interface counter comparison

**Status** — Accepted for the MU-17 diagnostic. RouterOS API-SSL remains the
authoritative source for bridge telemetry.

## Context

RouterOS implements the IF-MIB high-capacity interface counters. Its CLI can
show the counter OIDs and their current `ifIndex` for a named interface.
An interface might have a different index after reinitialization. Counter
semantics also depend on the physical or logical interface selected and its
accounting layer. See [RFC 2863](https://www.rfc-editor.org/rfc/rfc2863) and
the [RouterOS SNMP manual](https://manual.mikrotik.com/docs/diagnostics-monitoring-and-troubleshooting/snmp/).

## Decision

Provide a one-shot, explicit comparison mode in the bridge binary. The
operator selects the SNMP endpoint on the same lab router as the API endpoint
and supplies exact `ifIndex` mappings for the configured counter sources being
compared. Authenticate and encrypt the SNMP session with dedicated SNMPv3 USM
credentials. Use SHA-256 by default and support explicit SHA-1 configuration
for older lab builds. Both profiles require AES privacy. See MikroTik's
[current manual](https://manual.mikrotik.com/docs/diagnostics-monitoring-and-troubleshooting/snmp/)
and [older SNMP reference](https://help.mikrotik.com/docs/spaces/ROS/pages/8978519/SNMP).
Use a fixed GET of `ifName`, `ifHCInOctets`, and `ifHCOutOctets`
per selected index. Require an authenticated and encrypted response with the
expected objects, the configured interface name, and both `Counter64` values.
Set a deadline for the entire SNMP observation.

Bracket the SNMP read with two successful API reads. Compare RX and TX
independently, using the inclusive API range for each direction. An out-of-range
value, counter decrease or missing observation makes the comparison fail.
Keep the timestamped sources separate. Emit slot numbers and counter results
without emitting the target, interface names or SNMP credentials. The normal
bridge poller uses only API-SSL for its samples and rates.

Pin GoSNMP `v1.47.0` at `dd424be13a915ccf1d1604673c8061c66161b05c`.
The client uses its SNMPv3 USM, connected UDP, `Connect`, `Get`, and `Close`
APIs. The versioned license covers GoSNMP under BSD-2-Clause terms and the
incorporated Go ASN.1 code under BSD-3-Clause terms. Both notices ship with
the binary distribution. See the [pinned source](https://github.com/gosnmp/gosnmp/tree/v1.47.0)
and [license](https://github.com/gosnmp/gosnmp/blob/v1.47.0/LICENSE).

## Consequences

The diagnostic covers current interface totals for explicitly mapped sources.
Counter continuity, per-client attribution, topology and forwarding-mode
coverage require separate evidence. The bridge derives
its link state, CPU, RAM, uptime, and all controller telemetry from the API
path. Operators manage the isolated lab SNMP service and recheck mappings
after configuration changes or device restarts. See the
[configuration](../DEVELOPMENT.md#optional-snmp-comparison) and
[compatibility notes](../COMPATIBILITY.md#optional-snmp-counter-comparison).
