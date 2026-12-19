# ADR 0003 — Scope live telemetry separately from history

**Status** — Accepted.

The minimum useful gateway view shows current WAN and LAN counters, live
rates, link state and available router health. Historical traffic reporting
is a separate controller capability and is not implied by working live
rates. Missing observations must not turn into zero counters or synthetic
rates.

Validate identity persistence and the measured path with the actual
candidate. Keep historical compatibility evidence distinct from current
release claims. See [compatibility](../COMPATIBILITY.md) and the
[release checklist](../PUBLIC_RELEASE.md).
