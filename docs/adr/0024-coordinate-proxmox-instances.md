# ADR 0024: Coordinate multiple Proxmox instances in one process

Status: implemented, synthetic validation; real multi-node acceptance pending.

## Context

One virtual USL48 represents one selected node. Multiple nodes should
work without one daemon per node or persisting VM/CT-to-port assignments.
A migrated guest may be reported temporarily by both node APIs.
An ambiguous logical client or rate is worse than a missing one.
The existing single-node configuration and adopted v2 identity must
remain compatible.

## Decision

Version 3 is a strict PVE-only envelope around one to eight full v2
instances. Each instance has an independent verified API scope,
state directory, identity and inform session. Local cross-instance
structural conflicts fail preflight before write probes. Initial polls
form a bounded cohort; healthy node workers continue independently of
failed siblings. A declared physical bridge identity requires a
successful fresh conflict-free source poll before activation; expired
initial-cohort proof is retried.

A coordinator serializes validated inventory commitments and inform
snapshot preparation in memory. Its conflict checks include every
selected configured NIC, including stopped and overflow guests, and
duplicate guest VMIDs within an explicitly equal canonical API origin.
Known projected and parent identities are reserved. Conflicting logical
rows and traffic are omitted, with baselines reset. Slot positions
remain ordered by VMID and NIC index on each node, not persisted.

The coordinator reserves the actual outgoing logical ownership before
sending any adopted frame. Failed or uncertain exchanges leave
reservations intact. A confirmed accepted omission removes earlier
claims for that exact node and snapshot. HTTP204, HTTP404 and unverified empty HTTP200 are not confirmation;
only a verified nonempty HTTP200 inform response accepted by the
session handler is. Migration stays withheld
until the old node's outstanding claim is relinquished. Pending claims
are bounded without forgetting an unacknowledged claim. No network
I/O is performed within the coordinator mutex.

## Consequences

The new owner may temporarily omit a migrating guest if an old
controller connection fails; unrelated guests and nodes keep updating.
If a node's scope or identity is permanently invalid, its remaining
claims may suppress disputed guests until a process restart. Historic
controller cache entries and state across a process restart are outside
the in-memory wire handoff guarantee. Initial current inventory cannot
establish historical controller ownership. No controller adoption or
guest-state updates are performed beyond the normal per-switch inform.
No additional API paths, permissions, SSH, external host reader,
database or persistent slot map are introduced.

See the [configuration and limitations](../PROXMOX.md#multiple-nodes-in-one-process-version-3).
