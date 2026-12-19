# ADR 0008 — UniFi controller support for StatFerry v1

**Status** — Accepted. Live validation of the new minimum is pending.

StatFerry v1 targets UniFi OS Server 6 or newer and UniFi Network 11 or
newer. Validate each release on a dedicated non-production site and record
the exact controller versions. The earlier results for Network 10.x remain
part of the compatibility record.

The service exchanges device informs with its configured endpoint and
persists the negotiated session for the adopted device. Keep these session
transitions and telemetry mappings. Their compatibility depends on the
controller's actual device exchange. The Dashboard and statistics APIs are
read separately for lab acceptance and are outside the service's runtime
configuration.

Verify existing gateway and switch records, fresh heartbeats, current WAN
counters and wired clients after updating the lab. Treat the controller's
declared statistics engine and the availability of WAN history as separate
observations. Acceptance of WAN history requires matching chart or export
buckets against independent WAN counter measurements. Missing data and
explicit zeros have different meanings.
