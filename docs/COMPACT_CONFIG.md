# Compact version 3 configuration (mixed source preview)

The compact format is opt-in. Local `-check` validates the complete
schema; `-doctor` and ordinary startup now support RouterOS and
Proxmox sources in one process, including either source kind alone.
The optional client ownership policy is still offline-only; live commands
reject it before API or state operations, rather than silently ignoring it.

The existing unversioned RouterOS, version 2 and version 3
`instances` formats continue to work as before. Use a fresh, dedicated
state root and an isolated controller site for this preview. Do not
point this format at an existing deployment or run both old and new
representations simultaneously. A later explicit migration procedure
must preserve existing identities and adoption state.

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
it never silently selects a gateway. The compact primary uses existing
read-only RB5009 automatic mapping and measured telemetry. In `switch`
mode one USWED37 is represented; in `gateway` mode one UXGA6AA with
aggregate LAN is represented, with no implicit companion or extra
gateway adoption. The known native Wi-Fi live-rate limitation still
applies in gateway mode (see [limitations](../README.md)).
Compact RouterOS sources do not enable wired-client/FDB reads, optional
source features or a companion by default. Other source types are not
accepted. Legacy formats retain their existing explicit options.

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

The state root is an absolute, clean, non-root directory path. The
offline check validates syntax and credential files, while doctor
checks local path/identity ownership without creating or write-probing
a directory. Runtime creates private managed directories only after a
fresh authorized inventory. The root must be dedicated to this layout,
owner-controlled, without symlink/alias or unsafe writable ancestors.
Create it in a trusted location (not a directory subject to concurrent
untrusted renames); the static path/lstat checks and root lock do not
protect against arbitrary concurrent filesystem mutation by another
privileged writer. Existing legacy identity files at the root or incompatible saved
bindings are rejected; nothing is converted or overwritten. The polling interval must be
1s–1h, timeout 100ms–interval, and Proxmox timeout at most 60s. Inform
interval is 5s–1m. Explicit zero values are invalid.

Proxmox defaults to allowed bridge `vmbr0`. Omitting `nodes` requests
automatic discovery; it does not require the operator to list
all nodes. To constrain the intended scope, specify a nonempty array
of exact node names. Across all sources, at most eight nodes may be
explicitly selected; discovery enforces the active-node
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
ACL-visible guests. An explicit allowlist
retains the existing stationary scope semantics.

A future mixed-source policy is represented as an optional
`controller.client_ownership: pve-preferred`, accepted only with both
RouterOS and Proxmox sources. It is an offline intent only. Before
activation, it must be verified that the projections are on the same
intended UniFi site and that ownership handoff suppresses stale or
conflicting rows without modifying controller records.

## Proxmox discovery and lifecycle

Use a non-root audit-only token over verified HTTPS. The same token
may cover several cluster nodes, but only the exact permissions it
already has are used. Each API origin is independent:

1. GET `/nodes` lists up to 64 candidates; optional `nodes` filters
   exact names. Offline/unknown candidates are not admitted.
2. GET `/access/permissions?path=/nodes/<name>` checks the token's own
   effective privilege at that exact path; no other user's ACL or
   cluster-wide permission check is attempted. Presence of
   `Sys.Audit` grants this path even with propagation value 0/false.
3. GET `/nodes/<name>/status` confirms supported PVE 9 status, followed
   by the existing bounded read-only guest inventory (VM.Audit
   visibility). Each inventory poll checks exact node audit scope again.

A node listed but outside token audit scope is excluded, not a reason
to broaden permissions. Doctor reports counts and explicit partial
failures, never creates state, and does not contact the controller.
An explicitly selected but unavailable node, malformed/failed source
or no admitted node fails the diagnostic. Up to eight nodes total may
be admitted. If more are eligible, initial runtime does not select an
arbitrary subset and existing runtime refuses expansion.

Node identity is stable for the exact compact source key and node name,
with domain-separated derived IDs under
`state_root/sources/<source-key>/nodes/<derived-node-id>`. A node is a
USL48 with a generated locally administered MAC by default; an explicit
verified `bridge_identity` is optional. Real physical MAC or uplink
location is not inferred, and case aliases/binding changes do not
silently create another identity. A dedicated root lock serializes
runtime admission. Only identity/session data persists, not port slot
positions, guest inventory or source credentials.

Read-only discovery/poll cohorts are bounded and concurrent; independent
inform workers continue for healthy nodes. If a valid list removes a
node, status/permission becomes unavailable, or its own inventory
fails, its logical rows are withdrawn and its worker stops after one
bounded empty adopted inform attempt. A confirmed conflicting device
identity stops immediately without even an empty inform; unresolved
ownership claims remain withheld. A failed list alone does not
change membership: existing nodes can continue only through fresh
independent exact audit/status/inventory checks. Returning nodes reuse
their stored identity. The in-memory ownership coordinator retains
unacknowledged claims, so a migrating guest is withheld until the old
owner has a confirmed omission; a failed/404/204 inform is not proof.
No records are deleted from UniFi. Native controller cache history can
outlive the wire withdrawal. This is a process-local guard, not durable
controller reconciliation across a restart. To bound retained claims,
at most 64 distinct node scopes can be admitted in one process lifetime;
further new scopes are refused and existing scopes remain eligible.

## Independent mixed-source runtime

Each compact RouterOS primary must prove its existing RB5009 mapping
before state activation. It uses a generated locally administered MAC
by default and an immutable source/profile/controller binding to the
canonical API-SSL origin. Its fixed state path is
`state_root/sources/<source-key>/routeros/primary`. Renaming a source,
changing its verified endpoint or switching its mode is not an identity
migration and is rejected for an existing saved binding. A single
state-root lock protects local activation across source kinds; existing
saved/declared identities and configured parent hints are reserved
globally. A primary whose MAC conflicts with an existing or potentially
outstanding PVE logical client remains inactive and retries independently
until the conflict and any unresolved ownership claim clear. A per-device
lock is also retryable; global root or saved binding integrity failures
remain fatal. A later PVE observation that conflicts with a reserved
running primary is withheld as a logical client. This guards current and
potentially sent wire ownership, not unknown physical MACs, controller
cache or unobserved PVE guests before discovery.

Source acquisition and inform run independently. An ordinary failed
RouterOS mapping retries at the configured interval without blocking
PVE or another RouterOS source. Source loss clears that source's
measurements using the existing freshness behavior; it does not change
another worker's state. Mixed `-doctor` runs the existing source-only
RouterOS checks and scoped PVE doctor, with no controller connection,
state lock, state creation or inform. Counts and diagnostic status are
reported independently, with no private credentials or config dumps.

The compact RouterOS primary currently does **not** publish wired client
rows or query FDB/ARP/DHCP client inventory. PVE logical clients remain
independent; no cross-source ownership policy is implied. Do not use this
preview to convert a live legacy deployment yet.

## Remaining stages

Optional same-site PVE-preferred ownership, explicit wired-client
options, existing identity migration and real lab acceptance remain to
be completed before a release. Neither TP-Link nor Docker source
support is part of this preview.
