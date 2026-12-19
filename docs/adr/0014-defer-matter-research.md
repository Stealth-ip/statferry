# ADR 0014 — Defer Matter integration

**Status** — Deferred.

## Lab observations

On 2026-12-19, UniFi Network 11.1.61 was installed on self-hosted UniFi OS
Server 6 in an isolated lab. The Matter controller process was running.
The installed frontend contained Settings → Matter and the commissioning
UI. The observed frontend selector for the menu and controls explicitly
excluded UniFi OS Server based on the host console type. The adopted UXG
model did not determine that selection.

The evidence came from inspecting the installed frontend and the running
process. A browser session was unavailable, so rendering was unverified
and no pairing was attempted.

Ubiquiti lists a Cloud Gateway running UniFi OS 6.0.10 or newer, enabled
mDNS, and IPv6 on the network hosting the Thread border routers as
prerequisites for native Matter Thread device monitoring.
[UniFi Network 11.0.97 release notes](https://community.ui.com/releases/UniFi-Network-Application-11-0-97/15662d06-8122-44e2-a1ba-af5d71b8a045)

## Decision

Defer Matter integration. StatFerry v1 has no Matter dependency. Do not
spoof the console type, implement Matter control, or change production
systems for this research.

## Possible future client enrichment

An untested fallback is to passively observe operational DNS-SD
(`_matter._tcp`) on the same network segment. Use an observation only to
enrich an already known Wi-Fi or Ethernet client with a unique match, and
only if the UniFi UI exposes a supported field for the enrichment.

Do not infer Online status from discovery, map a Thread accessory to a
border router's MAC address, collect fabric secrets, or make cross-VLAN
changes.
