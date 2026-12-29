# ADR 0027 — Read-only sampled connection accounting

**Status:** experimental local end-to-end runtime implementation,
validated only against isolated synthetic fixtures. Native read-only session scope and actual legacy schema have been
confirmed with isolated read-only probes; real-source sampling and native UI graph
acceptance are mandatory before release or deployment.

Network 11.1.61 mixed adopted gateway sites calculate client/device
graph updates from gateway LAN client cumulative byte counters in
synthetic tests, not from downstream switch counters alone. A real
read-only RouterOS API-SSL controlled TCP download established exact
source/reply counters on one IPv4 SNAT flow. The separate source-address,
source-port, destination-address and destination-port fields were
required; combined address:port filters did not match. This is not
evidence of full per-client history, FastTrack handling, or actual WAN
physical NIC rates.

The proposed option requires compact version 3 RouterOS gateway, paired companion, explicit native VLAN 1 FDB scope, and an independently scoped local UniFi OS Network View Only account:

```yaml
controller:
  # Existing inform_url remains unchanged; this HTTPS API is independent.
  api:
    endpoint: https://unifi.example.lan
    username: statferry-reader
    password_file: /run/secrets/unifi-reader-password
    # site: default  # exact short legacy site reference, required if multiple accessible
    # ca_file: /run/secrets/unifi-ca.pem  # optional dedicated trust; default system roots
sources:
  router:
    kind: routeros
    mode: gateway
    # Existing endpoint, CA and auth fields are unchanged.
    companion:
      identity_mac: '02:00:00:00:00:31'
      wired_clients: {untagged_vlan: 1}
    client_accounting: conntrack-observed
```

The option is omitted by default and is invalid for standalone gateway,
switch-only, legacy and other source types; exactly one RouterOS gateway
source is allowed when accounting is requested. The option is explicit and default-off. Runtime requests are gated on
verified current native LAN, authenticated adopted pair and fresh source
identity. Doctor validates only local config/password/CA access and existing
source telemetry, with no controller connection or connection-table
records. Do not deploy this experimental feature as a working traffic
bridge until native acceptance is complete.

## Scoped source

A complete configured permanent ARP entry is a separate form of address
binding, not a reachability observation. When the existing observed-accounting
option is enabled, it may join a unique fresh dynamic FDB MAC in the native
bridge/VLAN only if every completeness/disabled/invalid/published flag is
explicit, the address belongs to that LAN, there are no competing MAC/IP
assignments (including a conflicting display IP), and the separate bounded
ARP read confirms the same binding type and fields. Static entries with no
advancing comparable routed flow counters emit no accounting row. A transition
between reachable and configured binding types breaks flow and cumulative
counter continuity. This qualification does not change FDB claims, normal
client addresses, Proxmox ownership, or the native controller proof. It adds
no source command and does not make permanent ARP itself proof of reachability.

Use current compact paired bridge/FDB and unique reachable or complete configured IPv4 main-table
ARP evidence for each exact native-VLAN client, never a configured guest
IP or DHCP assignment alone. Conflicting, stale or duplicate evidence
does not establish a binding. Require verified DHCP WAN lease, one
connected main LAN route and the unique active default WAN interface.
A distinct verified API-SSL session has a 512 KiB combined transport
budget, 20-command cap (including login), and two-second deadline. Before and after, require
explicit inactive FastTrack scalar state, unchanged FastTrack counters,
zero exact count-only FastTrack/HW-offloaded connections, and global
connection count at most 4096. Max 128 eligible bindings and 512 scoped
records; take exact count-only before a single scoped batch query. Exact
IP alternatives and TCP/UDP alternatives are OR groups, then ANDed with
fixed SNAT/reply/non-offload predicates. Reconfirm exact addresses in one
scoped ARP batch. Candidate evidence is at most five seconds old and
never from a future timestamp.
Abort on more records than counted, malformed replies, denial or
unsupported evidence. Never query an unfiltered connection table
for records. Reconfirm the eligible ARP binding, WAN lease, current
route set and uptime; do not log raw flow records.

Only confirmed replied TCP/UDP SNAT, no DNAT, offload, helper, dying,
expected or marked connection, and zero individual FastTrack counters
are eligible. Original source must equal the known client IP; original
destination must match reply source, and translated reply destination
must equal the verified WAN lease address. Unique longest-prefix active
main-table route must resolve to the mapped WAN. This is conservative
source-side evidence, not proof of all routing policy or total traffic.
Well-formed off-scope connections are excluded: private, CGNAT, IANA
special-use, link-local, WAN-connected subnet or known different route.
Unsupported fields, duplicate raw connection IDs or ambiguous
route/identity invalidate the entire sample.

