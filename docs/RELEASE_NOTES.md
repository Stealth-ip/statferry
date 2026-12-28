# Release notes

## [v0.2.0](https://github.com/Stealth-ip/statferry/releases/tag/v0.2.0)

Second stable release. Promoted the exact v0.2.0-rc.2 OCI index using
[successful digest-only publication](https://github.com/Stealth-ip/statferry/actions/runs/52357074347)
after explicit approval. No rebuild; `v0.2.0` and `latest` both resolve
to the same immutable index. v0.1.0 and both v0.2.0 RC tags remain unchanged.

```text
ghcr.io/stealth-ip/statferry:v0.2.0@sha256:de089dcae53736c9d06be74d1da0050713a954b1820ed05e6fd07dec748d3c77
```

| Artifact | Digest |
| --- | --- |
| Source | `652fa5f3e1bd3781b239941f01d3b3bed1c395d3` |
| OCI index | `sha256:de089dcae53736c9d06be74d1da0050713a954b1820ed05e6fd07dec748d3c77` |
| Linux amd64 | `sha256:81d1fa5512fc97491b69b215c10c051c61491e0f8eb7bc0246bae00a35c8ad65` |
| Linux arm64 | `sha256:d5dbbcd65b24838a3d0a77f42b8f851933947a3de8faa84faf5bab1611d48c96` |

Includes all changes and limitations in the [RC2 record](#v020-rc2).
The [compact v3 configuration](COMPACT_CONFIG.md) and [Compose examples](COMPOSE.md)
now use the same stable image, retain the legacy RouterOS-only schema, and
keep compact state separate. TP-Link and Docker sources remain future work.

Final independent source security/correctness review found no release
blocker; fresh internal race tests, targeted CLI race tests and go vet
passed on the exact binary source. The final isolated amd64 Network
11.1.61 real-source acceptance used exact extracted published RC1/RC2
binaries and fresh lab identities, never production adoption state:

- PVE-only: clean RC1 adoption, RC2 upgrade/restart, RC1 rollback and RC2
  restoration retained both identities and working logical guest ports;
  both PVE devices showed positive native DL/UL in RC2.
- Mixed: fresh RC2 adoption of UXG-Fiber, Flex and two PVE nodes, 16
  successful source-only doctor checks, native WAN and Flex link evidence,
  and restart preserving all four identities. Observed sampled accounting
  inform was accepted; mixed PVE native device graph rates remained zero in
  this lab run. Earlier real home verification showed selected nonzero
  client rates; full mixed-rate coverage is not claimed.
- The real home configuration removed manual PVE uplink hints while
  retaining verified bridge identities; optional Debian lldpd TX-only
  produced both physical Mini parent LLDP entries. Cable-move and
  post-reboot topology reconvergence remain unverified.

All publishers were stopped cleanly and temporary lab access was removed.
No native arm64 runtime, real guest lifecycle/migration, full traffic
accounting, physical PVE slot speed or native WAN Speed Test is claimed.
A future improvement is increasing backoff on persistent optional
read-only controller proof mismatch; missing evidence remains omitted.

## v0.2.0-rc.2

[Published prerelease](https://github.com/Stealth-ip/statferry/releases/tag/v0.2.0-rc.2).
Exact source `652fa5f3e1bd3781b239941f01d3b3bed1c395d3`;
[successful main CI](https://github.com/Stealth-ip/statferry/actions/runs/52182332190)
and [digest-only promotion](https://github.com/Stealth-ip/statferry/actions/runs/52247632068).

| Artifact | Digest |
| --- | --- |
| OCI index | `sha256:de089dcae53736c9d06be74d1da0050713a954b1820ed05e6fd07dec748d3c77` |
| Linux amd64 | `sha256:81d1fa5512fc97491b69b215c10c051c61491e0f8eb7bc0246bae00a35c8ad65` |
| Linux arm64 | `sha256:d5dbbcd65b24838a3d0a77f42b8f851933947a3de8faa84faf5bab1611d48c96` |

The RC2 image is byte-identical to the exact previously published SHA index;
no rebuild or stable/latest/RC1 promotion occurred at that time.

### Changes

- Explicit paired gateway/LAN companion, independent identities, and
  conservative client ownership across RouterOS and PVE.
- Verified bridge identity, logical uplink hints, refreshed USL48 metadata,
  eligible VM/LXC guest NICs highlighted using nominal logical 1 GbE,
  and IPv4 display when evidence is unambiguous. This is not physical
  PHY or forwarding evidence.
- Native PVE node-wide cumulative network counters in the device
  interface record. Optional read-only API collection for the exact node
  requires additional non-propagating Sys.Audit on / for the existing
  token (and its user with privilege separation). No Prometheus, SSH,
  persistent host helper or write permission is needed. Inventory and
  logical topology remain independent if metrics are unavailable.
- Documented Mini upstream port inference and optional actual LLDP
  observations; child-side hints alone do not establish a numeric
  upstream port in the controller. Subsequent exact-image verification
  with standard host lldpd TX-only confirmed two real parent-side Mini
  LLDP neighbors without manual uplink hints.

- Optional compact paired RouterOS sampled client accounting:
  independent verified HTTPS UniFi OS Network View Only session, exact
  matching site/native LAN and current source scope, bounded read-only
  conntrack counters, and fresh gateway LAN MAC-table publication only.
  No API key/administrative credentials, RouterOS feature changes or
  physical/PVE counter synthesis. Both 5s and 10s source polling with
  5s informs pass synthetic end-to-end wire fixtures. The actual
  read-only role, legacy site/device-basic/network schema and normal Go
  TLS trust were confirmed in isolated Network 11.1.61 probes. A later
  real-source amd64 build (`4a8d45f2ca9766e2e0a1cdd12d7aa011e2e493ec`),
  with synthetic adopted device identities, reported one comparable
  routed-client observation, an authenticated accepted accounting inform,
  and nonzero native download/upload on one gateway-associated client
  across two readbacks.

### Validation and limitations

An earlier isolated real-source amd64 mixed-site build passed adoption,
restart, rollback and restoration preserving four identities, WAN and
logical guest links. Earlier mixed-site native PVE rates remained zero
despite valid node counters; PVE-only native rates were positive. The
RC2 real-source lab with synthetic adopted identities then observed an
accepted measured gateway accounting inform and one native routed client
with both DL/UL. The exact RC2 image was subsequently deployed in a real
home network, where visual native WAN, topology, both PVE nodes, selected
LXC guests, and a Wi-Fi client's nonzero live download/upload were observed.
This is a scoped positive result, not universal compatibility or coverage.

- Opt-in observed accounting is a sampled lower bound of eligible public
  IPv4 SNAT TCP/UDP, not full client accounting, DPI or 24-hour Internet
  Activity. Missing or ambiguous evidence is withheld, not fabricated.
- Repeated PVE cache frames and sparse/short-lived/offloaded flows may
  lead to momentary zero or absent rates; no synthetic smoothing.
- Physical port 48 speed, carrier and aggregate port traffic are not
  inferred. Optional standard host LLDP provides real reciprocal parent
  evidence; no persistent StatFerry helper is installed. Cable-move and
  post-reboot topology reconvergence remain unverified.
- Gateway-mode Wi-Fi rates remain limited without the opt-in accounting;
  native WAN Speed Test is unsupported. Native arm64 runtime and real
  guest start/stop/migration remain unverified.

See [Proxmox traffic evidence and limits](PROXMOX.md#optional-compact-node-aggregate-traffic)
and [compact configuration](COMPACT_CONFIG.md).

## v0.2.0-rc.1 candidate scope

A separate prerelease for compact mixed RouterOS and Proxmox sources.
Its exact source SHA, OCI index and platform digests are recorded in the
[GitHub prerelease record](https://github.com/Stealth-ip/statferry/releases/tag/v0.2.0-rc.1)
when promoted; the compact schema is not part of stable v0.1.0.

- Compact v3 named sources, scoped multi-node PVE discovery, one process,
  separate device identities and read-only source diagnostics.
- Logical ordered VM/LXC slots, green eligible logical clients, scoped QEMU
  TAP byte/rate measurements, independent source handling and conservative
  optional cross-source ownership coordination.
- Compact gateway WAN DHCP lease and SFP telemetry when observed, ISP/ASN,
  and fixed safe inform rejection classifications without raw reply logging.
- Explicit offline compatible switch/PVE state import, fixture-tested. A
  switch-to-gateway model change is a separate fresh-state cutover, not an
  import of the old switch identity.

A bounded isolated amd64 real-source test preserved three existing adopted
identities (one UXGA6AA gateway and two USL48 virtual switches) with native
WAN telemetry and four scoped guest clients on green logical ports. Scope
and remaining limits are in [compact configuration](COMPACT_CONFIG.md#verified-isolated-mixed-source-scope)
and [compatibility](COMPATIBILITY.md). No production deployment or physical
PVE parent links were established. Native Wi-Fi live rates can remain suppressed
on the tested controller with an adopted virtual gateway, even when offline;
native WAN Speed Test remains unsupported. This prerelease did not
promote stable or `latest`.

## [v0.1.0](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0)

First stable release of the experimental, unofficial project.

- Standalone [switch-only RB5009 mode](CONFIGURATION.md#switch-only-mode-rb5009)
  preserves native Wi-Fi activity on the tested controller, without native WAN
  telemetry. Gateway and companion remain available.
- Automatic ISP ASN metadata, version logs and `-version`, updated Flex
  firmware presentation metadata (not actual UniFi firmware).
- Includes the read-only telemetry, auto-mapping and doctor features of RC3.

The image is `ghcr.io/stealth-ip/statferry:v0.1.0@sha256:2a9d7def804c98ba8166032831a4ca61d713752739bd5e343705eb8c6e67f8db`
(source commit `4528d5cc33f25d082040824176503680a0f6b01a`).
Both `v0.1.0` and `latest` initially reference the same verified OCI index;
no rebuild was performed.

| Platform | Digest |
| --- | --- |
| amd64 | `sha256:304eaa3bfaf623ddd1a7738fc8373922ae84019d0e15577cb1ddc873e09ddd60` |
| arm64 | `sha256:93787c5565f51055ccab2de3171e114eda020adda0b3c6342bf4d19f2f01f6d8` |

Standard and race tests, both architecture builds, and public index/manifest
and config checks passed. A physical RB5009 switch-only deployment showed
ports, PoE and recovered native Wi-Fi rates; isolated controller fixtures
verified switch-only presentation and Flex firmware metadata.
Native arm64 runtime and all hardware/topology combinations remain unverified.
Gateway mode can suppress standalone AP client rates while the virtual
gateway remains adopted, even offline. Native WAN Speed Test and virtual
firmware updates are unsupported. See [compatibility](COMPATIBILITY.md).

## [v0.1.0-rc.3](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.3)

- Current, read-only STP observations for confirmed mapped physical LAN
  bridge ports ([ADR 0016](adr/0016-report-observed-stp.md)).
- Device temperature on the adopted Flex from an explicit RouterOS board
  sensor, or CPU sensor if no board sensor is present
  ([ADR 0017](adr/0017-report-observed-device-temperature.md)).
- Observed Loop Protect shutdowns for specifically mapped RB5009 Flex LAN
  slots; no recovery controls or inferred link health score
  ([ADR 0018](adr/0018-report-observed-loop-protection.md)).
- Automatic discovery for eligible RB5009 measured configurations without
  a gateway port list: one unambiguous main-table IPv4 default route and
  eligible LAN bridge, with existing explicit mappings retained
  ([ADR 0019](adr/0019-discover-rb5009-wan-lan.md)).
- [Read-only preflight (`-doctor`)](DOCTOR.md) for actual API-SSL,
  accounting mappings, sensor availability and basic controller reachability.
- [Docker Compose](COMPOSE.md) installation example with file-backed secrets,
  two state volumes and a networkless offline check.

The public multiarch image is
`ghcr.io/stealth-ip/statferry@sha256:d4ca6a651f60ed5256edf8fb8f8ccdaa0e9c414887d096891cdcf335fdee2601`
(source commit `01ef4e78e2fa4e6b455db21801c6aab70c229e5b`).
The Linux platform manifests are:

| Platform | Digest |
| --- | --- |
| amd64 | `sha256:5a071577576323217f138dfb0dc63303a73f3d306dcffa898133995d4a30086d` |
| arm64 | `sha256:746b999945f5143d97a1a875e38f6498de801de3050ad27b950678d7934a1918` |

Standard and race Go tests and both architecture builds passed. The exact
index, platform manifests and image configurations were verified anonymously.
The public version tag refers to the same OCI index without rebuilding.

### Validation and limitations

- An amd64 Docker Compose test on the exact published image verified real
  networkless configuration/mount validation, two fresh UID/GID 10001 state
  volumes and runtime isolation flags. Using a host-network override only
  on the disposable test runner for loopback TLS RouterOS and UniFi protocol
  fixtures, the virtual gateway and companion adopted, reported
  measured fixture counters through automatic WAN/LAN mapping, and preserved
  both identities and counters when the container was replaced. This is
  synthetic adoption evidence, not fresh adoption on a real UniFi controller.
- A read-only `-doctor` run on an actual RB5009 confirmed successful
  API-SSL reads, an unambiguous WAN and its eligible Flex LAN mapping,
  negotiated link speed, SFP optics and module temperature, PoE inventory,
  power and budget, device temperature, and controller TCP reachability.
  No inform or configuration change was involved. This verifies preflight
  readings, not every port's rendered telemetry, actual link utilization or
  controller adoption.
- Isolated synthetic informs on Network 11.1.61 showed a discarding-port
  warning, Flex temperature and a Loop Protect **System Log** event.
  A physical loop-induced shutdown, other models' fault behavior, and
  anomaly scores were not validated.
- Native arm64 runtime, current real-controller fresh adoption and full
  hardware telemetry rendering, including LLDP topology and wired-client
  display, remain separate tests. Upgrade/rollback of this exact image
  on a real controller is not claimed. Prior RC1 laboratory evidence is
  retained below.

## [v0.1.0-rc.2](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.2)

- Report observed LLDP neighbors on unambiguously mapped LAN ports, preserving
  the advertised remote port ID (#12).
- Report measured RX/TX packet, error and drop counters when RouterOS provides
  them (#11).
- Bound RouterOS duration parsing with signed integer validation (#10).
- Clarify installation and Flex companion setup (#9).

The public multiarch image is
`ghcr.io/stealth-ip/statferry@sha256:d1765e08c1f8133ab51fa6e506d0cd4bc6850e9bcfef4e7c8a8374d9652ce20e`
(source commit `966ee7e8946f74802a08022a19d8ee73c81c07ca`).
Standard and race Go tests, multiarch build and GHCR metadata checks passed.
Both platform manifests, configs and layers were verified without registry
credentials. The version tag refers to the same OCI index without rebuilding.

Lab tests on UniFi Network 11.1.61 confirmed retention of synthetic LLDP
observations and their withdrawal, as well as retention of port counters.
LLDP reports only observations available from RouterOS; neighbors absent from
its neighbor API are not fabricated. Native arm64 runtime, physical SFP/PoE,
and real AP topology rendering are not verified for RC2.

## [v0.1.0-rc.1](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.1)

First experimental prerelease of StatFerry for RouterOS 7 and self-hosted UniFi OS
Server 6 / UniFi Network 11. StatFerry presents read-only RouterOS telemetry
through a virtual UXG-Fiber gateway and optional Flex 2.5G 8 PoE companion.

- Live WAN/LAN port telemetry, traffic counters, device health and uptime.
- Automatic LAN port mapping for identified RB5009 devices, with manual
  overrides available when needed.
- Optional SFP and PoE observations, Netwatch SLA probes, wired-client
  observations and offline ISP name lookup when the relevant RouterOS data
  is available. The controller determines how these are displayed.
- Docker image for Linux amd64 and arm64; see the immutable RC1 image in its
  [release](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.1).

### Validation and limitations

The candidate was exercised on RouterOS CHR 7.24.7 with self-hosted UniFi OS
Server 6.0.24 and UniFi Network 11.1.61 (build 38169) on Linux amd64. Fresh
adoption, reconnect with persistent identities and upgrade of an existing pair
passed. Rollback to the prior lab image and the return to the candidate also passed,
with persistent identities, the existing logical uplink and advancing counters.

The arm64 image was built and pulled successfully but was not run on native
arm64 in this validation. Physical SFP and PoE, fresh logical uplink rendering,
wired-client display, SLA visualization and ISP logo rendering were not
validated in this lab run. Historical WAN charts, per-client throughput, Matter
and Thread are not release features or claims of compatibility.

For exact image identity, tested scope and remaining limitations see the
[release candidate record](RELEASE_CANDIDATE.md) and
[compatibility matrix](COMPATIBILITY.md).
