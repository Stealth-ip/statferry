# Release notes

## [v0.1.0-rc.1](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.1)

First experimental prerelease of StatFerry for RouterOS 7 and self-hosted UniFi OS
Server 6 / UniFi Network 11. StatFerry presents read-only RouterOS telemetry
through a virtual UXG-Fiber gateway and optional Flex 2.5G 8 PoE companion.

- Live WAN/LAN port telemetry, traffic counters, device health and uptime.
- Automatic LAN port mapping for identified RB5009 devices, with manual
  overrides available when needed.
- Optional SFP and PoE observations, Netwatch SLA probes, wired-client
  observations and offline ISP name lookup when the relevant RouterOS data
  is available. The controller determines how these are displayed.
- Docker image for Linux amd64 and arm64; see the pinned digest in
  [Quick start](../README.md#quick-start).

### Validation and limitations

The candidate was exercised on RouterOS CHR 7.24.7 with self-hosted UniFi OS
Server 6.0.24 and UniFi Network 11.1.61 (build 38169) on Linux amd64. Fresh
adoption, reconnect with persistent identities and upgrade of an existing pair
passed. Rollback to the prior lab image and the return to the candidate also passed,
with persistent identities, the existing logical uplink and advancing counters.

The arm64 image was built and pulled successfully but was not run on native
arm64 in this validation. Physical SFP and PoE, fresh logical uplink rendering,
wired-client display, SLA visualization and ISP logo rendering were not
validated in this lab run. Historical WAN charts, per-client throughput, Matter
and Thread are not release features or claims of compatibility.

For exact image identity, tested scope and remaining limitations see the
[release candidate record](RELEASE_CANDIDATE.md) and
[compatibility matrix](COMPATIBILITY.md).
