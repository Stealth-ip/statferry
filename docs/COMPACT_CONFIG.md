# Compact version 3 configuration (v0.2.0)

The compact format is opt-in. Local `-check` validates the complete
schema; `-doctor` and ordinary startup now support RouterOS and
Proxmox sources in one process, including either source kind alone.
Optional RouterOS switch wired-client reporting and coordinated
cross-source client ownership are supported; both are explicitly scoped
to eligible observations. An explicit offline migration tool preserves
compatible existing switch/PVE identities. The compact mixed gateway and two-node PVE path has an isolated real
source/controller acceptance record below; this is not a claim of general
compatibility or live migration success. The compact schema is supported
by v0.2.0, not v0.1.0. Pin the published stable image:
`ghcr.io/stealth-ip/statferry:v0.2.0@sha256:de089dcae53736c9d06be74d1da0050713a954b1820ed05e6fd07dec748d3c77`.
See the [compact Compose installation](COMPOSE.md#compact-mixed-source-installation).

The existing unversioned RouterOS, version 2 and version 3
`instances` formats continue to work as before. Use a fresh, dedicated
state root and an isolated controller site for this format. Do not
point a fresh compact state root at an existing deployment or run both
old and new representations simultaneously. Use the explicit offline
migration procedure below if importing compatible identities and
adoption state.

## Minimal gateway + Proxmox example

Use a single verified PVE API origin for a cluster; omitted `nodes`
selects its currently eligible audit-visible nodes rather than requiring
one independent token or process per host.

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
    mode: gateway
  proxmox:
    kind: proxmox
    endpoint: https://pve.example.invalid:8006
    ca_file: /secrets/pve-ca.pem
    auth:
      id: 'statferry@pve!audit'
      secret_file: /secrets/pve-secret
```

For a standalone virtual switch instead, use `mode: switch` (no native
WAN gateway panel). Mount the CA files and authentication files read-only,
restrict the runtime network to the intended API/inform endpoints, and use
a dedicated writable state root owned by the application UID. Run
`statferry -config FILE -check` offline, then `-doctor` on the restricted
network. Compact doctor reads the sources only, never sends informs or
creates identities; it does not establish controller adoption.

A compact document uses `controller` and `sources`, never `instances`
or top-level legacy settings. Both source types can appear in the same
document. There must be between one and eight named sources, with
distinct canonical API endpoints within each kind; one Proxmox source
represents one API origin. Source names are stable lowercase identifiers
of 1–63 characters (letters, digits and interior hyphens). Changing a
name after adoption is not a supported way to rename an identity.

The RouterOS mode must explicitly be `switch` or `gateway`; omitting
it never silently selects a gateway. The compact primary uses existing
read-only RB5009 automatic mapping and measured telemetry. In `switch`
mode one USWED37 is represented; in `gateway` mode one UXGA6AA with
aggregate LAN is represented, with no implicit companion or extra
gateway adoption. Compact gateway mode includes the observed bound WAN
DHCP IPv4 lease when available; denied, ambiguous or absent data is omitted,
not fabricated. SFP media is measured by the existing SFP collector.
The known native Wi-Fi live-rate limitation still applies in gateway
mode: the adopted virtual UXG can suppress ordinary standalone AP
live download/upload rates even while offline. Stopping the process alone
does not remove that controller behavior. See [limitations](../README.md).
Compact RouterOS sources do not enable wired-client/FDB reads, other
optional source features or a companion by default. Wired clients are
opt-in for switch mode or the explicitly configured gateway companion. Other source types are not
accepted. Legacy formats retain their existing explicit options.

### Optional gateway LAN companion (post-RC1 SHA builds)

The original v0.2.0-rc.1 image does not support this option. v0.2.0
can use the same read-only RB5009 poll for the gateway WAN
and a separate USWED37 LAN projection rather than an aggregate LAN
counter. The source key, gateway profile, binding and adoption identity
stay unchanged. Example (use your verified bridge MAC, not this example):

```yaml
sources:
  mikrotik:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: /secrets/routeros-ca.pem
    auth: {id: statferry, secret_file: /secrets/routeros-secret}
    mode: gateway
    companion:
      identity_mac: '02:00:00:00:00:31'
      wired_clients: {untagged_vlan: 1}
```

`companion` requires gateway mode and an explicit, unique operator-verified
unicast bridge MAC. Verify that no other active/adopted device claims it;
StatFerry does not retire controller records. Omit `wired_clients` or use
`false` to disable extra client reads; its semantics are the same as for
switch-only. The two adopted identities get a **logical** reciprocal
UXG port 6 / Flex port 10 link, not a measured physical connection or
speed. A saved WAN on port 6 or an adopted gateway without a valid saved
WAN slot/default layout proof fails read-only preflight and is never
reassigned automatically to resolve the conflict. The paired LAN projection
uses fresh verified physical bridge-member slots, FDB, and LLDP where
available, not guessed neighbors. Missing evidence is omitted. Native
controller topology and cache behavior still require acceptance at the
actual site; the synthetic test proves wire behavior, not a particular
physical network. The original gateway-only configuration remains valid.

v0.2.0 compact paired-gateway mode can describe the existing logical
UXG LAN interface when the same poll confirms one running mapped bridge,
one directly assigned IPv4 host prefix and one matching directly connected
active main-table route. It uses a bounded read-only address query; missing,
denied, ambiguous or stale evidence withdraws that description. This
does not change the controller management/adoption identity or the WAN,
declare a physical link speed, or by itself publish LAN/client byte
counters. The RouterOS prefix is source evidence, not proof that the
controller has a corresponding native network. The independent opt-in
accounting path below verifies that network separately and respects
existing source ownership. Legacy and switch-only behavior is unchanged.

### Optional observed client traffic

This is a v0.2.0 **experimental opt-in** path (introduced in v0.2.0-rc.2,
not in v0.1.0 or v0.2.0-rc.1). It is not a claim of full native Wi-Fi/PVE
traffic restoration.
Use only after explicit native acceptance of the target controller.
One compact paired RouterOS gateway is supported, with an explicit
native VLAN 1 companion client scope and independent UniFi OS View Only
credentials. It works with or without a configured Proxmox source;
existing topology ownership rules and physical counters are unchanged.

Example additions to the existing compact config (retain the other
source/identity settings and your verified companion bridge MAC):

```yaml
version: 3
controller:
  inform_url: http://unifi.example.invalid:8080/inform
  api:
    endpoint: https://unifi.example.invalid
    username: statferry-reader
    password_file: /secrets/unifi-reader-password
    # ca_file: /secrets/unifi-ca.pem  # optional private CA; system trust otherwise
    # site: default  # exact short site reference, required if multiple sites accessible
sources:
  mikrotik:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: /secrets/routeros-ca.pem
    auth: {id: statferry, secret_file: /secrets/routeros-secret}
    mode: gateway
    companion:
      identity_mac: '02:00:00:00:00:31'
      wired_clients: {untagged_vlan: 1}
    client_accounting: conntrack-observed
```

Create a dedicated **Network View Only** local UniFi OS user with
no Control Plane or other application permissions. Do not use an
Owner/Super Admin, write-capable account or API key. Specify the actual
verified HTTPS origin, not an integration URL: certificate hostname/IP
must match, and TLS verification cannot be disabled. Mount the password
and optional CA read-only. The process checks the current exact View
Only role each proof, holds only a session cookie in RAM and uses
bounded fixed site/device-basic/native-network GETs. The sole auth POST
is local login. Multi-site accounts require an explicit short site
reference, not the display name. No other site's device/network records
are queried.

Only current native LAN FDB and unique IPv4 ARP bindings (reachable, or
a complete explicitly configured permanent assignment independently confirmed
as the same MAC/IP on the native bridge), confirmed routed public IPv4
source-NAT TCP/UDP, inactive FastTrack
and zero hardware-offloaded connections, a verified WAN lease and
matching native controller LAN can contribute. The source is bounded
(128 candidate bindings, 512 scoped rows, global count at most 4096,
two-second separate session), and only comparable adjacent samples
are accumulated. New, missing, short-lived, reset, excluded or
offloaded flows are not charged. No firewall/routing features are
changed and no raw connection tuples are sent to UniFi. Permanent ARP
entries alone do not prove reachability: only advancing comparable routed
flow counters qualify, with unchanged binding type and no competing
ARP/DHCP/FDB evidence. Unknown is
omitted; measured zero requires a comparable observation. The reported
totals are a sampled lower bound, not complete accounting or billing
data. The gateway's logical LAN MAC-table alone receives client-relative
download/upload counters; these do not represent physical interface
rates or Proxmox node-wide totals.

The HTTPS proof and source evidence expire within five seconds; no stale
accounting frame is repeated. The configured polling and inform intervals are unchanged. Only an
already authenticated gateway's normal scheduled inform may wait for an
in-flight accounting sample or next source generation, at most half its
inform interval and never more than three seconds. This does not add
inform requests or extend the five-second evidence limit (for example,
10s source poll and 5s inform may still have ordinary frames without
accounting). Do not shorten normal polling without
considering router load. A failing optional proof/sample never blocks
base source polling or other devices; category transitions, comparable
client counts, and accepted GCM accounting inform row counts are logged
without identities. Accepted inform is not proof of a native graph.
An isolated Network 11.1.61 real-source test with synthetic device
identities did show one native routed client with both download and
upload rates. The exact RC2 image subsequently showed nonzero native
Wi-Fi client and PVE/guest live rates in a mixed home deployment; this
is not full coverage or historical traffic accounting. `-doctor` validates local secret/CA access
and existing source telemetry only, does not contact the controller or
fetch connection rows, and cannot prove the View Only role or native
traffic graph. See [security](SECURITY.md) and [scope ADR](adr/0027-observed-conntrack-accounting.md).
Omit both client_accounting and controller.api to retain default behavior.

With PVE guests, the explicit same-site `client_ownership: pve-preferred`
option prevents upstream forwarding observations from competing with the
logical guest association, with the same accepted-omission safeguards.
Gateway accounting likewise omits MACs in the last complete PVE guest
inventory, including stopped guests and temporarily unavailable nodes; a gateway
MAC-table entry can otherwise change the native topology parent. A guest
association waits for an authenticated gateway withdrawal when needed. Only a
new complete node inventory can release its configured-MAC reservations
within the running process.
PVE guests retain their source-native port telemetry; gateway sampled
routed counters are not duplicated for those guests. Other eligible
clients retain their eligible accounting behavior, including the configured
ARP case above. With a gateway present, Network 11 may show zero live
client rates for PVE-owned guests even with valid source-native port
telemetry. Do not duplicate their gateway MAC entries to restore rates.
An operator-verified actual PVE bridge identity can let a native upstream
switch correlate the real MAC; it does not prove any particular parent or
port. Do not guess an uplink hint. Existing compact explicit parent hints cannot
reference a managed StatFerry device identity (including the companion);
that relation is rejected during preflight regardless of startup order.
A generated adopted PVE identity cannot
be changed in place to a physical bridge MAC. For a deliberate offline
cutover preserve the entire old state, stop the old publisher, and copy
only the unchanged compact gateway's private `identity.json` and
`.automatic-wan-layout` (if present) to the same relative primary path
under a **new empty private root**, while holding the old state locks.
Do not copy PVE stores or runtime lock files; do not copy the gateway
record to a different binding/profile/controller. Run source-only
`-doctor`, verify the primary identity/layout, then explicitly retire
only obsolete virtual records before fresh companion/PVE adoption.
Do not run both publishers. Keep the old root intact for rollback; native
controller session rotations/cache may require manual reconciliation.
The original root is never rewritten by this procedure or by StatFerry.

### Optional switch compatibility settings

The default remains a generated stable device identity and automatic
mapping. Preserve explicit operator-verified switch settings when
needed, for example:

```yaml
sources:
  mikrotik:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: /secrets/routeros-ca.pem
    auth: {id: statferry, secret_file: /secrets/routeros-secret}
    mode: switch
    identity_mac: '02:00:00:00:00:11'
    uplink: ether1
    port_speed: true
    poe_inventory: true
    poe_capability_profile: rb5009upr-48v
```

`identity_mac` is an operator-confirmed canonical unicast MAC, not an
automatically inferred bridge or interface MAC. It is bound immutably
to this switch identity. Omit it for a generated LAA. A declared
physical device learned by another RouterOS source is omitted as a
client; any previously sent client claim must be acknowledged withdrawn
before device admission. A conflicting PVE guest still blocks admission.

Optional `uplink` uses the existing route-independent RB5009 switch
mapping for the exact factory copper/SFP port name; omission uses
existing automatic routing-based discovery. `port_speed`,
`poe_inventory` and the optional exact `rb5009upr-48v` profile use the
existing explicitly enabled measurements. The profile requires switch
mode and PoE inventory. No new source operations or model substitutions
are implied; omission keeps these optional measurements off.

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
    # native_vlan: 1 # Optional; confirm this bridge's native VLAN first.
    nodes: [node-a, node-b]
    node_overrides:
      node-a:
        bridge_identity: {bridge: vmbr0, mac: '02:00:00:00:00:11'}
        guest_ids: [100, 101]
        lxc_runtime: {guest_ids: [101]}
        uplink: {parent_mac: '02:00:00:00:00:22', parent_port: 2}
```

An override can specify `bridges`, `guest_ids`, `lxc_runtime`,
`bridge_identity`, `uplink`, `native_vlan`, or optional `lldp`. For
native parent evidence, see [optional standard LLDP advertisements](PROXMOX.md#optional-native-lldp-advertisement-physical-unifi-parent).
For optional source-side observations, see [PVE LLDP setup](PROXMOX.md#optional-observed-pve-uplink-lldp).
Other overrides use the same scope and validity rules
as the explicit PVE configuration. The bridge identity is an
operator-verified declaration, and uplink a logical hint, not physical
link measurements. Unknown fields, duplicate identifiers, conflicting
declared MACs/parent ports, invalid types, aliases, anchors, merge keys
and null values are rejected. An omitted `guest_ids` will use
ACL-visible guests. An explicit allowlist
retains the existing stationary scope semantics.

`native_vlan` is an optional integer from 1 to 4094 declaring the verified
native VLAN of the sole selected bridge. It defaults to unknown. Set it on
the source only if that bridge uses the same native VLAN on its discovered
nodes; a node override can supply its own value. A node override that
changes bridge scope does not inherit the source's value. Explicit NIC
tags take precedence, and trunk-ambiguous ports do not use this setting.
With scoped RouterOS wired clients enabled, the address join still
requires the same MAC and VLAN, one fresh unambiguous IPv4, and PVE
ownership. Do not configure a value just to fill an empty address field.

## Optional wired clients and ownership

In a compact RouterOS **switch** source (or under the gateway's optional `companion` object), opt in:

```yaml
sources:
  mikrotik:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: /secrets/routeros-ca.pem
    auth: {id: statferry, secret_file: /secrets/routeros-secret}
    mode: switch
    wired_clients: {untagged_vlan: 1}
```

Omission or `false` disables all additional client inventory reads.
`true` enables existing automatic bridge selection without an untagged
VLAN fallback. An object may supply `bridge` and `untagged_vlan`
(0–4094; 0 means no fallback). The example's explicit VLAN 1 is an
operator-provided native VLAN assumption, not measured PVID. Without
a fallback, unknown VID rows are omitted. Only fresh, unambiguous
measured bridge FDB rows on mapped downstream link-up ports with
current confirmed membership in that bridge can be
reported. Existing optional IPv4 enrichment may associate a current
binding; an ARP or DHCP entry alone never creates a compact client row.
Legacy routed-client behavior and explicit settings remain unchanged.

By default, an unambiguous eligible client from one source can be
published; a competing eligible RouterOS and PVE row for the same MAC
is suppressed on both. Multiple eligible RouterOS rows or duplicate
current configured PVE MAC/guest owners remain ambiguous under all
policies, including configured stopped or overflow PVE NICs. A single
stopped, disabled, or uncertain PVE guest without an eligible logical
row is not a competing current client.

To prefer PVE logical placement when exactly one eligible RouterOS
and one eligible PVE row compete, add:

```yaml
controller:
  inform_url: http://unifi.example.invalid:8080/inform
  client_ownership: pve-preferred
```

This is an explicit operator assertion that all the participating
projections are adopted into the same intended UniFi site; the
controller's site assignment is not independently proven by inform.
Both source kinds are required. No policy is needed to enable measured
wired clients. The preferred PVE row waits until the previous RouterOS
owner's exact omission is accepted; the reverse fallback to RouterOS
also waits for any previously published PVE row to be omitted. A verified
adopted HTTP 200 response acknowledges the precise sent revision;
HTTP 404/204, timeout or unknown response does not. Only the disputed
MAC is withheld when old ownership cannot be confirmed withdrawn.
Independent source port stats and unrelated clients continue.

The bounded initial first-attempt barrier prevents client-bearing
adopted frames until opt-in RouterOS first polls/failed attempts and
PVE discovery cohort have completed. It does not block device
adoption or unrelated measurements. Claims are bounded and retained
in process memory across failed responses and worker restarts, but not
across process restart; native controller history/cache may persist
beyond confirmation. These are wire publication guarantees, not
physical attachment, reachability or controller database guarantees.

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
`state_root/sources/<source-key>/routeros/primary`. An opt-in paired
LAN companion has its own immutable identity at
`state_root/sources/<source-key>/routeros/companion`, sharing the same
verified source and root lock. Renaming a source,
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
An unsupported inform reply produces a fixed rejection category (for
example `reply_destination`, `management_destination`, or
`wan_assignment_slot`) to distinguish protocol and assignment problems
without logging the controller's reply, device key, endpoint or raw
configuration. Rejected replies do not commit a session or WAN slot;
do not bypass these guards to force adoption.

A compact RouterOS switch or paired companion without explicit `wired_clients` still
does not publish client rows or query client inventory. With opt-in,
the same state-root and ownership coordinator reserves device identities
across source kinds. Eligible PVE-owned logical clients can reuse the
existing fresh, uniquely matched RouterOS IPv4 evidence for the same MAC
and an explicit access tag or declared native VLAN, without another API
request; see [address and link
semantics](PROXMOX.md). A declared physical PVE bridge learned on RouterOS
is omitted as a client; the PVE device waits for any outstanding
RouterOS client claim to be acknowledged withdrawn, without pretending
the physical learning proves a parent port. Generated virtual identities
with conflicting current client evidence are deferred, not replaced.
Opt-in doctor reports a count of eligible downstream forwarding
candidates (or an optional warning); no client identifiers, adoption
or ownership acceptance are proven. Keep production cutover separate
from this isolated preview validation.

## Switch-only to gateway is a profile change

A switch identity (USWED37) cannot be imported or repurposed as a gateway
(UXGA6AA); a gateway has a different model, adoption record and layout.
Changing mode against a reused compact source/state binding fails closed.
For a controlled switch-only to gateway cutover:

1. Back up the old configuration, state volumes and controller. Keep the
   old image and exact state unchanged for rollback. Stop the old publisher
   before starting the replacement; do not run both representations of the
   same router concurrently.
2. Prepare a fresh dedicated compact state root, with an explicit
   `mode: gateway`, generated gateway identity, and independently scoped
   PVE read-only credentials if using the mixed configuration. Use an
   isolated site first. Do not rebind the old switch MAC or adoption key.
3. Validate with `-check` and `-doctor`, then adopt the fresh gateway and
   inspect native WAN and intended logical guest placement. Confirm that
   old client timestamps are no longer advancing; controller cache history
   may remain. Retire the old virtual switch in the controller only after
   verification and an operator
   decision; StatFerry never deletes or forgets controller records itself.
4. To roll back, stop the compact publisher before restarting the old
   image with its original configuration and state. If the newly adopted
   UXG remains in the controller, the Wi-Fi live-rate limitation can persist
   even offline; plan its explicit retirement in the controller if returning
   to switch-only behavior. Preserve the backup and never assume controller
   key changes can be rolled back automatically.

An actual gateway-plus-Flex legacy deployment cannot be imported as
compact paired state by the existing importer. Use the existing legacy
format, or a separate verified offline cutover. The optional paired
compact path uses distinct immutable state without converting legacy
gateway or companion sessions.

## Offline import of compatible existing identities

Use this procedure only for a deliberate migration. Supported old
configurations are unversioned/version-2 RouterOS **switch-only** with a
compatible automatic or explicit factory uplink, and version-2/version-3
`instances` Proxmox configurations. Existing gateway/manual or
gateway-plus-companion deployment state is deliberately unsupported
by this importer (it retains its existing runtime). An old automatic
switch with wired clients and no explicit uplink may also have routed
ARP-only clients, which compact ownership deliberately excludes; this
combination is refused rather than silently narrowing the client scope.
Validate a compatible explicit uplink separately, or keep the old
deployment. A PVE source with a nonempty legacy cluster guard is also unsupported; the guard is never
silently discarded. Unsupported options/scopes are rejected; keep the
legacy deployment instead of silently downgrading it.

1. Prepare the new compact YAML. Each old RouterOS source and each old
   PVE node must map uniquely to the same canonical acquisition origin,
   exact node name, model/mode and exact controller inform URL. Preserve
   explicit switch identity MAC, uplink, enabled wired-client/native-VLAN
   settings and optional speed/PoE settings. Preserve selected bridges,
   guest allowlists (including omission), LXC runtime allowlists,
   declared bridge identity and configured uplink hints. For import,
   explicitly list the complete old PVE node set using `nodes:`; expand
   scope deliberately later. No extra target source, ignored old source
   or duplicate old config may be imported. The new config can use
   compatible common polling intervals and mounted credentials, which
   still require a source-only doctor afterwards.
2. Choose a dedicated target `state_root` with no existing `sources`
   tree or legacy identity. Keep all old state directories mounted in
   their original trusted, disjoint locations and accessible under
   the current process owner. Old identity stores must be dedicated flat
   directories (no child directories, symlinks or nonregular entries);
   do not nest the root or use a mount alias of an old store or descendant.
   Parent directories must be readable and support filesystem sync.
3. Run the read-only plan. Repeat the option to include separate old
   deployments in one atomic target (for example, an old RouterOS YAML
   and a separate old PVE YAML):

   ```sh
   statferry -config compact.yaml -migration-plan old-router.yaml -migration-plan old-pve.yaml
   ```

   The plan validates the exact existing private identity records and
   reports counts, not MAC lists, paths, session keys or secrets. It
   creates no state or locks, makes no network request, and does not
   prove processes are stopped.
4. **Stop all old and new deployments** before import. Local existing
   per-identity locks and a single new root lock are acquired
   nonblocking, and exact records and paths are revalidated while the
   locks are held. Only an explicit import performs writes:

   ```sh
   statferry -config compact.yaml -migration-import old-router.yaml -migration-import old-pve.yaml
   ```

   The complete new hierarchy is staged privately, its identity files
   and directories synced, and the entire `sources` subtree published
   by a single Linux atomic no-replace directory rename. The root ancestor
   chain is synced before publication, including previously created
   parents, so a successful import does not depend on unsynced directory
   entries from an earlier failed attempt. Linux amd64/
   arm64 and a filesystem supporting this operation are required;
   no ordinary overwrite fallback is used. Cancellation before atomic
   publication removes only the transaction's private staging directory;
   if publication has succeeded, the tool completes sync and reports
   the actual commit result. A failed pre-commit import
   leaves no imported identities (the dedicated root and its lock may
   remain). Existing old identity/lock bytes are never rewritten or
   deleted. Imported MAC, serial, model, exact controller URL and full
   adopted session are retained; only the record version and explicit
   new compact binding are changed. Legacy slot artifacts, lock files,
   configuration and source credentials are not copied.
5. Run the new configuration's read-only `-doctor`, then start only
   that deployment. Verify the device identities, ports and logical
   placement in the intended controller site. Do not start the old
   configuration concurrently.

If the process crashes with a private staging directory still in the
target root, startup/import refuses that residue rather than guessing
what to reuse. A post-rename durability/cleanup error can leave the
complete destination tree in place; do not rerun import or overwrite
it. Verify the result and resolve the residue explicitly before
starting. An old store must not be modified by another writer during
import; local locks cannot prove a remote deployment is stopped.
Keep original state for rollback. Stop the compact deployment before
restarting the old one; controller-side session changes after cutover
can require manual adoption recovery, so rollback is not guaranteed
merely by the old files being unchanged.

## Verified isolated mixed-source scope

A bounded amd64 lab run of the runtime code in this candidate used a real
RB5009 (RouterOS 7) and a dedicated scope on two PVE 9 nodes against
self-hosted UniFi OS Server 6.0.24 / Network 11.1.61. With pre-existing
adopted test identities, one UXGA6AA and two USL48 became Online
simultaneously and remained fresh over multiple samples. Source-only
preflight was successful; the combined run preserved all three identities.

- Gateway: measured WAN IPv4 in native uplink data, ISP/ASN, SFP+ at the
  observed 1 Gbps link, advancing WAN RX/TX bytes and rates, and matching
  desired/known/saved controller configuration version.
- Proxmox: four selected guest NICs across the two nodes (three on one,
  one on the other) appeared at the expected ordered logical slots in
  both native device/client APIs; all four eligible logical ports reported
  `up: true` in the device API.
  Three QEMU NICs had advancing measured TAP byte/rate pairs. The LXC
  logical client had no invented per-port counters. No negotiated speed
  or physical carrier is asserted for virtual ports.
- No native parent MAC/LLDP edge was established for the PVE switches;
  an inventory relationship is not physical topology. The older test
  publisher was temporarily paused to avoid overlapping client claims,
  then restored. No real router/node configuration was changed.

This is a restricted reconnect/combined telemetry test, not an exhaustive
fresh-adoption, migration, guest lifecycle, topology, full guest-visibility,
WAN history or native arm64 test. The offline import remains fixture-tested;
no production migration was performed. Neither TP-Link nor Docker source
support is included.
