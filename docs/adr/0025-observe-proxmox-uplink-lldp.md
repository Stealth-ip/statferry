# 0025: Observe a Proxmox uplink without host logins

Status: Proposed

## Context

A Proxmox switch projection has no native PVE neighbor API. Explicit
child-side hints and a controller's existing forwarding tables do not
prove the physical remote port. A switch can reuse one opaque MAC port ID
and carry its port number only in the description. PVE's regular guest
inventory interval is also longer than a useful observation cutoff.

## Decision

Keep LLDP opt-in for a bound compact Proxmox node on a single direct
physical member of a Linux bridge. Use its read-only network inventory to
verify configured membership, and a separate TLS-verified, fixed HTTPS
node_exporter textfile request for the local lldpd observation. No PVE
credentials reach this separate origin. The optional host reader checks
kernel bridge membership and writes a minimal gauge atomically. Pending
PVE network configuration cannot override kernel member observations. No SSH,
packet privileges for the reader, remote commands, or network configuration
writes are introduced. Use a separate bounded poll and discard observations
after 20 seconds without a fresh host inspection. Let lldpd age actual
wire frames; its change-age field is not receipt time.

A configured observer is authoritative for that optional outgoing edge:
if unavailable, ambiguous or in conflict with a manual hint, suppress the
row. Leave existing hint-only configurations unchanged. Preserve the
observed opaque remote port ID and description; do not synthesize a
controller-owned remote port index or physical link speed.

## Verification boundary

Fixtures can prove validation, expiry, fallback rules, and encoded inform
fields. A native UniFi lab must separately validate the displayed parent and
remote port; its inference is not controlled by StatFerry.
