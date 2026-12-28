# Proxmox inventory projection (experimental)

The read-only Proxmox VE inventory and USL48 projection implement
[ADR 0022](adr/0022-compiled-in-source-adapters.md) and the ordered logical
inventory in [ADR 0023](adr/0023-stateless-proxmox-logical-inventory.md).
The v0.2.0 compact mixed-source configuration can discover multiple audited
nodes behind one verified API origin; see [compact configuration](COMPACT_CONFIG.md).
In a real isolated Network 11.1.61 lab, two PVE 9 nodes reconnected with
existing identities alongside a real RB5009 gateway. Four scoped running
VM/LXC NICs appeared at their expected logical ports (reported up by the
controller API), with
advancing QEMU TAP counters and rates for three VM NICs. These assignments
are not host-learned FDB, physical carrier, speed or parent-attachment
evidence; no LXC per-port counters or physical parent edges were invented.
This does not establish all-guest visibility or production deployment.

The virtual USL48 reports model-compatible firmware version metadata for
controller presentation only. It contains no UniFi firmware and cannot
install firmware updates; upgrade StatFerry itself instead.

## Configuration

Use a dedicated, separate state directory and a verified API origin.
Supply the CA for that exact HTTPS server, the full API token ID and
the token secret as mounted files. Do not use root, a login password,
an unverified server certificate, or a token with write privileges.

```yaml
version: 2
source:
  kind: proxmox
  id: lab-source
  proxmox:
    endpoint: https://pve.example.invalid:8006
    ca_file: /run/config/pve-ca.pem
    token_id_file: /run/secrets/pve_token_id
    token_secret_file: /run/secrets/pve_token_secret
    node: lab-node
    bridges: [vmbr0]
    guest_ids: [100, 101]
projection:
  id: lab-node
  profile: USL48
  inform_url: http://192.0.2.10:8080/inform
  state_dir: /var/lib/statferry-lab-node
polling: {interval: 30s, timeout: 15s}
```

The token ID file contains the conventional `user@realm!token-name`.
The secret file contains the generated UUID. Keep these files outside
Git. Operator-chosen `source.id` is the stable cluster namespace
(including standalone hosts). Choose a distinct projection ID per
node; do not repurpose a source ID for another cluster. The optional
`cluster` property additionally checks the reported cluster name,
quorum and online node membership; otherwise the configured origin,
its verified certificate and selected node are the scope proof. Only
the explicitly selected node is queried for guest inventory.

Set explicit allowed bridges, and optionally selected guest VMIDs
(`guest_ids`). If IDs are omitted the adapter attempts to enumerate
all guests visible to the token on that node. If any configured ID
is not listed, the poll fails closed: it may be hidden by ACLs or
no longer on the node. Templates are excluded. A successful empty
list does not prove a node has no guests.

## Multiple nodes in one process (version 3)

Version 3 accepts one to eight complete Proxmox/USL48 instances. A
single instance is exactly the version 2 source, projection and optional
polling block, nested under `instances`. Each node needs its own stable
source ID, projection ID, state directory and switch identity. For a
cluster, use a common verified API origin so guest VMIDs share a
namespace. The same scoped token and CA files may be reused if their
effective permissions cover the intended nodes and guests.

```yaml
version: 3
instances:
  - source:
      kind: proxmox
      id: node-a-source
      proxmox:
        endpoint: https://pve.example.invalid:8006
        ca_file: /run/config/pve-ca.pem
        token_id_file: /run/secrets/pve_token_id
        token_secret_file: /run/secrets/pve_token_secret
        node: node-a
        bridges: [vmbr0]
    projection:
      id: node-a-switch
      profile: USL48
      inform_url: http://192.0.2.10:8080/inform
      state_dir: /var/lib/statferry-node-a
    polling: {interval: 30s, timeout: 15s}
  - source:
      kind: proxmox
      id: node-b-source
      proxmox:
        endpoint: https://pve.example.invalid:8006
        ca_file: /run/config/pve-ca.pem
        token_id_file: /run/secrets/pve_token_id
        token_secret_file: /run/secrets/pve_token_secret
        node: node-b
        bridges: [vmbr0]
    projection:
      id: node-b-switch
      profile: USL48
      inform_url: http://192.0.2.10:8080/inform
      state_dir: /var/lib/statferry-node-b
    polling: {interval: 30s, timeout: 15s}
```

Precreate distinct, non-nested state directories with appropriate access.
The existing version 2 binding is unchanged: to move an already
adopted instance into version 3, copy its configuration blocks unchanged
and reuse only its own state directory. Stop the previous process first;
do not run two processes against the same identity. Explicit bridge
identities and parent uplinks can be configured as below. Known device
MAC collisions, duplicate API origin/node pairs, conflicting parent
ports, and shared or nested state directories are rejected before
local write probes. The optional `cluster` validation remains optional;
there is no additional API endpoint or ACL for multi-host coordination.

