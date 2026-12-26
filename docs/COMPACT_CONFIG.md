# Compact version 3 configuration (offline schema preview)

The compact format is an opt-in **offline configuration preview**. It
does not start collectors, discover Proxmox nodes, send inform frames,
adopt devices, or change existing controller or identity state. In this
stage only `statferry -config FILE -check` is supported; ordinary startup,
`-doctor` and other diagnostics reject the compact format explicitly.

The existing unversioned RouterOS, version 2 and version 3
`instances` formats continue to work exactly as before. Do not convert a
running deployment to this preview. A future migration procedure must
explicitly preserve its existing identities and adoption state.

## Minimal example

```yaml
version: 3
controller:
  inform_url: http://unifi.example.invalid:8080/inform
sources:
  mikrotik:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: /secrets/routeros-ca.pem
    auth:
      id: statferry
      secret_file: /secrets/routeros-secret
    mode: switch
  proxmox:
    kind: proxmox
    endpoint: https://pve.example.invalid:8006
    ca_file: /secrets/pve-ca.pem
    auth:
      id: 'statferry@pve!audit'
      secret_file: /secrets/pve-secret
```

A compact document uses `controller` and `sources`, never `instances`
or top-level legacy settings. Both source types can appear in the same
document. There must be between one and eight named sources, with
distinct canonical API endpoints within each kind; one Proxmox source
represents one API origin. Source names are stable lowercase identifiers
of 1–63 characters (letters, digits and interior hyphens). Changing a
name after adoption will not be a supported way to rename an identity.

The RouterOS mode must explicitly be `switch` or `gateway`; omitting
the mode never silently selects a gateway. Gateway/Flex positioning and
RouterOS automatic mapping remain separate runtime concerns. Other
source types are not accepted.

Use dedicated CA files and least-privilege credentials. Both sources
use the same `auth` shape: exactly one `id` (a non-secret username or
token identifier) or `id_file` (absolute mounted file) and a mandatory
`secret_file` (absolute mounted file). No inline password or token
secret is accepted. Proxmox requires a non-root API token ID and valid
API token secret. The offline check validates bounded readable CA and
auth files using local checks only; it never logs their paths or
credential values and does not retain the file contents.

## Defaults and explicit scope

The compact defaults are independent of existing configuration versions:

```yaml
state_root: /var/lib/statferry
polling: {interval: 30s, timeout: 15s}
controller:
  inform_url: http://unifi.example.invalid:8080/inform
  inform_interval: 5s
```

The state root is validated as an absolute, clean, non-root directory
path. This preview does not create or write-probe any state directory;
a future runtime will validate its actual mount, ownership, isolation
and identity bindings before starting. The polling interval must be
1s–1h, timeout 100ms–interval, and Proxmox timeout at most 60s. Inform
interval is 5s–1m. Explicit zero values are invalid.

Proxmox defaults to allowed bridge `vmbr0`. Omitting `nodes` requests
future automatic discovery; it does not require the operator to list
all nodes. To constrain the intended scope, specify a nonempty array
of exact node names. Across all sources, at most eight nodes may be
explicitly selected; future discovery will enforce the active-node
limit before activation. An exact node override is optional and never
implicitly selects a node. If `nodes` is set, overrides must be within
that filter.

```yaml
sources:
  proxmox:
    kind: proxmox
    endpoint: https://pve.example.invalid:8006
    ca_file: /secrets/pve-ca.pem
    auth:
      id_file: /secrets/pve-token-id
      secret_file: /secrets/pve-token-secret
    bridges: [vmbr0]
    nodes: [node-a, node-b]
    node_overrides:
      node-a:
        bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:11'}
        guest_ids: [100, 101]
        lxc_runtime: {guest_ids: [101]}
        uplink: {parent_mac: '02:00:00:00:00:22', parent_port: 2}
```

An override can specify `bridges`, `guest_ids`, `lxc_runtime`,
`bridge_identity` or `uplink` with the same scope and validity rules
as the explicit PVE configuration. The bridge identity is an
operator-verified declaration, and uplink a logical hint, not physical
link measurements. Unknown fields, duplicate identifiers, conflicting
declared MACs/parent ports, invalid types, aliases, anchors, merge keys
and null values are rejected. An omitted `guest_ids` will use
ACL-visible guests when runtime support is added. An explicit allowlist
retains the existing stationary scope semantics.

A future mixed-source policy is represented as an optional
`controller.client_ownership: pve-preferred`, accepted only with both
RouterOS and Proxmox sources. It is an offline intent only. Before
activation, it must be verified that the projections are on the same
intended UniFi site and that ownership handoff suppresses stale or
conflicting rows without modifying controller records.

## Staged implementation

This preview validates only the local schema. No source API access,
node discovery, identity generation, state migration or source
execution is implemented for this shape. Subsequent stages will add
scoped Proxmox discovery, mixed-source runtime, optional ownership
coordination, explicit migration mapping, and lab testing. Neither
TP-Link nor Docker source support is part of this preview.