## Ephemeral delta core

A process-keyed HMAC of the connection identifier and original/reply
tuples is retained only in memory with current counters and typed
binding; raw remote addresses/ports are not retained by the tracker,
logged, sent to UniFi, or persisted. Compare only adjacent complete
samples with unchanged route/address scope and client attachment,
source uptime progressing within two seconds of elapsed wall time and
consistent nondecreasing packet/byte
counters. New flows establish a baseline; disappeared or short-lived
flows may not be counted. A gap, rejected observation, reset, changed
binding or ambiguous record cannot generate a delta. Measured zero is
only returned when a comparable flow exists. No sampled delta is
presented as a complete historical client counter. Exact tuple and
identifier reuse could still be indistinguishable; no connection
generation token is known. This is observed sampled traffic, not a
billing/forensic accounting system.

Do not use Proxmox node-wide physical NIC counters as routed per-MAC
bytes. Never enable RouterOS tracking features, add firewall rules,
disable FastTrack, change a network, or install a host helper to make
this source work. Retain existing ownership rules. Further work must validate native LAN proof lifetime and real safe
sampling/publication before any sampling or client counters can be
activated.

Protocol references: [RouterOS connection tracking](https://manual.mikrotik.com/docs/firewall-and-quality-of-service/connection-tracking/),
[connection CLI properties](https://manual.mikrotik.com/docs/cli-reference/ip/firewall/connection/).


## Native controller proof: rejected configuration-liveness shortcut

An isolated synthetic Network 11.1.61 site emitted an accepted,
authenticated adopted GCM setparam with one enabled bridge, identification
id br0/type bridge, status comment LAN, and addresses[].cidr exactly
matching the independently read native site LAN host prefix. This is a
controller-generated configuration observation, not an inference from an
outbound inform. The parser rejects missing, ambiguous, duplicate-key,
invalid IPv4 or overlapping enabled native address evidence. It permits
only the established exact shape and never retains raw system_cfg.

The proof is ephemeral and bound to exact gateway and companion session
identities, key fingerprints, endpoint and configuration version. A
new accepted GCM setparam after session acceptance and persistence can
establish proof only when the fresh source host prefix matches. Source
mismatch, invalid configuration, key/pair/version change, contradictory
same-version evidence or a rejected/replayed reply withdraws proof.
Transport failure suspends liveness. An accepted authenticated noop with
explicit matching version and fresh nonce may refresh an existing proof,
not create one; omitted-version noops do not renew it. A synthetic isolated native LAN edit, exact normalized readback, and idle inform barrier verified that the first accepted response after config change was a fresh-nonce versionless noop. This directly disproves using that response as current LAN configuration proof. Proof liveness TTL
is twice the configured inform interval plus five seconds. No forced
reprovisioning or new controller settings; restart has no proof until
a new accepted setparam. Bounded replay memory is not a general protocol
replay defense. The older setparam-only proof is retained as test evidence, not the
runtime accounting authorization path.

## Independent local UniFi OS View Only session proof

An isolated Network 11.1.61 login under a dedicated View Only account
confirmed exactly role=custom, isOwner=false, isSuperAdmin=false,
and only network.management: ["readonly"], no Control Plane grant.
The official Integration GET with this read-only session returned 401;
the local legacy read-only site, device-basic, network list and exact
network detail returned 200 and matched the verified synthetic scope.
No admin API key or temporary elevation is needed. Never use an admin
account or a cloud credential for this option.

Configure the explicit local HTTPS origin, username, password secret
file and optional CA (system roots by default). There is no redirect,
environment proxy or insecure fallback. The only POST is the fixed
local authentication endpoint /api/auth/login with rememberMe:false.
The TOKEN session cookie is in memory only and attached exclusively to
the exact allowlisted local GET paths. Role proof is re-read before any
site/device/network data in each proof, and any non-read-only grant,
expired/changed cookie, denial or ambiguity clears the session and
withdraws evidence. Reauthentication is bounded after a cooldown; no
controller configuration writes, logout/POST queries, adoption or
forced provisioning are performed by this API client.

Implicit site discovery requires exactly one accessible site; on a
multi-site controller configure site as the exact short legacy
reference, not a display name or inferred ID. The bounded self/sites
list is checked for a unique site identity. No other site's devices or
network settings are read. Each proof checks the same site's minimal
device-basic response for exactly the adopted ONLINE enabled gateway
and companion MAC/model identities (no full device stats). The
scoped network list must contain a unique enabled untagged corporate
native LAN, same site ID, explicit flags, networkgroup LAN, and exact host IPv4/prefix of 8..30;
Network 11.1.61 legacy default LAN omits gateway_type/default/management
fields and uses UUID site/network IDs. Explicit contradictory optional
gateway/default/management flags are rejected; DHCP service ownership is
not used as evidence. Canonical UUID or historical 24-hex IDs only.
overlapping enabled subnets or additional host aliases invalidate it.
Exact network detail must equal the current selected record; cached
site and network IDs are hints, never proof. No raw account/network
configuration, cookie or client data is logged or persisted.

HTTPS proof expires within five seconds from the start of the
requests, and the whole exchange is capped at three seconds with
bounded request/response counts and bytes. Accepted authenticated GCM
noops can establish *session liveness only*, not current network
prefix. An in-flight read cannot restore a withdrawn proof. A changed
actual pair, key, cfgversion, site, native network identity, source or
router boot resets observed counter scope. A temporary liveness or
authorization outage only clears adjacency and suppresses reporting;
unchanged current bindings preserve already-observed totals in RAM
after fresh independent revalidation, never measuring across the gap.
Native counter reset and reappearance behavior is not yet established.

## Scheduling and wire behavior

A single independent serial worker receives the latest complete normal
RouterOS poll candidate. It does not block the existing telemetry or
inform loops. It reads the scoped HTTPS pair and native network, then
samples connection counters in a separate bounded API-SSL session. It
checks current accepted GCM session epoch, entire bridge/prefix, source
generation and proof again before and after source sampling and at
render. A dropped/failed/stale poll breaks adjacency; no flow is charged
across a gap. Exact stable bindings retain already observed cumulative
totals in memory only; native scope, binding or boot/session changes
reset the relevant counters. Unknown activity is omitted; actual
comparable zero remains a zero observed delta.

The gateway's existing logical LAN port alone carries current eligible
MAC-table entries (client-relative RX=download, TX=upload); no switch
attachment or PVE node/physical-port accounting is changed. No separate
client uptime/hostname, physical speed or guessed bytes are added.
Existing source/ownership rules remain the topology authority.

Optional status diagnostics report only throttled category transitions,
aggregate comparable client count and accepted GCM accounting inform
row count, never addresses/flow tuples. Inform acceptance alone does
not establish native graph ingestion.
Normal polling and inform intervals are unchanged. An accounting frame
is sent at most once for a fresh source generation, never by repeating
an older observation. At 10s normal polling and 5s inform cadence, there
will be ordinary informs without accounting; at either cadence the
five-second proof/source limits can omit an entire observation if
sampling misses its window. Shortening normal polls increases RouterOS
load and is not a default or requirement of this option. Fake HTTPS,
encrypted inform and RouterOS TLS fixtures validate this wire behavior,
not a guarantee of the native UI graph's handling of sparse frames,
counter reset, Wi-Fi client classification or real RouterOS field
availability. Continue testing these coverage limits before a stable release.

RouterOS API property absence is explicit: a field requested in `.proplist` but absent has no value (see [RouterOS API Queries](https://help.mikrotik.com/docs/spaces/ROS/pages/47579160/API)). The exact batch count and data predicates also require a missing `connection-mark`, empty value, or `no-mark`; returned explicit marks invalidate that interval. This supports the actual unmarked RouterOS response without treating any other missing field as known.

To avoid an equal-cadence source/inform phase lock, the optional gateway can wait once at its already scheduled successful adopted inform for current worker completion (at most half the configured interval, maximum three seconds). No extra inform or source requests, no extension of freshness; retry/adoption, non-opted-in devices and other source/companion polls are unchanged.

Isolated Network 11.1.61 actual-source acceptance with synthetic adopted device identities verified one comparable routed client, an accepted authenticated accounting inform and nonzero native download/upload on one gateway-associated client across two readbacks. The subsequently promoted exact RC2 image showed nonzero selected home Wi-Fi and PVE/guest rates as well. These are narrow positive observations, not proof of complete accounting or every sparse/reset case.