Omit source `guest_ids` for migration-aware inventory. It enumerates
only guests visible to the audit token; an explicit `guest_ids` list
remains a strict stationary scope and is not automatically relocated.
Independent API origins use separate VMID namespaces. Canonical origin
comparison recognizes case and default-port equivalence but does not
guess DNS aliases; configure the same origin consistently for cluster nodes.

Initial source polls complete as a bounded cohort, then independent
source-poll and controller-inform workers maintain each switch. An
unavailable node does not stop healthy siblings. An explicitly declared
bridge identity is not activated until its own complete conflict-free
inventory is freshly read. An initial observation which expires while
waiting for a slower sibling is discarded and retried. A later confirmed collision with its bridge identity
stops that instance rather than impersonating a conflicting device.
The healthy instances continue.

Each node still assigns slots 1–47 in current numeric order and retains
only identity state. Current duplicate configured MACs anywhere in the
visible selected inventory, including stopped and overflow NICs, are
suppressed across all instances. If a guest VMID is visible on multiple
nodes of the same API origin, its logical rows and port traffic are
suppressed until the overlap clears. Projected identities and configured
parent MACs are also reserved. Scope failures or expired evidence
withdraw that node's logical rows and counters independently.

For a migration the new owner does not advertise the guest/MAC while
another instance might still have an accepted claim. An adopted inform
reserves its exact outgoing claims before network transmission. Only an
accepted omission from the old owner releases them: a verified nonempty
200 inform reply accepted by the session handler. A 204, 404, empty 200,
failed response validation, cancellation or network
error does not release that reservation. Unrelated guests keep updating.
Reservations are process-local and bounded; if a node accumulates too
many unresolved claims, it withdraws its inventory until an accepted
response reconciles the set. Cross-host rate baselines are cleared on
ambiguity or handoff. No slot positions, ownership claims or guest data
are persisted.

This is a conservative **wire-level** ownership guarantee during one
process lifetime, not a controller database transaction. UniFi may
retain historic client records after an omission, and the application
cannot prove that they are removed from browser views. After a service
restart the initial cohort re-establishes current evidence, but prior
controller caches are outside the process-local handoff guarantee.
There is no SSH, guest agent, host reader, database, or controller-side
client deletion. The synthetic ownership-handoff tests remain separate
from the scoped real combined two-node reconnect and native API acceptance
in the compact preview; a real live guest migration/withdrawal and physical
topology are not established by that reconnect. Use a dedicated lab.

## Audit-only permissions

