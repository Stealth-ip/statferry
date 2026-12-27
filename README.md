# StatFerry

StatFerry shows MikroTik RouterOS telemetry in UniFi Network without replacing
your router. It runs in a separate Docker container, reads RouterOS over
API-SSL, and presents measurements in UniFi as a standalone virtual Flex 2.5G 8 PoE
switch (recommended for native Wi-Fi activity), or a virtual UXG-Fiber gateway
with an optional Flex companion.

> [!WARNING]
> **Known WAN / Wi-Fi activity limitation:** On self-hosted UniFi OS Server
> 6.0.24 with Network 11.1.61, the presence of an adopted UbiOS gateway
> (UXG or UDM) makes Network use gateway-based client-rate accounting instead
> of deriving rates from ordinary standalone APs. This also happens with
> StatFerry's virtual UXG-Fiber and persists while it is offline.
>
> In controlled tests, new Wi-Fi clients had increasing byte totals but
> missing or zero download/upload activity; previously reported rates could
> remain frozen. Stopping StatFerry alone did not restore them. A gateway
> path for client counters exists, but duplicating AP counters through it
> risks double-counting traffic; no correct native-WAN-plus-Wi-Fi fix has
> been verified for ordinary home Wi-Fi client activity. A post-RC1
> opt-in sampled RouterOS accounting path is under native acceptance; see
> [observed client traffic](docs/COMPACT_CONFIG.md#optional-observed-client-traffic-unreleased).
>
> The [switch-only mode](docs/CONFIGURATION.md#switch-only-mode-rb5009)
> is available in v0.1.0. On the same test controller,
> a standalone Flex with a third-party gateway preserved live Wi-Fi rates,
> but cannot provide the native UniFi WAN dashboard. Test in a separate site
> before adoption; do not assume that stopping an already adopted UXG
> restores normal Wi-Fi activity.
>
> The controller's native WAN Speed Test is also unsupported by StatFerry;
> opening it may make the Network UI unresponsive until the page is reloaded.

**Experimental and unofficial.** Start in a separate test site. Do not adopt
a virtual gateway alongside a real UniFi gateway. StatFerry does not configure RouterOS, forward user
traffic, or replace UniFi device management. Use a dedicated, read-only
RouterOS account and keep adoption state private.

For installations prioritizing native Wi-Fi client activity, see the
[switch-only mode](docs/CONFIGURATION.md#switch-only-mode-rb5009).
It omits virtual gateway features and does not change the physical router.

## v0.2.0-rc.1: compact mixed-source preview

The opt-in **v0.2.0-rc.1** prerelease adds a compact configuration for one
StatFerry process to represent a MikroTik router and audited Proxmox nodes.
For the published RC, use its explicit version tag
`ghcr.io/stealth-ip/statferry:v0.2.0-rc.1` (pin the immutable digest from its
[release record](https://github.com/Stealth-ip/statferry/releases/tag/v0.2.0-rc.1)).
The stable `v0.1.0` image and `latest` remain separate; the stable quick
start below is not a compact configuration example.

Example: one RB5009 as a UXG-Fiber gateway and one Proxmox API origin
for the audited nodes in a cluster. The gateway has an aggregate LAN
and no implicit Flex companion. This uses mounted read-only CA and
credential files; replace all example endpoints and create a **fresh**
dedicated state volume for `/var/lib/statferry`.

```yaml
version: 3
controller:
  inform_url: http://unifi.example.invalid:8080/inform
sources:
  mikrotik:
    kind: routeros
    endpoint: 192.0.2.1:8729
    ca_file: /run/config/router-ca.pem
    auth:
      id_file: /run/secrets/routeros_user
      secret_file: /run/secrets/routeros_password
    mode: gateway
  proxmox:
    kind: proxmox
    endpoint: https://pve.example.invalid:8006
    ca_file: /run/config/pve-ca.pem
    auth:
      id_file: /run/secrets/pve_token_id
      secret_file: /run/secrets/pve_token_secret
```

Proxmox discovers nodes with the dedicated token's verified audit scope;
use `nodes` and node overrides to restrict scope explicitly. Check the
configuration with `-check` and perform source-only read-only `-doctor`
before adoption. Use a restricted network and owner-controlled state and
secret permissions for the container (UID/GID 10001). See the full
[compact configuration guide](docs/COMPACT_CONFIG.md) and
[Proxmox privileges and limits](docs/PROXMOX.md).

A real isolated Network 11.1.61 lab verified one UXG-Fiber and two USL48
nodes Online together with their existing identities, observed WAN IPv4,
ISP metadata, SFP link and counters/rates, and four scoped VM/LXC clients
on logical ports marked up by the controller API. QEMU TAP measurements are separate from guest
logical activity; LXC per-port traffic and physical parent links were not
inferred. Gateway mode still has the WAN/Wi-Fi limitation above, even
while the adopted gateway is offline. Changing from switch-only to
Gateway requires a new identity/model and [explicit cutover/rollback](docs/COMPACT_CONFIG.md#switch-only-to-gateway-is-a-profile-change),
not an import of the old switch MAC. No production or migration success
is implied.

### Unreleased v0.2.0-rc.2 candidate

Post-RC1 builds add an explicit paired Flex LAN companion, improved logical
PVE guest links and verified IPv4 addresses, and optional native PVE node-wide
traffic counters. Eligible running guest NICs use nominal logical 1 GbE
highlighting, not a physical link-speed measurement. A scoped operator
snapshot showed 11 active guest slots and 10 displayed IPv4 addresses.
One-shot actual LLDP observations also established both PVE upstream Mini
ports; continuous discovery without an observer is not implied.

**RC2 is not released.** An exact SHA build passed isolated real mixed-source
adoption, restart, rollback and restore checks. But native PVE device-level
DL/UL rates remain zero in a mixed UXG-Fiber + Flex + PVE site despite valid
cumulative counters reaching the inform wire. A PVE-only site on the same
build reported nonzero rates. See the
[PVE aggregate traffic notes](docs/PROXMOX.md#optional-compact-node-aggregate-traffic)
for this limitation, optional non-propagating root Sys.Audit privilege and
polling cadence. No Prometheus or persistent host helper is required for
node aggregate traffic. Physical port 48 telemetry and gateway-mode Wi-Fi
activity remain limitations. See the
[unreleased candidate notes](docs/RELEASE_NOTES.md#unreleased-v020-rc2-candidate).
Stable and RC1 remain unchanged.

An unreleased opt-in [observed client traffic path](docs/COMPACT_CONFIG.md#optional-observed-client-traffic-unreleased)
uses bounded read-only RouterOS connection tracking and a dedicated
local UniFi OS Network View Only session to verify the matching LAN.
It reports only comparable sampled public IPv4 SNAT TCP/UDP traffic,
not total client/physical-port accounting, and does not invent a rate
when evidence is unavailable. An isolated Network 11.1.61 test with
real RouterOS counters and synthetic device identities verified one
native routed client reporting nonzero download and upload. This is
not proof of native home Wi-Fi, PVE device graphs, or complete traffic. No admin API key,
FastTrack changes, host helper or Prometheus is required or permitted
by this path.

## Quick start

The first stable version is [v0.1.0](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0).
The instructions below use its pinned image. See the
[release notes](docs/RELEASE_NOTES.md#v010) for verified scope and limitations.

### 1. Prepare RouterOS and UniFi

- Use a Docker host that can reach RouterOS API-SSL and the UniFi inform
  endpoint over a restricted network. The image supports Linux amd64 and
  arm64. Building it locally requires Docker Buildx.
- On RouterOS 7, use a dedicated account in a custom group with exactly
  `read,api`. Assign a server certificate to `api-ssl`. Its subject alternative
  name must match the IP address or DNS name used in `routeros.endpoint`.
  Keep the public CA certificate for the StatFerry configuration.
- The initial public release targets self-hosted UniFi OS Server 6 with
  UniFi Network 11. This is a release target, not a compatibility claim for
  every build. Use a dedicated test site that can adopt the selected virtual
  device. Copy the exact inform URL advertised for that site, including `/inform`.
  See the [compatibility matrix](docs/COMPATIBILITY.md) for test evidence.

See the [lab setup guide](docs/LAB_SETUP.md) for service access and test-site
preparation.

### 2. Configure StatFerry

In the directory where you plan to run StatFerry, create the two local directories.
If you plan to build from source, use the repository root.

```sh
mkdir -p config.local.d secrets
```

Save this example as `config.local.d/config.yaml` for a fresh
switch-only installation on an eligible RB5009. Replace the documentation
addresses with the lab endpoints. StatFerry discovers one unambiguous active main-table
IPv4 default route and eligible LAN bridge; omit the `ports` list.
For **gateway + Flex** instead, use the
[Compose quick start](docs/COMPOSE.md) or
[automatic mapping configuration](docs/CONFIGURATION.md#automatic-rb5009-mapping).
In gateway mode, other boards, ambiguous topology, or older adopted identities
with insufficient virtual WAN layout evidence require an
[explicit map](docs/CONFIGURATION.md#explicit-port-mapping).

```yaml
mode: switch-only
routeros:
  endpoint: 192.0.2.20:8729
  ca_file: /run/config/router-ca.pem
  username_file: /run/secrets/routeros_user
  password_file: /run/secrets/routeros_password
  port_speed: true
unifi:
  inform_url: http://192.0.2.10:8080/inform
  state_dir: /var/lib/statferry
switch:
  wired_clients:
    untagged_vlan: 1
polling:
  interval: 15s
  timeout: 5s
```

Choose the actual native VLAN rather than assuming VLAN 1. Omit the `switch`
block if wired-client reporting is not needed. This v0.1.0 quick start assumes
the RB5009 still routes. For an RB5009 that instead acts as a Layer 2 switch
behind another router, see [explicit switch uplink](docs/CONFIGURATION.md#explicit-uplink-for-a-layer-2-switch)
(available in source builds that include the feature, not in v0.1.0).

For gateway-only mode, omit `mode` and `switch` and use the
[gateway configuration guide](docs/CONFIGURATION.md#automatic-rb5009-mapping).

Place the CA certificate in `config.local.d/router-ca.pem`. Put the RouterOS
username and password in `secrets/routeros_user` and
`secrets/routeros_password`, respectively, one value per file. Limit access
on the host and give container UID `10001` read access to the mounted files
and traversal access to their directories. Both directories are Git-ignored.
When using an explicit map, choose non-overlapping accounting sources so
that a LAN bridge and its member ports do not count the same bytes twice.

### 3. Validate, start, and adopt

For gateway + Flex, the [Compose quick start](docs/COMPOSE.md)
provides both persistent state volumes, file-backed secrets and an offline
validation service. The following commands show the switch-only Docker CLI
alternative.

Pull the public, pinned Linux amd64/arm64 image from GitHub Container Registry
(GHCR). No registry login is required. See the
[`v0.1.0` release](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0).

```sh
IMAGE=ghcr.io/stealth-ip/statferry:v0.1.0@sha256:2a9d7def804c98ba8166032831a4ca61d713752739bd5e343705eb8c6e67f8db
docker pull "$IMAGE"
```

Alternatively, build from the repository root instead of pulling (this uses
the checked-out source, not the published release):

```sh
docker buildx build --load -t statferry:local .
IMAGE=statferry:local
```

Use fresh test state when experimenting with a separate source build;
do not replace a running deployment or its adoption volumes.

Validate the configuration and mounts before starting. The validation command
does not contact the router or controller.

```sh
docker volume create statferry-state
docker run --rm --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges \
  --mount type=bind,src="$PWD/config.local.d",dst=/run/config,readonly \
  --mount type=bind,src="$PWD/secrets",dst=/run/secrets,readonly \
  --mount type=volume,src=statferry-state,dst=/var/lib/statferry \
  "$IMAGE" -config /run/config/config.yaml -check
```

Before adoption, run the optional networked
[read-only preflight (`-doctor`)](docs/DOCTOR.md) to confirm discovery,
API-SSL and basic controller reachability. Unlike `-check`, it needs the
restricted lab network. It does not send informs or adopt devices.

After validation succeeds, start the service on a Docker host with independently
verified network restrictions. The default Docker bridge alone does not
restrict outbound access.

```sh
docker run -d --name statferry --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --mount type=bind,src="$PWD/config.local.d",dst=/run/config,readonly \
  --mount type=bind,src="$PWD/secrets",dst=/run/secrets,readonly \
  --mount type=volume,src=statferry-state,dst=/var/lib/statferry \
  "$IMAGE"
docker logs -f statferry
```

In the test site, open **Devices**, adopt the pending Flex, and check that it
comes **Online**. In **Port Manager**, confirm mapped physical ports and rates.
In gateway mode, adopt the pending UXG-Fiber instead and check WAN and LAN.
The virtual devices cannot install UniFi firmware; upgrade StatFerry itself.
Use `docker stop statferry` to stop the service and keep its adoption volume.
Reuse `statferry-state` and the exact inform URL when replacing the container
to preserve the adopted device. Keep one container attached to that state
volume at a time.

## Features and limits

- **Switch-only:** eight copper ports and SFP uplink, without virtual gateway
  or native WAN dashboard. Preserves ordinary Wi-Fi activity on the tested
  controller when no virtual gateway is adopted.
- **Gateway:** WAN and LAN link, counters and live rates; CPU, RAM and uptime
  when RouterOS supplies them. Historical WAN charts are not a release promise.
- **Optional WAN details:** SFP measurements, Netwatch latency and availability,
  and offline ISP name lookup for a public DHCP IPv4 address. ISP name and logo
  are different: logo rendering is up to the controller.
- **Optional Flex companion:** physical ports, available PoE readings and wired
  clients when the current RouterOS evidence is sufficient. Missing fields are
  not guessed; wired-client discovery does not provide per-client throughput.
- **Automatic RB5009 mapping:** single-WAN and eligible LAN-bridge discovery;
  explicit port maps remain supported. Ambiguous evidence is not guessed.
- **Port and device diagnostics:** observed STP states, Flex device temperature,
  confirmed RB5009 Loop Protect shutdowns, and read-only preflight with
  `-doctor`. Controller controls are not emulated.
- **Not included:** Matter and Thread integration.

Current hardware preflight and synthetic controller evidence are not a
general hardware/UI compatibility claim. See [compatibility](docs/COMPATIBILITY.md)
and the [v0.1.0 release record](docs/RELEASE_NOTES.md#v010).

See [optional configuration](docs/CONFIGURATION.md) for WAN, Flex and wired
clients. See [compatibility](docs/COMPATIBILITY.md) and
[release notes](docs/RELEASE_NOTES.md) to distinguish historical lab results
from the published stable release.

### Experimental Proxmox and compact RC

The compact preview and newer unreleased v0.2.0-rc.2 candidate contain an opt-in
[Proxmox inventory projection](docs/PROXMOX.md) for PVE 9: represent each
selected node as a virtual 48-port switch, map current VM/LXC NICs in
numeric order and show eligible running configured MACs as logical wired
clients with logical link-up and nominal 1 GbE for native port
highlighting. That display hint does not claim physical attachment,
carrier, negotiated link speed or learned forwarding data. Only the controller identity persists; guest port
positions are recomputed. Optional QEMU TAP measurements and restricted
read-only LXC namespace diagnostics are separate evidence. Version 3 can
run up to eight independent PVE nodes with conservative logical
ownership handoff; see the [multi-node configuration](docs/PROXMOX.md#multiple-nodes-in-one-process-version-3).
This is not part of the pinned v0.1.0 quick start. It was tested on an
isolated controller with scoped real two-node inventory; see the
[compatibility evidence](docs/COMPATIBILITY.md).

A separate [compact v3 configuration preview](docs/COMPACT_CONFIG.md)
supports RouterOS and scoped Proxmox auto-discovery in one process,
independent reconciliation and source-only read-only `-doctor`.
Compact RouterOS defaults to a single switch or gateway primary; newer
post-RC1 SHA builds support an [explicit paired LAN companion](docs/COMPACT_CONFIG.md#optional-gateway-lan-companion-post-rc1-sha-builds).
Switch/companion wired clients are explicit opt-in. Default disputed client suppression and
optional same-site PVE-preferred ownership wait for verified prior
omission. Use a fresh state root and isolated lab. For compatible
existing switch/PVE records, an explicit [offline identity import](docs/COMPACT_CONFIG.md#offline-import-of-compatible-existing-identities)
preserves adoption state without modifying the old stores.

## Documentation

- [Lab setup](docs/LAB_SETUP.md), [Docker Compose](docs/COMPOSE.md),
  [preflight diagnostics](docs/DOCTOR.md), [development and Docker](docs/DEVELOPMENT.md),
  and [testing](docs/TESTING.md)
- [Architecture](docs/ARCHITECTURE.md) and [roadmap](ROADMAP.md)
- [Public release checklist](docs/PUBLIC_RELEASE.md) and
  [GitHub CI and Container Registry](docs/GITHUB_CI.md)
- [Contributing](CONTRIBUTING.md), [security reporting](SECURITY.md), and
  [third-party notices](THIRD_PARTY_NOTICES)

StatFerry is independent of MikroTik and Ubiquiti. Licensed under [MIT](LICENSE).
