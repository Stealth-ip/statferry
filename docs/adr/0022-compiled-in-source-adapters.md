# ADR 0022 — Compiled-in source adapters and UniFi model profiles

**Status** — Accepted design, staged implementation. Legacy compatibility
coverage, the built-in RouterOS registry, built-in model profiles and
opt-in configuration are implemented. Proxmox read-only inventory and
doctor and the USL48 inventory-only projection are implemented with
synthetic verification and a scoped, real-node read-only preflight and
isolated-controller online display. Broader ACL, port-label and real
downstream attachment acceptance remains pending. The Proxmox-specific
append-only slot and client projection decisions below are superseded by
[ADR 0023](0023-stateless-proxmox-logical-inventory.md). Legacy RouterOS
layout and measured attachment rules remain unchanged.

## Context

Today the measured service in `cmd/statferry/main.go` connects RouterOS
polling and discovery directly to its UniFi gateway, companion and
standalone switch modes. The existing telemetry has RouterOS-specific
fields and fixed-size port mappings. The identity store binds a state
directory to one model and controller endpoint. These constraints should
not become a source plugin contract or change for existing installations.

In isolated UniFi OS Server 6.0.24 with Network 11.1.61 (build 38169), a
synthetic USW-48-G2 (`USL48`, reported firmware `7.5.15.17146`) adopted
and reported 48 copper ports and four SFP ports. Three synthetic wired
clients attached to copper ports 1, 2 and 47. With reciprocal LLDP hints
and the downstream switch MAC reported at Flex port 2, the controller
resolved the USW-48 uplink on port 48 to Flex port 2 without duplicating
the clients. This demonstrates one controller/model combination. It does
not establish Proxmox API access, guest activity or physical connectivity.

## Decision

Use compiled-in Go source adapters with explicit registration in the
application. Do not load runtime shared objects or add plugin-specific
containers. Keep a single build, initially with one configured source per
process (a source can feed multiple projections, as a gateway with its
companion already does).

```text
Source adapter -> inventory + observations -> projection and layout
               -> UniFi model profile -> existing inform/adoption transport
```

- **Adapter:** owns the source connection, authentication and fixed
  read-only query set. Polls are bounded, cancellable and use independent
  evidence when part of a read fails. An adapter does not see UniFi model
  codes, controller credentials, state mounts or presentation slots.
- **Normalized inventory and observations:** carry namespaced stable keys
  for source, device and attachment. Keep configuration/inventory
  separate from fresh measurement, including capability, provenance and
  observation time. Distinguish unsupported, unknown, confirmed absent
  and stale from an observed zero. A configured MAC or an upstream MAC
  observation alone does not prove a live downstream attachment. Do not
  make the existing fixed-width `telemetry.Sample` a plugin interface.
- **Projection and layout:** chooses which device and attachment data
  can be expressed by a profile, maps stable attachment keys to slots
  and enforces one active location for a client. No silent reshuffling or
  fallback to guessed links, rates or IPs.
- **Profile:** owns UniFi model identity, firmware metadata, port shapes,
  capabilities, and how confirmed observations (or their withdrawal) are
  expressed in inform. A switch/router profile is independent of the
  source adapter, subject to the evidence each feature needs. Transport
  and per-device adoption sessions remain shared.

## Compatibility and state

Continue to accept the current unversioned YAML, with the same defaults
and `-check`, `-doctor`, SNMP and IPFIX behavior. Existing gateway,
companion and switch-only deployments retain their selected models, MACs,
adoption sessions, confirmed WAN slots and state v1 files. In particular,
`-check` stays offline and `-doctor` never sends inform, adopts or alters
source configuration or persisted state. Do not require users to rewrite
valid legacy config, re-adopt, or copy state to a different model.

Add an explicitly versioned, opt-in configuration for a typed source and
its projections only when the first new profile requires it. Reject unknown
options, mixed schema configurations, conflicting identities and invalid
profile/source pairings. Bind separate state directories to their
controller endpoint, logical projection and model; no automatic rebinding.
Persist only protected adoption state and the minimum stable slot mapping.
Raw inventory, telemetry and evidence expire in memory; no telemetry
history, database or diagnostic dumps of private data.

## Proxmox acceptance target

Start with scoped, verified HTTPS API reads for one selected node and an
explicit bridge allowlist. Use a least-privilege audit token and configured
CA verification; bound requests, timeouts and response sizes. Probe VM
and LXC configuration and running state, not SSH, guest-agent execution
or source mutations. Determine the minimum ACLs through read-only lab
tests and distinguish not-permitted from an empty inventory.

A first USL48 projection reserves copper port 48 for the uplink. Ports
1–47 represent guest NICs; the four SFP slots have no assigned interface.
Use a stable key combining source/cluster, guest kind, VMID and `netN`,
with slots allocated within a node projection. Keep stopped guests'
assignments but withdraw their active attachment. Do not treat a MAC
change as a new guest NIC. Never invent link state, IP addresses or rates.
For migrations, withdraw the old active location before publishing a
confirmed new one; suppress conflicting duplicate MACs. Exceeding 47 guest
NICs produces an explicit diagnostic without renumbering; multi-switch
overflow is a later change. The current PVE-only adapter supplies
configuration and process state, not independent attachment evidence;
thus the projection labels guest ports and withdraws active MAC tables
instead of inventing live clients. The optional explicit parent hint
is one-sided and measured reciprocal topology is not claimed.

## Security and alternatives

All source reads are opt-in, scoped and typed. Credentials stay in
private files; logs omit private identifiers and raw responses. An
adapter may not provision the underlying source from controller messages.
UniFi informs affect only the designated virtual-device sessions; keep
new models on an isolated test site until accepted.

Separate binaries for each ecosystem would duplicate the renderer and
deployment configuration. Runtime Go plugins would tie external builds
to the exact toolchain and add a privileged code-loading surface.
Compiled-in adapters let one container ship a small, reviewable runtime.
Docker integration, if added later, requires a restricted, allowlisted
read API for selected networks. A raw Docker socket is not an acceptable
source, even with a read-only filesystem mount.

See the [roadmap](../../ROADMAP.md#plugin-architecture) for the staged
implementation and acceptance gates.
