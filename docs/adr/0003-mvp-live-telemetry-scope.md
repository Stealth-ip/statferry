# ADR 0003 — MVP live telemetry scope

**Status** — Accepted for the proposed v0.1.0 MVP.

## Context

The isolated CHR and UniFi lab confirmed read-only collection, UXG-Fiber
adoption, and live WAN/LAN telemetry on native amd64 and arm64.
UniFi Network 10.5.67 displayed live per-port rates and counters after the
port-rate fix. Its historical site report continued to record zero WAN bytes
during sustained traffic, including the controlled next-hop experiment.
See the [release-candidate evidence](../RELEASE_CANDIDATE.md).

## Decision

The MVP covers live WAN/LAN RX/TX totals and rates, observed link state, CPU,
RAM and uptime, and reconnect to the same adopted record. Apply T06 and T08
to that scope and the tested CHR and UniFi versions. Defer historical WAN
charts in UniFi. Preserve their partial test results in the acceptance report.
Keep T09, the upgrade and rollback check, as a separate release gate.

The OCI images from the port-rate follow-up were the first verified MVP
artifacts. They correspond to source revision `29083f4` and remain the
tested rollback baseline. On 2026-12-02, the StatFerry archive from
`bc1d33d` superseded them as the internal v0.1.0 candidate after T06 and T08
passed on both native architectures and T09 passed on native amd64.
See the [upgrade and rollback record](../RELEASE_NOTES.md#statferry-upgrade-and-rollback).
DHCP and ARP belong to the client visibility phase. Physical RB5009
validation follows a separate compatibility track.

## Consequences

The [MVP release notes](../RELEASE_NOTES.md) identify the verified lab tuple,
artifact digests, and limitations. Compatibility claims are specific to that
tuple. The broader historical WAN investigation retains its own evidence and
can resume when a suitable control is available.
