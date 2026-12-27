# Roadmap

## Published

- Experimental prereleases RC1, RC2 and RC3 are published with immutable
  Linux amd64 and arm64 GHCR images. RC2 introduced observed LLDP and
  cumulative packet, error and drop counters.
- RC3 adds read-only STP observations, Flex device temperature, observed
  RB5009 Loop Protect shutdowns, automatic WAN/LAN mapping for eligible
  RB5009 devices, preflight diagnostics, and the Compose quick start.
  RC3 has an actual RB5009 preflight and real amd64 Compose validation
  using loopback protocol fixtures. See [release notes](docs/RELEASE_NOTES.md)
  for version-specific evidence and limits.

- v0.1.0 is published with switch-only RB5009 mode, ISP ASN metadata,
  virtual Flex firmware metadata and version logging. The physical RB5009
  switch-only deployment restored Wi-Fi rates. See [release notes](docs/RELEASE_NOTES.md#v010).

## Unreleased v0.2.0-rc.2 candidate

- Post-RC1 paired gateway/Flex and two real PVE nodes passed isolated
  amd64 adoption, restart, rollback and restore checks with preserved
  identities. WAN and logical guest link API evidence passed.
  Native arm64 runtime and real guest start/stop/migration remain unverified.
- A scoped operator snapshot confirmed logical guest highlights and IPv4
  display. One-shot actual LLDP observations established both physical
  PVE upstream Mini ports; continuous discovery is not established.
- Optional native PVE node-wide counters require only the audited API,
  not a persistent helper or external metrics service. PVE-only native
  graph rates work. **Release blocker:** mixed UXG-Fiber + Flex + PVE
  native PVE DL/UL remains zero despite valid counters on the inform
  wire. Resolve and validate before promoting RC2.
  Isolated synthetic tests found the controller can consume client-direction
  cumulative counters from a correctly associated logical gateway LAN.
  The LAN association itself needs current logical up evidence, not
  fabricated PHY data. The compact paired LAN association is a first
  step; safe real per-client accounting, controller network verification
  and mixed native acceptance are still required. Do not label node-wide
  PVE aggregate counters as routed per-MAC traffic.
- Keep stable, latest and RC1 unchanged. See
  [unreleased candidate notes](docs/RELEASE_NOTES.md#unreleased-v020-rc2-candidate).

## Next: expand validation

- Exercise the exact stable image on an isolated real UniFi test site:
  gateway/companion fresh adoption, restart, and upgrade/rollback with
  protected state and preserved identities. Confirm native arm64 runtime
  separately.
- Compare independent readings for physical WAN, LAN, PoE, SFP and wired
  clients against the UniFi UI. Confirm missing or ambiguous discovery
  evidence never selects a different WAN silently.
- Verify actual LLDP and STP behavior where safe, and continue to distinguish
  physical observations from synthetic controller evidence. Do not induce a
  loop or disable connectivity on live equipment.
- Follow the [release checklist](docs/PUBLIC_RELEASE.md) for the exact
  verified source, OCI index and both platform artifacts. Future stable releases
  require separate approval.

## Plugin architecture

Design: [ADR 0022](docs/adr/0022-compiled-in-source-adapters.md). Each
stage has a separate review and does not change a production deployment.

1. **Legacy baseline (implemented).** Characterize the existing gateway with
   or without Flex and switch-only behavior with unchanged config and v1 adoption
   records. Pin the saved WAN slot, port/client layout, observed zero
   versus withdrawn values, and offline check/read-only doctor.
2. **Built-in source registry (implemented).** Extract RouterOS construction
   behind a model-independent adapter/capability boundary while preserving
   legacy defaults, startup, diagnostics, API-SSL query allowlists, and SNMP/IPFIX behavior. Pass the baseline
   on both source outages and controller outages without readoption. Keep the
   existing projection-specific collector capability as a compatibility seam;
   introduce normalized inventory and observations with later steps.
3. **UniFi model profiles (implemented).** Separate UXGA6AA, USWED37 and
   USL48 port and firmware metadata from source adapters. The strict
   opt-in configuration binds one source and projection to a dedicated
   state directory. Existing configuration and adoption records are unchanged.
4. **Proxmox read-only inventory (implemented, scoped real verification).**
   Add scoped node and bridge selection, current VM/LXC config and status
   acquisition, and doctor diagnostics. Verified TLS, GET-only and bounded
   inventory; minimum audit privileges checked against upstream APIs.
   Scoped PVE 9 preflight passed on two real nodes; this does not establish
   all guest or API permissions. See [preflight](docs/PROXMOX.md).
5. **Proxmox switch projection (implemented, isolated verification).**
   Assign up to 47 current NICs in numerical VMID/net order plus copper
   uplink 48 on USL48. Persist identity/adoption only; compact after
   complete inventory changes. Render eligible running configured MACs
   as logical inventory clients, not learned forwarding evidence. Suppress
   stopped/disabled/conflicting clients and withdraw stale observations.
   See [ADR 0023](docs/adr/0023-stateless-proxmox-logical-inventory.md).
6. **Multi-host coordinator (implemented, synthetic and scoped real validation).**
   Opt-in PVE-only version 3, independent per-node sessions, shared
   current ownership validation and acknowledged migration handoff.
   Preserve version 2 identity bindings and stateless ordered slots.
   See [ADR 0024](docs/adr/0024-coordinate-proxmox-instances.md).
7. **Isolated controller acceptance (partial real acceptance).** Two
   scoped PVE nodes and one real RB5009 gateway remained Online together
   with preserved identities, four exact logical client slots and measured
   QEMU/WAN counters. Reordered inventory, VLANs, start/stop, migration,
   outage recovery and physical parent ports still require further real
   acceptance; do not infer them from inventory.

## Compact configuration evolution

1. **Implemented:** strict compact v3 schema with shared controller,
   named sources and generic mounted-file auth.
2. **Implemented:** read-only Proxmox automatic discovery with exact
   node audit scope and independent reconciliation.
3. **Implemented:** independent mixed RouterOS and Proxmox runtime in
   one process, including source-only `-doctor`.
4. **Implemented:** opt-in cross-source logical ownership coordination.
5. **Implemented:** explicit offline compatible-state/adoption import,
   fixture-tested without touching the old stores. Scoped real combined
   telemetry and identity reconnect are verified; actual import/cutover
   and broader lifecycle/physical topology acceptance remain separate.

6. **Implemented (post-RC1):** explicit paired gateway/LAN companion,
   independent identity and exact client ownership, plus offline fixture
   for preserving an unchanged gateway while replacing generated PVE
   identities. Actual native physical topology after cutover remains
   unverified; no inferred parent port is published.

See [compact configuration preview](docs/COMPACT_CONFIG.md).

## Later

- **TP-Link:** evaluate one specific model and firmware using the
  observations supported by SNMPv3 or Omada.
- **Docker:** evaluate a restricted read API for selected networks,
  without granting broad access to the Docker socket.
- Improve topology and supported model mappings where observations are
  reliable; do not guess links, online state or unsupported port layouts.
- Track historical WAN charts separately from live counters and rates.
- Keep optional collectors and per-client reporting scoped to observable data.
- Matter and Thread integration is [deferred](docs/adr/0014-defer-matter-research.md).

See the [test plan](docs/TESTING.md) and [compatibility matrix](docs/COMPATIBILITY.md).
