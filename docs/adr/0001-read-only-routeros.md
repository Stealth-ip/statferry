# ADR 0001 — Read-only RouterOS telemetry

**Status** — Accepted for the MVP design.

## Context

RouterOS owns routing and device configuration. Adoption gives the UniFi
controller an identity it can send provisioning and management messages to.
Forwarding those messages to a router would give a second control plane
authority over the network.

## Decision

Use the RouterOS 7 binary API over verified TLS. Give the collector a dedicated
lab account with a custom group limited to `read` and `api`, subject to
verification on the target build. Expose a fixed allowlist of read commands and
permitted arguments. Prefer projected fields over broad configuration reads.
The adapter handles UniFi messages locally and has no RouterOS command
interface. Provisioning and firmware actions must never cross that boundary.

The collector implements the narrow RouterOS 7 framing and password login
subset using Go's standard library. It limits the response bytes, sentences,
and words before allocating. The evaluated Go RouterOS client allocates
words from peer-declared lengths. Keeping the smaller framing implementation
also leaves the collector without a general-purpose command API.
See the [RouterOS API wire reference](https://manual.mikrotik.com/docs/developer-guides/api/)
and the [evaluated client reader](https://github.com/go-routeros/routeros/blob/v3.0.1/proto/reader.go).

## Consequences

StatFerry can report measured state. RouterOS administration and any optional
exporter setup remain operator tasks. A controller UI may still offer actions
that the bridge cannot honor. Test for prohibited requests using the fake
collector and verify the lab router configuration remains unchanged. See the
[security design](../SECURITY.md) and [test plan](../TESTING.md).
