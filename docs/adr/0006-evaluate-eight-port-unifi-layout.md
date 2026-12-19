# ADR 0006 — Use a companion for individual LAN ports

**Status** — Historical design decision. The current companion is Flex
2.5G 8 PoE, not Lite 8 PoE.

The original goal was to show separate physical LAN accounting points
alongside WAN telemetry without replacing the router. An early Lite
companion pilot demonstrated distinct port measurements, but did not
establish current controller support or a reliable topology edge.

Keep the gateway and companion independent: distinct identities and state
volumes, measured counters from their matching RouterOS sources, and no
duplicate accounting. The gateway can serve a gateway-only case without the
companion. Treat the link between the two views as logical, not a measured
physical speed. See [configuration](../CONFIGURATION.md#optional-flex-companion)
and [factory-name mapping](0012-map-rb5009-companion-lan-ports.md).
