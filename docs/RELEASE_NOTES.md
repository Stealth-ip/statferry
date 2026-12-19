# Release notes

## Unreleased

There is no public release or supported public container tag yet. Build a
local image using the [quick start](../README.md#quick-start).

The first public candidate targets RouterOS 7 and self-hosted UniFi OS
Server 6 / UniFi Network 11. It includes a virtual UXG-Fiber with live
telemetry and an optional Flex 2.5G 8 PoE companion. On an identified
RB5009 the companion can map LAN ports by factory interface name. WAN SLA,
SFP observations, available PoE telemetry, wired-client reporting and offline
ISP name lookup depend on current RouterOS data and the controller's display.

We are not claiming compatibility with every controller build, historical
WAN charts, per-client throughput, Matter or Thread support. For the
verification boundary and gates, see [compatibility](COMPATIBILITY.md)
and the [public release checklist](PUBLIC_RELEASE.md).

When cutting the first candidate, record the exact source revision, OCI
index digest, platform manifests, lab matrix and known limitations here.
