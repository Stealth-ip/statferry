# Proxmox inventory preflight (experimental)

Stage 4 of [ADR 0022](adr/0022-compiled-in-source-adapters.md) introduces
the read-only Proxmox VE inventory adapter. It **does not create or adopt
a UniFi device**. The isolated controller test from stage 3 did not
contact Proxmox. This adapter has been tested with synthetic PVE 9 API
responses over verified TLS and checked against upstream API source;
a real node and its ACLs remain to be verified before claiming support.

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
configuration evidence. Guest migration, capacity and stable slot
allocation are the next stage; the actual projection is disabled.