Use a separate non-root account with a privilege-separated API token.
Grant both account and token the effective audit privileges they need,
preferably through custom read-only roles rather than cluster-wide
administrator roles. The [PVE access control documentation](https://pve.proxmox.com/pve-docs/pveum.1.html)
describes API token privilege separation. The fixed GET contract below
is based on the official PVE source:

| API path (under `/api2/json`) | Required effective permission |
| --- | --- |
| `/version` | token authentication |
| `/nodes/{node}/status` | `Sys.Audit` on `/nodes/{node}` |
| `/nodes/{node}/network/{bridge}` (optional, exactly one scoped bridge) | same node-scoped `Sys.Audit` |
| `/nodes/{node}/qemu`, `/nodes/{node}/lxc` | lists filtered by `VM.Audit` on `/vms/{vmid}` |
| `/nodes/{node}/{qemu,lxc}/{vmid}/status/current` | `VM.Audit` on `/vms/{vmid}` |
| `/nodes/{node}/{qemu,lxc}/{vmid}/config?current=1` | `VM.Audit` on `/vms/{vmid}` |
| `/nodes/{node}/lxc/{vmid}/interfaces` (only with explicit LXC runtime allowlist) | `VM.Audit` on `/vms/{vmid}` |
| `/cluster/metrics/export?node-list={node}&history=0&start-time={timestamp}` (optional compact node aggregate) | `Sys.Audit` on `/`; non-propagating grant suffices. Do not grant broader privileges. |
| `/cluster/status` (only with explicit `cluster`) | `Sys.Audit` on `/`; non-propagating grant suffices for this path |

Sources: [QEMU API](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu.pm),
[LXC list](https://github.com/proxmox/pve-container/blob/master/src/PVE/API2/LXC.pm),
[LXC config](https://github.com/proxmox/pve-container/blob/master/src/PVE/API2/LXC/Config.pm),
[LXC status](https://github.com/proxmox/pve-container/blob/master/src/PVE/API2/LXC/Status.pm),
[node API](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Nodes.pm),
[network API](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Network.pm),
[cluster API](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Cluster.pm).
Configured NIC tag and trunk formats are defined in the
[QEMU network schema](https://github.com/proxmox/qemu-server/blob/master/src/PVE/QemuServer/Network.pm)
and [container configuration documentation](https://pve.proxmox.com/pve-docs/pct.conf.5.html).

VM audit permission is scoped by guest or pool, not node. Prefer
granting individual intended guests or pools; `guest_ids` further
limits the config/status queries. The adapter does not prove that a
token lacks write privileges or sees all guests; do not interpret its
successful reads as an ACL audit. No guest-agent, SSH, console, root
credential, write method or arbitrary API call is used.

## Checks and evidence

`statferry -config FILE -check` validates local settings without
network requests. `statferry -config FILE -doctor` performs one bounded
inventory poll. It requires PVE major version 9 at the API origin
and selected node. An incomplete, denied or malformed required response fails
the poll without returning partial inventory. Optional management address and namespace
observations are best-effort and do not change that requirement. HTTP redirects and proxy
configuration are not followed. TLS verifies the configured CA and
hostname; bodies are limited to 1 MiB and headers to 32 KiB. An individual
request lasts at most five seconds and a whole inventory poll at most
the configured timeout (maximum 60 seconds). Up to 256 visible rows
per guest-kind list, 256 selected guests and 4096 NICs are accepted;
larger inventories fail explicitly, not by truncation.

The doctor reports counts only. Raw config, token credentials, guest
IDs, MACs, node/bridge names, IPs and response text are not dumped, and
there is no state write or controller connection. Stable NIC keys use
source namespace, guest kind, VMID and net index. Current config includes
only allowed-bridge NICs, their configured MAC, VLAN/trunk values and
explicit administrative link-down flag. It is not evidence of a live
physical link, client IP, or traffic. Optional QEMU TAP counters are
read from the already requested current status, not from config. A valid
TAP sample is bracketed by current NIC config reads within the same
poll; missing optional revalidation drops the sample, and a confirmed
configuration change marks the guest uncertain until the next complete poll. Missing
or conflicting guest status
remains uncertain; QEMU running requires matching list/current status
and QMP running, not only a running process. Stopped guests keep their
configuration evidence.

## Optional compact node aggregate traffic

For compact PVE instances with explicit bridge identity, StatFerry also attempts
the native Proxmox GET `/cluster/metrics/export` for that already-authorized
node (exact `node-list`, latest generation only, bounded freshness).
The existing token needs additional `Sys.Audit` on `/` with propagation
disabled, which is a cluster-level read-only privilege. With privilege-separated
tokens both user and token need it. This is optional; do not grant administrator
or write privileges. If the endpoint is unavailable or denied, inventory,
guest-port status, and topology remain independent and the graph does not
receive aggregate counters.

PVE exports `net_in` / `net_out` as cumulative bytes summed over **all physical
interfaces on the node**, including interfaces outside the selected bridge.
StatFerry reports the raw totals in the synthetic device's logical uplink
interface record so UniFi can compute its own device-level chart. It does not
report these bytes on physical port 48 or on individual guest ports, does not
invent carrier, negotiated speed, duplex or physical port throughput, and does
not reconstruct totals from RRD averages. Samples must have one timestamp
and agree with the node boot epoch; missing, stale, duplicate/conflicting,
rollback or reset evidence is withheld until valid new observations. No
additional monitoring service, SSH, host agent, or PVE write permission is needed.

A real isolated PVE-only Network 11.1.61 test reported nonzero native
device-level download/upload. An earlier mixed UXG-Fiber + Flex + PVE
build reported zero native PVE rates despite valid cumulative counters
on the inform wire. That was a controller presentation issue, not proof
of no traffic. The published RC2 with optional sampled routed-client
accounting enabled subsequently showed nonzero native PVE/guest and Wi-Fi
live rates in a real mixed home network. This does not turn node-wide
physical counters into per-client traffic, or prove every client or
physical port has a rate. See [optional accounting](COMPACT_CONFIG.md#optional-observed-client-traffic).

The native PVE metric cache normally updates every ten seconds. If UniFi
inform or StatFerry polling intervals differ from that cadence, the native
short-interval graph can alternate between repeated totals (displayed as zero)
and increases (displayed over the controller's own interval). A zero on that
repeated frame does not establish that the node had no traffic. No rate is
invented to smooth this presentation. A real isolated PVE-only Network 11.1.61 API
acceptance test with ten-second polling/five-second informs showed nonzero
device-level download/upload rates on both real PVE nodes in each of four
alternating fresh-sample frames, and zero in the repeated-sample frames.
The native device API continued to omit physical port 48 counters, carrier
and speed. These checks establish native API graph inputs, not a visual
UI screenshot or per-port throughput.

Official source: [PVE metrics export API](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Cluster/MetricServer.pm)
and [physical-interface aggregation](https://github.com/proxmox/pve-manager/blob/master/PVE/PullMetric.pm).

## Optional QEMU port traffic evidence

On a current running QEMU guest with an allowed configured NIC, the
existing `status/current` response may contain `nics` counters.
StatFerry accepts only the exact `tap<vmid>i<net index>` entry with valid
nonnegative integer `netin` and `netout` bytes (including a real zero).
It never copies VM aggregate counters onto ports or borrows counters
from another TAP. Administratively down, conflicting, stopped,
uncertain, unselected or missing NICs omit traffic. Duplicate keys,
invalid counters and oversized optional maps are rejected as traffic
evidence without invalidating otherwise valid inventory.

The [PVE QEMU implementation](https://github.com/proxmox/qemu-server/blob/master/src/PVE/QemuServer.pm#L2598-L2611)
records TAP receive bytes as guest `netout` and TAP transmit bytes as
guest `netin`. For the virtual switch port, these are respectively
`rx_bytes` (VM to switch) and `tx_bytes` (switch to VM). Rates use the
existing UniFi port `rx_rate` and `tx_rate` fields in bits per second.
They require two consecutive fresh, same-scope/configuration samples,
monotonic byte counters, same QEMU PID, and node and process uptime
consistent with the elapsed bounded API request intervals. They are
omitted for absent epoch information, less than one second between
samples, counter resets, changes to the bound NIC configuration,
restart, migration, reassignment to another virtual slot, missing/stale samples or an outage. A new baseline
is established after a discontinuity. Values are held in memory only.
The existing per-response and inventory bounds still apply.

These are TAP measurements, not proof of which MAC transmitted, link
negotiation, physical carrier, physical port speed, attached clients,
guest IP, FDB, or packet/error/drop counters. Logical client inventory is
separate from the TAP observations; LXC counters are not implemented. A real PVE
read-only lab poll confirmed the optional TAP keys and increasing byte
counts on two selected VM NICs; native controller API acceptance of cumulative counters and legacy
rate fields has been verified in isolated synthetic and scoped real
QEMU lab runs. The controller derives v2 byte rates from cumulative
samples; repeated identical counters between source polls can appear
as zero in those derived fields. Reusing a virtual port for another NIC
can mix controller-maintained counter history or produce a controller-derived
rate discontinuity; StatFerry itself never computes a rate across changed
slot occupants. Browser rendering is not proven. No new API paths or ACLs
are used.

## Optional LXC namespace inventory

Disabled by default. To read live container interface evidence, add a
separate explicit allowlist under the existing Proxmox source:

```yaml
source:
  # ... existing kind, id and Proxmox settings ...
  proxmox:
    # ... existing endpoint, credentials, node and bridges ...
    lxc_runtime:
      guest_ids: [105]
```

This is not the same as the source's strict `guest_ids` list. If that
list is configured, this optional CT allowlist must be its subset.
Otherwise the runtime allowlist can include a CT which is not
currently visible on this node (for example, after migration); it
does not make the base inventory incomplete. Limit the API token to
the intended guests. There are no new ACLs, agents, or host privileges.

Only selected, currently running, non-template LXC guests with an
unambiguous configured veth on an allowed bridge are eligible.
StatFerry reads the [LXC interfaces endpoint](https://github.com/proxmox/pve-container/blob/master/src/PVE/API2/LXC.pm#L3201-L3283)
using the existing VM.Audit permission. It matches the exact interface
name and normalized unicast MAC to current config, rejects duplicate
names/MACs, and rechecks current config/running status through the
already authorized API paths. The [PVE implementation](https://github.com/proxmox/pve-container/blob/045dd6d6a753f58cd5467d2be84f5d72325fdb78/src/PVE/LXC.pm#L1305-L1348)
returns addresses from inside the container network namespace. The
modern `hardware-address` and `ip-addresses` fields are preferred;
the legacy `hwaddr` and `inet`/`inet6` forms are accepted when
consistent. The prefix accepts a JSON integer or the canonical
decimal string representation observed in PVE 9, bounded by its
address family. Only valid unicast addresses with an appropriate family
and prefix are retained; loopback, multicast, unspecified and
link-local addresses are not retained. Conflicting or duplicate
observations are omitted.

Optional requests share the existing whole-poll deadline and are
limited to five seconds per CT, including revalidation. Raw responses
retain the existing 1 MiB bound; at most 256 interface rows and 128
addresses per row are accepted. Missing, inaccessible, malformed,
stale, changed or stopped/migrated observations do not revive previously collected addresses. An explicit
lifecycle, configuration or runtime MAC contradiction marks the guest
uncertain and withdraws logical clients/counters until a new complete
poll; unavailable optional observations alone do not invalidate otherwise
valid required inventory. The read
uses no container shell, guest login or new API permission.

`-doctor` reports only eligible NICs, fresh matched interfaces and
observed address counts, never actual interface names, MACs or IPs.
Evidence is kept only for the fresh in-memory inventory, not written
to disk, logs or the controller. A namespace interface is **not**
evidence of external bridge forwarding, an active client, link-up,
reachability or per-port traffic. The logical LXC client row described below derives only from configured
NIC identity and fresh running state; enabling namespace inventory is not
required and does not add an IP to the row. No host reader or forwarding
telemetry is used; guest aggregate LXC counters are not port statistics.

## Experimental USL48 projection

After the read-only preflight, run `statferry -config FILE` on an
isolated controller with the versioned settings above. A separate
virtual USW-48-G2 identity uses the usual inform/adoption session.
The device is a virtual inventory view; its inform connectivity does
not establish that the physical node or any guest is online.

* Copper slots 1–47 are assigned from the current allowed,
  non-template VM/LXC NICs, sorted numerically by VMID, then net index.
  A guest with two NICs occupies two slots. Current stopped or uncertain
  guests occupy a labeled slot but do not receive a logical client.
  Missing, migrated, excluded or no-longer-visible guests are removed
  from the next complete inventory; remaining positions compact
  automatically. Slot 48 is the host uplink; SFP 49–52 are unassigned.
  Only the first 47 current NICs fit, with a warning for overflow.
* A fresh running guest with a unique, configured unicast MAC on an
  allowed, non-disabled NIC gets a **logical inventory wired client**.
  The controller receives a static MAC table row to represent the guest
  under the virtual switch, not a learned FDB entry, physical link,
  activity, or measured reachability. The row reflects a singular
  configured access tag, or the compact configuration's declared native VLAN
  on an untagged, unambiguous access NIC. Otherwise conventional VLAN 1
  is only a protocol filler, not a measured VLAN or confirmed network
  association.
  The same eligible logical row sets the guest's **logical link up**
  (`up: true`). Running state and an allowed configured NIC with
  `link_down` omitted or explicitly 0 are interpreted as logically connected,
  not as physical carrier or guest reachability. A stopped guest is down;
  disabled, stale, missing, uncertain, conflicting, overflow and
  migration-withheld guests are not marked up. In version 3 the ownership
  coordinator must permit publication before both the logical client and its
  link are emitted. Eligible guest slots report a **nominal 1 GbE** link
  display hint so UniFi can highlight logical connections. This does not
  measure, configure or limit a guest's speed. Physical uplink and SFP
  slots never receive this value, and no duplex is claimed. QEMU TAP
  byte counters and measured rates remain independent of this hint.
* With exactly one scoped bridge, the optional node-network read can supply
  its configured static IPv4 as the device management address. This is the
  bridge's configured address (which may include pending PVE edits), not
  proof of address assignment, reachability, or the IP of the API server.
  Denied, malformed, dynamic, ambiguous or stale values are omitted.
* A matching current LXC `netN` static IPv4 can accompany an eligible logical
  client. In compact mixed mode, an eligible guest can also inherit a
  unique fresh same-MAC RouterOS client IPv4 with the same explicit access
  tag or [declared native VLAN](COMPACT_CONFIG.md), when RouterOS
  wired client collection is enabled and PVE owns the logical row. Unknown
  untagged or trunk-ambiguous VLANs cannot be joined. Conflicting addresses are omitted without clearing port
  ownership, including conflicts with management addresses and known
  stopped and overflow guest configurations.
  This does not add probes, guest agent requests or RouterOS API permissions.
  LXC namespace IP observations are still never forwarded, logged or
  persisted. Optional real QEMU TAP byte counts and rates remain separate
  port telemetry.
* Duplicate configured MACs are checked across the whole current scoped
  inventory, including stopped NICs and overflow, before choosing the
  first 47. Self/parent identity conflicts suppress the corresponding
  logical client and the parent hint. An explicitly declared bridge
  identity is stricter: a visible selected guest NIC using that identity
  fails the preflight or stops the active session.
* Source failure or stale observations immediately clear all logical
  MAC rows, guest labels, addresses, node uptime, and TAP observations. At the next
  complete poll, the current sorted layout returns. If a guest stops or
  disappears, StatFerry stops reporting its MAC immediately. UniFi's
  client-history/aging logic can continue displaying the old association
  for a time. Isolated Network 11.1.61 tests confirmed correct client
  associations on reallocated ports while the prior clients' last-seen
  times stopped updating but their native active records lingered for
  at least 30 seconds. Do not interpret these records or native port
  history as proof of current attachment; no controller-side database
  updates or fabricated link-down are used to force expiration.

The protected `identity.json` binds the exact controller URL, model,
source ID, projection ID, selected PVE node, optional cluster and API
origin, and optional declared bridge identity. Preserve that identity
and volume to retain adoption and use separate initial state for a
different node/source/controller. Positions are **not saved**: each
complete poll derives a sorted layout anew. An old `pve-slots.json`
artifact from earlier experimental builds is intentionally neither read,
created, modified nor removed. It is unnecessary to remove it when
upgrading an enrolled identity. Old versions that still require a
persistent layout cannot restore these newly assigned positions; do not
downgrade by generating or editing a slot file. Never delete an enrolled
identity to compact port numbers.

Optional logical parent hint: if the designated parent is a USWED37
(Flex 2.5G 8 PoE) with a known MAC and copper access slot 1–8, add
under `projection`:

```yaml
  uplink: {parent_mac: '02:00:00:00:00:ff', parent_port: 2}
```

This is an operator-confirmed child-side LLDP-shaped hint from slot 48
to the specified parent position, not observed physical LLDP or an
up-link measurement. It is withdrawn on a stale/failed inventory or
identity conflict. No parent device or controller configuration is
changed, no reciprocal observation is invented, and the controller
may need independent parent evidence to place this link. Actual
parent/child placement is a stage 6 acceptance gate.

### Optional operator-verified bridge identity

By default USL48 uses a generated, locally administered device MAC.
A separate opt-in mode lets the virtual device use the actual LAN bridge
MAC that the designated upstream switch learns for the Proxmox node.
This mode is only for configurations whose `source.proxmox.bridges`
contains **exactly one** bridge. For example, before initial adoption,
the following **documentation-only** MAC illustrates the configuration
under `projection`:

```yaml
  bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:77'}
  uplink: {parent_mac: '02:00:00:00:00:ff', parent_port: 2}
```

The operator must verify the actual node and runtime bridge MAC locally
(for example, `ip link show dev vmbr0` on the selected node) and compare
it with the known live parent forwarding database (FDB) on the expected
port before selecting the option. Use a canonical lowercase,
colon-separated, nonzero unicast Ethernet MAC. Never copy the example MAC
into a real deployment. Do not use an arbitrary guest NIC, another
bridge/host identity or an identity already used by another adopted
device. If the bridge attachment or MAC is ambiguous (including duplicate
MACs or a mismatch with the live upstream evidence), keep generated mode.
Multi-bridge inventories can retain generated mode; the explicit mode
does not guess an upstream bridge or split the inventory automatically.

With a fresh, conflict-free explicitly declared bridge identity, StatFerry
announces only its own logical uplink interface (slot 48). UniFi can then
resolve the actual upstream device and port using its independent forwarding
evidence. No physical link state, speed, duplex, or LLDP neighbour is asserted.
If the controller has no matching learned parent, this cannot establish one.

The Proxmox API queries used here **do not** discover or verify the
runtime bridge MAC or the parent FDB. Neither the API endpoint nor guest
inventory is used to infer the bridge identity. StatFerry reads no new
endpoint, does not SSH to the node, and does not change node or controller
configuration. Its doctor checks that the declared MAC does not collide
with a visible selected guest NIC's configured MAC. A matching parent MAC
in the configuration is rejected. This scoped check is not a global MAC
audit: unselected/ACL-hidden guests, other nodes or bridges, or other
devices on the LAN are not proven conflict-free. With explicit mode, a
successful complete conflict-free scoped inventory is required before
opening identity state or emitting inform, and a subsequently observed
collision with a guest NIC stops the session.

Both bridge name and MAC are part of the immutable versioned identity
binding. Use a fresh dedicated state directory and arrange a clean initial
adoption in an isolated site. A change to the configured MAC/bridge, or
switching between generated and declared identity modes for an existing
state, is rejected rather than silently adopting, replacing or resetting
the saved device. Do not delete or edit an adopted state to work around
the check. The operator must separately plan any retirement or migration
of an old representation.

The optional `projection.uplink` is still only an explicit child-side
logical hint; bridge identity alone does not select a parent or prove
physical attachment. In an isolated Network 11.1.61 experiment with
**synthetic-only** USWED37 and USL48 identities, the controller's native
device API resolved the child to parent port 2 (child slot 48) with
a matching parent FDB MAC plus the child hint, even without reciprocal
parent LLDP. Child hint alone, or a different FDB MAC, did not resolve
the parent; the different MAC appeared as a wired client in addition to
the separately adopted switch. A reciprocal LLDP plus matching FDB
control case also resolved the parent. This is evidence of the native API
behavior in that synthetic fixture, not proof of real-node parent
placement, actual bridge MAC or topology browser rendering. No reciprocal
parent observation, guest client activity, IP or link-up is synthesized
by this option.

### Optional native LLDP advertisement (physical UniFi parent)

For a verified declared `bridge_identity`, standard Linux lldpd can
announce the physical host to the directly connected UniFi switch.
The switch reports its receiving port; StatFerry remains a central
container with the existing read-only Proxmox API. No additional
StatFerry agent, SSH, exporter, token, or inbound IP port is required.

Example for Debian 13/PVE 9, lldpd 1.0.18-1+b1, and one physical NIC
`nic0` directly enslaved to `vmbr0`. Confirm live bridge membership,
carrier and both MACs match the already declared bridge identity.
Do not copy this example for bonds, ambiguous/multiple uplinks or an
existing LLDP configuration without reviewing them separately.

```bash
readlink -f /sys/class/net/nic0/master
cat /sys/class/net/nic0/address /sys/class/net/vmbr0/address
cat /sys/class/net/nic0/carrier
apt-get -s install --no-install-recommends lldpd
```

On a host without lldpd, review APT's simulation and mask the service
before installation so it cannot advertise on unrelated interfaces.
The [standard daemon configuration](https://manpages.debian.org/trixie/lldpd/lldpcli.8.en.html)
below limits advertisements to the physical NIC, with the real MAC as
chassis ID and without management addresses or detailed OS identification.

```bash
(
set -eu
systemctl mask lldpd.service
apt-get install --no-install-recommends lldpd
mkdir -p /etc/lldpd.d
cp -a /etc/default/lldpd /etc/default/lldpd.before-statferry
cat > /etc/default/lldpd <<'EOF'
DAEMON_ARGS="-I nic0 -C nic0 -k -i -S Proxmox"
EOF
cat > /etc/lldpd.d/90-statferry.conf <<'EOF'
configure system interface pattern nic0
configure system hostname .
configure lldp portidsubtype ifname
configure ports nic0 lldp portdescription nic0
configure ports nic0 lldp status tx-only
configure lldp tx-interval 30
configure lldp tx-hold 4
unconfigure lldp management-addresses-advertisements
EOF
systemctl unmask lldpd.service
systemctl enable --now lldpd.service
lldpcli show interfaces
lldpcli show chassis
)
```

Expect one NIC, TX-only, matching chassis MAC, interface-name port ID
and TTL 120 seconds. If tcpdump is already installed, verify a
transmitted frame without promiscuous mode:

```sh
timeout 45 tcpdump -p -Q out -ni nic0 -e -vv -c 1 'ether proto 0x88cc'
```

Verify the physical parent's own LLDP neighbor table and native topology
after several announcements. Stop optional advertisements with
`systemctl disable --now lldpd.service`. No bridge changes or reboot
are required for this setup.

After confirming the parent evidence, test omitting the explicit
`uplink` hint while preserving the existing `bridge_identity`, source,
controller, projection and adoption state. Compact example:

```yaml
node_overrides:
  node-a:
    bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:11'}
  node-b:
    bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:12'}
```

Use real verified MACs, not the examples. On the exact v0.2.0-rc.2
image with two PVE nodes behind a real Flex Mini, removal of both
manual parent hints preserved the adopted devices and topology.
Initially only one node announced LLDP: the Mini reported it at
physical port 3, while Network still displayed the second node at
port 2 without reciprocal LLDP (cached versus independently learned
evidence could not be distinguished). Enabling the same TX-only
service on the second node produced both reciprocal Mini entries
at their actual ports 2 and 3. This verifies native parent evidence,
not universal compatibility, cable-move reconvergence or physical
slot 48 link speed. Manual hints remain available if needed.

### Optional observed PVE uplink (LLDP)

An optional per-node observer supplies the upstream switch chassis ID and
opaque port ID/description, separate from Proxmox's VM/LXC inventory. It
requires an explicit bridge identity and a single directly configured
physical Ethernet member of the Linux bridge. There is no Proxmox LLDP
neighbor API; a verified HTTPS node_exporter textfile endpoint provides the
data. StatFerry does not SSH, capture packets, install packages, or change
the node or controller to acquire this observation.

```yaml
node_overrides:
  node-a:
    bridge_identity: {bridge: vmbr0, mac: '00:00:5e:00:53:11'}
    lldp:
      exporter_url: https://pve-a-metrics.example.invalid:9100
      interface: eno1
      ca_file: /run/secrets/pve-a-metrics-ca.pem
```

The configured CA must validate the exporter certificate for the hostname
in the URL. Use a trusted host-specific exporter; keep it on a management
network and restrict who can reach it. The read is always
`GET /metrics?collect[]=textfile`, with no redirect, proxy, or authentication
headers and no PVE token sent to the exporter. The existing PVE token still
needs to read the exact named bridge and Ethernet member via
`GET /api2/json/nodes/{node}/network/{iface}`. PVE 9 may hide bridges in
the network list even when its exact Sys.Audit-protected read succeeds.
StatFerry uses that list only for supplementary conflict checking; no
broader bridge-list, global or write rights are required. Unavailable or
ambiguous membership, a bond, VLAN subinterface, OVS, or a multi-member
bridge does not produce an observed link.

#### Host-side reader

These steps are opt-in and run independently on each node:

1. Use an existing Linux [lldpd](https://github.com/lldpd/lldpd) in
   **receive-only** mode (`-r`), limited to the exact physical NIC
   (`-I eno1` in this example). Check that the current interface and
   VLAN configuration delivers the actual neighbor's LLDP frames to lldpd.
   Do not send LLDP from the StatFerry collector or change bridge forwarding.
2. Use an existing [node_exporter](https://github.com/prometheus/node_exporter#textfile-collector)
   with textfile collection and verified HTTPS. Arrange a dedicated
   textfile directory (in the example: `/var/lib/statferry-lldp`) that the
   reader can write and the exporter can read. Keep any other exported files
   and the endpoint itself scoped to trusted local systems.
3. The examples under [`tools/pve-lldp`](../tools/pve-lldp) use the host's
   Python standard library, a read-only local `ip` link query, and
   `lldpcli -f json0 show neighbors … details hidden`, run once per timer
   without privileges or IP sockets. Create a dedicated
   unprivileged user that can read the local lldpd neighbor table using the
   daemon's existing permissions. Do not make a restricted daemon control
   socket world-writable, add broad sudo, or grant packet or network privileges.
   If the packaged socket does not already allow safe unprivileged reads,
   leave the observer disabled. The example service reads
   `/etc/statferry-lldp.conf` with `BRIDGE=vmbr0`, `INTERFACE=eno1`,
   `OUTPUT=/var/lib/statferry-lldp/statferry-lldp.prom`; adapt its paths to your host
   installation. Keep the timer cadence at about five seconds and clocks
   synchronized. Install only after confirming operational access and scope.
4. Run `statferry -doctor` with the compact configuration. A passing LLDP
   line confirms one fresh host observation, not native topology rendering.
   Verify parent and port in a lab controller before treating the result as
   a working native topology link.

The reader checks live local bridge membership, MAC and carrier before
and after reading the lldpd table. Pending PVE interface configuration
cannot substitute for live membership. Only recognized guest TAP/veth
ports with confirmed kernel types are ignored; additional or unknown
uplinks result in no observation. The reader atomically replaces the metric with
an empty file when there is no unique valid observation. The schema is one
`statferry_lldp_neighbor_snapshot_unixtime_seconds` gauge with labels
`schema="1"`, `bridge`, `bridge_mac`, `ifname`, `chassis_subtype`,
`chassis_id`, `port_subtype`, `port_id`, `port_description`, and
`ttl_seconds`. Its value is the Unix time of inspecting the live neighbor
table, not a packet capture timestamp; lldpd owns the advertised wire TTL
and expiration. The reader never uses lldpcli's change age as last seen.
A stale file, empty result, malformed response, duplicate/conflicting
neighbor, or transport failure withdraws the observed row. Re-reading an
unchanged gauge does not move its 20-second expiration.

On a node with this observer configured, a manual `uplink` hint is only
an additional agreement check (matching chassis MAC and exact `Port N`
description). It is not used to substitute missing evidence. With no
observer configured, existing manual hints are unchanged. StatFerry
reports the local logical port (48) and the received port ID and description,
not remote speed, duplex, or a controller-computed port index. Some switches
advertise the same MAC as the opaque ID on every port and distinguish their
ports in descriptions such as `Port 3`; whether UniFi maps this to a numeric
parent port depends on the controller. No firmware update, native switch
configuration, or reciprocal LLDP advertisement is performed.

#### Flex Mini upstream port-number limitation

In a separate, isolated UniFi Network 11.1.61 synthetic-only experiment,
we represented an upstream USMINI (Flex Mini, firmware metadata 2.1.6.762)
and a downstream USL48 (firmware metadata 7.6.11.17272). Each test used
fresh synthetic device identities, isolated sites for the matrices,
and three post-adoption API snapshots. The expected child uplink was
logical port 48 and the expected parent port was 2.

| Synthetic input | Native device API result |
| --- | --- |
| Existing child-side logical hint (`eth1`) | Correct Mini parent, child port 48; no numeric upstream port |
| Numeric child LLDP port ID (`2`) | Same |
| Child LLDP port ID equal to the parent MAC, description `Port 2` | Same |
| Explicit top-level `uplink_remote_port` and additional child LLDP port fields | Same |
| Full child `uplink_table` row containing the remote port | Same; native uplink table empty |
| Minimal child `uplink_table` row containing the remote port | Same; native uplink table empty |
| Object replacing the child `uplink` interface string | Native uplink absent |
| Matching child MAC in synthetic Mini forwarding table | Native Mini port FDB omitted; no numeric upstream port |
| Reciprocal parent LLDP on port 2 with child chassis MAC and port ID `eth47` (no FDB) | Correct parent, child port 48 and `uplink_remote_port: 2` |
| Reciprocal parent LLDP with matching child chassis MAC, port ID and description `nic0` (no FDB) | Same |
| Reciprocal parent LLDP with matching child chassis MAC, opaque MAC port ID and description `nic0` (no FDB) | Same |

The final two snapshots in each arm agreed. These results reproduce the
missing upstream port number in the controller's device API even when the
parent switch is resolved. Depending on the frontend, it may be displayed
as `undefined` on an otherwise correctly attached switch. No child-only
encoding tested here reliably supplied the number. The reciprocal LLDP
control requires a parent-side observation; StatFerry cannot invent that
observation for a real Mini. The test did **not** establish that a physical
Mini reports a PVE host's outgoing LLDP or that the topology browser
renders a correct numeric label. The two additional positive synthetic
controls indicate that the reciprocal parent report need not use the
virtual child interface name: a matching chassis and a literal physical
port name or opaque MAC port ID also allowed the controller to resolve
parent port 2 and child port 48. No firmware, real PVE host or production controller change
was made in that synthetic experiment, and its test inputs are not
supported production configuration or proposed Inform fields.

Later real-source verification established both reciprocal Mini LLDP
entries with [standard host lldpd TX-only](#optional-native-lldp-advertisement-physical-unifi-parent),
without manual child uplink hints or changing StatFerry identities.
This does not establish measured port 48 carrier, negotiated speed or
throughput. Native aggregate traffic is independent of LLDP.
