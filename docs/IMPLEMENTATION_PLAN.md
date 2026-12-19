# Implementation and release plan

The bridge, collectors and integration fixtures are implemented. This page
describes how to validate changes; it is not a backlog of past experiments.

## Test matrix

| Area | Evidence |
| --- | --- |
| RouterOS and configuration | A restricted API-SSL account, verified CA and endpoint, fixed read operations, and actionable errors for invalid mounts or config. |
| Gateway and companion | Fresh adoption and reconnect to the same records; correct WAN and LAN slot counters; no duplicated physical port. |
| Current telemetry | Independent RouterOS brackets for direction, rates, health, and optional SFP and PoE readings. Omit unavailable values. |
| Faults | A resource read rejection does not discard available independent telemetry. Transport failure, router restart and controller loss recover without inventing rates. |
| Packaging | Exact OCI index and platform manifests, relevant notices, and native startup/signal/state checks on claimed architectures. |
| Rollback | Restore the prior known-good lab image and compatible protected state; confirm device identity and advancing telemetry. |

See [testing](TESTING.md) for procedures, [compatibility](COMPATIBILITY.md)
for evidence boundaries, and the [public release checklist](PUBLIC_RELEASE.md)
before tagging. Follow the [roadmap](../ROADMAP.md) for deferred work.
