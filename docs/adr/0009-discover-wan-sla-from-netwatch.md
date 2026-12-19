# ADR 0009 — Discover WAN SLA from Netwatch

**Status** — Accepted.

With exactly one mapped WAN, the measured bridge collects the enabled IPv4
ICMP Netwatch probes whose unambiguous longest-prefix route in the main table
resolves to that interface. A gateway with multiple next hops is ambiguous
even when its last hop uses the mapped WAN. Probe identity is the RouterOS entry ID and
current host. A host or interval change rebaselines only that entry's counters.
The legacy YAML fields are accepted for existing installations. Probe selection
and classification are independent of comments and legacy YAML.

Report RTT from fresh replies and availability from a bounded window of test
counter deltas. Failed probes with measured availability remain in the detailed
monitor list. UniFi's alerting list only includes observations with measured
availability. While there is a passing or unresolved target, only passing
observations can enter the alerting list. When every eligible target has a
confirmed fresh failure, the alerting list may include those failures. Link
state is collected separately from the WAN interface. UniFi Network 11.1.61
uses the WAN uptime field to label the SLA state. Report that field from the
observed span of fresh passing completions across the eligible set. Suppress
the SLA object while the aggregate is unknown because the controller would
otherwise display it as down. There is no primary target.

An isolated lab verification used UniFi OS Server 6.0.24 and UniFi Network 11.1.61
build 38169 with a loopback API-SSL fixture and the existing adopted UXG-Fiber
identity. The right SLA endpoint showed both passing probes and kept its Up
state when one failed. The failed target remained in the device's detailed
monitor list with its measured availability. The left aggregated dashboard
endpoint surfaced the Cloudflare service latency when that target responded.
This check did not establish live Dashboard Throughput rates or real RouterOS
compatibility.
