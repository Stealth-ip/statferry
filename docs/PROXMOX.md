# Proxmox inventory projection (experimental)

Stages 4 and 5 of [ADR 0022](adr/0022-compiled-in-source-adapters.md)
introduce read-only Proxmox VE inventory and its USL48 switch projection.
The adapter and inform session have been tested with synthetic PVE 9
responses over verified TLS and a loopback controller. A scoped token
on a real PVE 9 node also passed the read-only preflight and the
virtual USW-48-G2 appeared online in an isolated Network 11.1.61 UI
with measured node uptime. Full ACL, native port-label rendering and
real downstream attachment acceptance are still pending. Do not deploy
to a production controller yet.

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
| `/nodes/{node}/qemu`, `/nodes/{node}/lxc` | lists filtered by `VM.Audit` on `/vms/{vmid}` |
| `/nodes/{node}/{qemu,lxc}/{vmid}/status/current` | `VM.Audit` on `/vms/{vmid}` |
| `/nodes/{node}/{qemu,lxc}/{vmid}/config?current=1` | `VM.Audit` on `/vms/{vmid}` |
| `/cluster/status` (only with explicit `cluster`) | `Sys.Audit` on `/`; non-propagating grant suffices for this path |

Sources: [QEMU API](https://github.com/proxmox/qemu-server/blob/master/src/PVE/API2/Qemu.pm),
[LXC list](https://github.com/proxmox/pve-container/blob/master/src/PVE/API2/LXC.pm),
[LXC config](https://github.com/proxmox/pve-container/blob/master/src/PVE/API2/LXC/Config.pm),
[LXC status](https://github.com/proxmox/pve-container/blob/master/src/PVE/API2/LXC/Status.pm),
[node API](https://github.com/proxmox/pve-manager/blob/master/PVE/API2/Nodes.pm),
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
and selected node. An incomplete, denied or malformed response fails
the poll without returning partial inventory. HTTP redirects and proxy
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
physical link, client IP, or traffic. Missing or conflicting guest status
remains uncertain; QEMU running requires matching list/current status
and QMP running, not only a running process. Stopped guests keep their
configuration evidence.

## Experimental USL48 projection

After the read-only preflight, run `statferry -config FILE` on an
isolated controller with the versioned settings above. A separate
virtual USW-48-G2 identity uses the usual inform/adoption session.
The device is a virtual inventory view; its inform connectivity does
not establish that the physical node or any guest is online.

* Copper slots 1–47 are allocated to current non-template VM/LXC NIC
  configurations on allowed bridges. A guest with two NICs takes two
  slots. Port labels encode VM/CT, VMID, net index and the fresh guest
  process status (running, stopped, uncertain or conflict).
* Slot 48 is reserved for the host uplink. SFP 49–52 are unassigned.
* A current configuration and running process do **not** prove that
  a NIC is linked or that its MAC is currently attached. No active
  wired-client rows, guest IP, rate, byte counts, speed or positive
  link-up are fabricated. Valid nonnegative integer uptime comes only
  from the selected node's status response while the inventory is fresh;
  missing, invalid or stale uptime is omitted. All MAC tables are explicitly
  empty. A confirmed stopped guest is negative evidence only.
  Independently confirmed downstream attachment would be needed for
  client rows in a later change. Port labels, not online client icons,
  are the current PVE-only representation; actual controller rendering
  still needs verification.
* Source failure immediately withdraws fresh labels to reserved status;
  stale observations expire in memory. A missing/migrated guest retains
  its reserved slot, not a live attachment. Duplicate configured MACs
  (including a local/parent identity conflict) produce a warning and
  conflict labels, never duplicate clients.

The protected `identity.json` binds the exact controller URL, model,
source ID, projection ID, selected PVE node, optional cluster and API
origin. Use a different initial state directory for a different node
or source endpoint. The owner-only `pve-slots.json` contains only
stable append-only assignments (kind, VMID and net index in the bound
namespace), not MACs, status, IP, traffic or history. Preserve both
files together. Reordering inventory, changing a guest MAC, restarting
the service or stopping a guest keeps its slot. Slots are never freed
automatically after disappearance: the token may have lost access or
a guest may return. At most 47 keys can be assigned, including reserved
keys. Overflow reports unassigned NICs explicitly without renumbering.
A missing or invalid slot file for an adopted identity is a startup
failure, not permission to reallocate. Do not edit the slots file.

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
