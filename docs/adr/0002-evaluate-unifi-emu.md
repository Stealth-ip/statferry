# ADR 0002 — Evaluate and adapt unifi-emu

**Status** — Wire codec selected in MU-02 and integrated in MU-05. Live
integration remains subject to the checks below.

## Verified upstream snapshot

Reviewed [jamesbraid/unifi-emu at aba0235](https://github.com/jamesbraid/unifi-emu/tree/aba02353ca21efb9bbd94933882db9654a4047fe).
The [license file](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/LICENSE)
contains the MIT license and credits James Braid (2026). The
[Go module](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/go.mod)
declares Go 1.25.0. The
[model catalog](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/model_profiles.json)
lists Gateway Fiber as model `UXGA6AA`, type `uxg`. That entry establishes
a candidate model and port profile for lab validation.

- The root package exposes `New`, `DeviceSpec`, `Emu.Add`, `Start`,
  `State`, `WaitState`, and `Stop`. `DeviceSpec` accepts an explicit
  MAC and serial. The fleet creates fresh in-memory sessions and has neither
  a live telemetry injection hook nor a session restore API.
  See [emu.go](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/emu.go)
  and [device.go](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/device.go).
- The public `inform` package exposes `Descriptor`, `NewSession`,
  `BuildPayload`, `EncodeInform`, and `Apply`. Its session holds adoption
  data in memory, starts with the default adoption key, and expects the caller
  to serialize access. Payload construction supplies synthetic gateway
  statistics. Packet encoding and decoding are also exposed.
  See [session.go](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/inform/session.go)
  and [packet.go](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/inform/packet.go).
- Controller-side adoption automation resides in
  [internal/adopt](https://github.com/jamesbraid/unifi-emu/tree/aba02353ca21efb9bbd94933882db9654a4047fe/internal/adopt)
  and cannot be imported from StatFerry's module. The first lab test uses
  manual adoption through UniFi Network.

## Decision and validation

Reuse the wire codec in `github.com/jamesbraid/unifi-emu/inform` at
`v0.6.1-0.20261127063933-aba02353ca21`. Use `Packet.Encode` and `EncodeGCM`
for outgoing JSON. The pinned `Decode` has no expanded-payload limit.
Use a narrow bounded adaptation of its inbound path before accepting any
controller replies. Bound response bytes and packet lengths before decode,
apply a decoded-byte limit during zlib streaming, and check the Snappy
decoded size before allocating. Reuse the existing packet and crypto
implementation for this adaptation. Exercise both modes and size limits
with fixtures.

StatFerry owns the payload, session and HTTP transport. Build outgoing
telemetry from typed samples and explicit WAN/LAN mappings. Controller
provisioning cannot replace measured fields or mappings. Decode a reply into
a candidate transition and validate its type, values and destination before
committing changes. A controller-supplied URI must match the configured
endpoint. Reject redirects and reset requests. Support the documented key
negotiation paths only within validated session transitions. Atomically
persist the adopted key, negotiated mode, adopted status, configuration
version and controller binding with the synthetic identity. Recovery must
preserve the last valid persisted state after rejected replies or write
failures. Keep router access outside the adapter.

Maintain one project-owned UXG-Fiber profile. Use `UXGA6AA` as the initial
protocol identifier and derive the physical layout from the vendor's
[Gateway Fiber specifications](https://techspecs.ui.com/unifi/cloud-gateways/uxg-fiber).
Verify protocol slot indexing and controller presentation in the lab.
Use configured WAN/LAN roles to derive uplinks. The upstream registry
embeds [controller-derived catalog data](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/registry.go).
Keep that catalog, the fleet, and upstream session behavior outside the
runtime integration.

Preserve the upstream MIT copyright and permission notice with redistributed
codec code or binaries. The `inform` package uses
[`github.com/golang/snappy` v1.0.0](https://github.com/golang/snappy/blob/v1.0.0/LICENSE),
whose BSD 3-Clause notice also applies to binary redistribution. Review the
actual package and container dependencies at release time and reproduce the
applicable notices. Keep module caches and controller assets outside the
runtime image.

## Offline evidence

An isolated module using Go 1.25.14 verified the downloaded modules, ran the
upstream `inform` package tests, and passed synthetic AES-CBC/zlib and
AES-GCM/zlib packet round trips. The smoke test also rejected truncated
packets and a tampered GCM packet. Its test binary cross-compiled for Linux
amd64 and arm64. On both compile targets the only non-standard-library
packages in the codec's dependency graph were `inform` and `snappy`.

Before live integration, test payload ownership, command rejection, bounded
decoding and session restore with fixtures. MU-05 exercises these paths with
a synthetic HTTP controller. Incoming frames are limited to 1 MiB and
expanded payloads to 4 MiB. The adapter requires the reply header MAC to match
the request identity and requires GCM replies after negotiation. With those
checks active and the exact advertised inform URI configured, MU-06 passed
synthetic UXG-Fiber adoption and same-record reconnect on the designated
controller. See the [compatibility matrix](../COMPATIBILITY.md#synthetic-adoption-pilot).

The adapter accepts adoption and session metadata updates. Firmware, tunnel,
reboot, and reset commands return an unsupported reply result. The recorded
controller reached Online with the supported session transitions.
