# Compatibility

The following rows describe validation targets. Observed results for synthetic
adoption, the standalone collector, and the measured bridge are below. See the
[release-candidate run](RELEASE_CANDIDATE.md) for the paired architecture
results and the remaining UniFi presentation checks.

| Component | Initial target | Evidence needed |
| --- | --- | --- |
| Router (MVP lab baseline) | MikroTik CHR with RouterOS 7 | Exact CHR version and license tier, hypervisor and virtual NIC type, API-SSL, permissions, resource fields, virtual interface counters |
| Physical router (separate validation) | RB5009 with RouterOS 7 | Exact hardware variant and version, physical port mapping and counters, hardware-specific features and offload behavior |
| Emulated gateway | UXG-Fiber, upstream model ID `UXGA6AA` | Lab adoption, stable reconnect, visible counters, health, and port layout |
| Optional companion for the public candidate | Flex 2.5G 8 PoE | Validate adoption and reconnect, slot and client placement, link and PoE presentation in the documented Network 11 lab tuple |
| Controller (v1 minimum) | UniFi OS Server 6 and UniFi Network 11 on a dedicated lab deployment | Exact OS Server version and Network build, site gateway eligibility, retained identities, fresh counters, and wired-client records |
| Distribution | Docker on Linux amd64 and arm64 | Startup, polling, inform, and state persistence on each architecture |

The Network 11 and Flex row values are release acceptance targets, not a
complete matrix of verified builds. Results recorded below
on earlier controller versions are historical observations. See the
[controller support decision](adr/0008-unifi-controller-v1-support.md).

The upstream profile supplies a starting identity and layout. Treat upstream
adoption results as evidence about its emulator only. Exact controller builds
can differ in provisioning, accepted payload fields, and UI behavior.
Record adoption, reconnection, counters, health, and port mapping separately
for each tested tuple. See the [testing guide](TESTING.md) and
[emulator ADR](adr/0002-evaluate-unifi-emu.md).

## Synthetic companion switch probe

On 2026-12-03, a temporary `USL8LP` probe adopted on isolated UniFi OS Server
5.1.42 with Network 10.5.67 (build 35187). The device API returned seven
independent synthetic RX and TX counter pairs, changed only the selected
pair when its sample increased, and omitted the counters for an unavailable
sample. Native Port Manager displayed distinct nonzero byte totals and rates
for all seven measured positions. Native Topology displayed both device
labels without a connecting edge while the original UXG-Fiber remained
adopted and offline. Selective live refresh remained unverified in the
synthetic run. The local controller API created and removed a separate
disposable site with the original offline gateway preserved. The switch
appeared as globally Pending. Adoption and native views in the new site
remain unverified.
See [ADR 0006](adr/0006-evaluate-eight-port-unifi-layout.md#synthetic-controller-result-on-2026-12-03)
for the cleanup result and remaining validation.

## Measured companion pilot

On 2026-12-03, StatFerry `7cb1cf5` ran on Docker Desktop as a `linux/arm64`
container with Engine 29.9.3. It read one SFP WAN and seven Ethernet LAN
sources on an RB5009 through the fixed read-only API-SSL projections. On
isolated UniFi OS Server 5.1.42 with Network 10.5.67 (build 35187), the
existing UXG-Fiber and Lite 8 PoE were Online together. Port Manager showed
eight `In Use` rows with positive rates and two disconnected model
placeholders in `All Ports`. Topology displayed both labels without a
connecting edge. T11 remains open.
See the [measured pilot in ADR 0006](adr/0006-evaluate-eight-port-unifi-layout.md#measured-companion-pilot-on-2026-12-03).

## Synthetic adoption pilot

On 2026-11-29, the Linux amd64 image ran on Debian 13 with Podman 5.4.2 in the
dedicated UniFi lab VM on Proxmox VE 9.2. The controller ran UniFi OS Server
5.1.42 and UniFi Network 10.5.67 (build 35187). The image configuration ID was
`sha256:9315f1ff956de0a6c9bf437a96e8c112536cf1f30f855d65d49453655a9fff95`
and its imported manifest digest was
`sha256:cde4df75cfb5af8a563c277dba131664ad181abe8ccb36595984d19892ea43ea`.

- The local Devices view displayed the synthetic `UXGA6AA` as pending, then
  Online after manual adoption. The bridge persisted the adopted session and
  its configuration version and negotiated GCM. Three successive heartbeat
  observations advanced with the device Online.
- Stopping and starting the process in the same container produced a new PID.
  A subsequent container replacement produced a new container ID and reused
  the named volume. Both runs preserved the persisted state byte for byte and
  each advanced two more Online heartbeats for the same controller record,
  device MAC, and adoption timestamp.
- The bridge used the controller's exact advertised inform URI. A lab-only
  relay in a dedicated guest network namespace forwarded that address to the
  controller's loopback listener because the guest's own advertised address
  timed out from inside the guest. The bridge namespace had no default route.

This result covers synthetic telemetry on the recorded amd64 setup. Measured
field presentation and arm64 live reconnect remain separate test targets.

## RouterOS collector pilot

On 2026-11-29, a standalone Linux amd64 build of the collector ran within the
isolated management network of the Proxmox VE 9.2 lab. It authenticated to
MikroTik CHR 7.24.7 long-term x86-64 with the dedicated `read,api` user and
verified the TLS chain and router identity before logging in. The guest ran
with VirtIO NICs and the free CHR license tier.

The following API-SSL projections returned the CPU, memory, uptime, and
link and cumulative RX/TX values of both virtual WAN and LAN interfaces.

| Command | API arguments |
| --- | --- |
| `/system/resource/print` | `=.proplist=cpu-load,total-memory,free-memory,uptime` |
| `/interface/print` | `=stats=`, `=.proplist=name,running,disabled,rx-byte,tx-byte` |

The standalone run verifies collection. The combined pilot below tests how
those observations reach the controller.

## Physical port inventory

T10 was checked on the designated RouterOS CHR 7.24.7 long-term x86-64 VM.
A native Linux amd64 StatFerry binary built with Go 1.27.4 ran the standalone
`-inspect-ports` command using the restricted API-SSL account and a
RouterOS-only configuration. All three VirtIO Ethernet interfaces reported
distinct current and factory names, known link state, and separate RX and
TX byte counters. The test restored the CHR to its stopped state.

A synthetic fixture covers eight separate interfaces with one SFP and
seven Ethernet ports, large unsigned counters, missing data, and duplicate
identities. Physical SFP behavior and the eight-port UniFi representation
remain separate checks. See the [T10 and T11 acceptance criteria](IMPLEMENTATION_PLAN.md#test-matrix),
the [Ethernet fields](https://manual.mikrotik.com/docs/cli-reference/interface/ethernet/),
and the [interface counter fields](https://manual.mikrotik.com/docs/cli-reference/interface/).

### RB5009 PoE-Out inspection (MU-25)

On 2026-12-08, the read-only API-SSL profile on RB5009UPr+S+ with
RouterOS 7.25.2 returned eight PoE-Out inventory rows for nine physical
ports. The one-shot PoE monitor reported five powered outputs with
bare numeric power values such as `1.6` and `7`. The previous
`-inspect-ports` build recognized delivery but dropped these values
because it expected a `W` suffix.

The corrected inspection, run in a temporary container using the same
read-only profile, reported 1.2–6.3 W across the five powered outputs.
It reported no wattage on the three outputs waiting for load and no
PoE observation on SFP+. Explicit zero watts is covered by a CLI
fixture. This hardware sample contained no explicit zero. No port
configuration or power state was changed.

The active test controller's device API showed the same link speeds as
the independent Ethernet monitor for WAN slot 5 and companion slots
2–8. Companion slot 5 was at 100 Mbps and the other mapped slots were
at 1 Gbps. The current port records did not contain PoE fields. The
inspection is local and does not establish PoE rendering in Port Manager.

## CHR inventory and loopback WAN inform

On 2026-12-06, StatFerry at `ef2c72f` ran against isolated RouterOS CHR
7.24.7 (long-term) using certificate-verified API-SSL and a read-only account.

1. Read the Ethernet inventory and interface statistics through API-SSL.
   Run `-inspect-ports` between two raw reads. Check that the physical names
   and link states agree, and that the CLI RX/TX counters lie between the
   corresponding raw readings. All three virtual Ethernet interfaces
   passed and reported up.
2. Map the first Ethernet interface to the WAN slot and the second to a
   LAN slot in a temporary profile. Run measured mode with a fresh
   synthetic gateway session bound to a loopback inform receiver. Decode
   the first inform with both WAN rates and compare its counters with the
   raw reads. Check that the WAN total is the sum of RX and TX and that
   the physical port rates equal eight times the corresponding WAN rates.
   The WAN sample had zero RX and approximately 158 bytes/s TX. The
   physical-port row reported zero RX and approximately 1,264 bits/s TX.

The run used incidental lab traffic. It establishes counter and unit
agreement with the loopback receiver. Physical PoE, PHY negotiation, and
UniFi UI behavior still require their respective acceptance tests.

### Bidirectional CHR follow-up

On 2026-12-06, a second run on CHR 7.24.7 used its isolated management
interface as the temporary WAN source. One API-SSL session issued 32
read-only resource queries, spaced by 500 ms. StatFerry polled every two
seconds and sent informs every five seconds to the loopback receiver.

The independent interface reads bracketed all inform counters. Over
16.064 seconds between the workload snapshots, the interface counted
31,837 RX bytes and 39,205 TX bytes, averaging about 1,982 RX and 2,441 TX
bytes/s. Three informs reported about 1,707–2,907 RX and 1,972–3,410 TX
bytes/s. The first two samples met the run's ±50% comparison tolerance
against the longer independent window. This tolerance allows the
different sampling windows to include different numbers of API requests.
For all three informs the WAN total matched RX plus TX, and each
physical-port rate was exactly eight times the corresponding WAN rate.
The result covers direction and units on CHR through the inform boundary.
Dashboard rendering and hardware WAN behavior require separate validation.

## Measured bridge pilot

On 2026-11-29, the measured Linux amd64 image ran on Debian 13 with Podman
5.4.2 on the same Proxmox VE 9.2 lab. It polled CHR 7.24.7 long-term with
the free license and VirtIO NICs. UniFi OS Server 5.1.42 and UniFi Network
10.5.67 (build 35187) accepted measured informs on the previously adopted
UXG-Fiber record. The image configuration ID was
`sha256:81a1a661f5ae567abdd9c12c6b0a238805e22b5780ea31fc0c94501e5826da2e`
and its imported manifest digest was
`sha256:9ef0131dafdd19fd45f9c973a2ea24ec2f30a65ab5223b600cba92211c364888`.

- CHR routed 100 ICMP requests with a 1,000-byte payload in each direction
  at four requests per second per endpoint, with no packet loss. Independent
  API-SSL reads showed RX and TX increments on both interfaces. The bridge
  polled every three seconds and the observed controller heartbeats were
  ten seconds apart. In one in-traffic comparison the wire and UniFi device
  record agreed on all four port counters, CPU, memory, and uptime. WAN
  uplink rates increased in the device record while per-port rate fields
  remained zero despite nonzero rates in the inform payload.
- Interrupting only the bridge's isolated API-SSL relay left UniFi heartbeats
  advancing on the same device record. Outgoing informs omitted unavailable
  measured fields. UniFi cleared the affected counter and resource fields
  and represented some absent values as zero, including its uptime field.
  Restoring the relay returned fresh metrics without restart or readoption.
- The test used the controller's advertised inform URI and restricted relays
  in a container-only network namespace without a default route. The results
  describe the wire payload and controller device record. Chart presentation,
  controller-side outage and router reboot scenarios, and the arm64 measured
  run remain release-candidate checks.

### Asymmetric WAN rates in the device API (T13)

On 2026-12-06, the isolated test controller accepted normal measured
informs from StatFerry at `76d3f76` using the existing adopted UXG-Fiber.
A local RouterOS API-SSL fixture mapped a synthetic WAN to slot 5 and
advanced its counters at 125,000 RX and 375,000 TX bytes/s. The
read-only device inventory reported approximately 1,000,000 RX and
3,000,000 TX bits/s in slot 5's `rx_rate` and `tx_rate` fields and the
same bit rates in the uplink. Slot 5's derived byte rates also tracked
the fixture. Uplink `rx_bytes-r` and `tx_bytes-r` varied across reads
(about 106,566–159,617 RX and 319,699–478,852 TX bytes/s), maintaining
direction and the approximately 1:3 ratio.

Freezing the source counters preserved those counters and produced
explicit zero rates. After stopping the fixture, the gateway stayed
Online and the inventory omitted the counters and direct bit-rate
fields, while the remaining derived uplink and slot byte-rate fields
still reported zero. A zero derived rate alone cannot distinguish
missing data from idle traffic in this API.

These observations cover the device inventory. Dashboard Throughput
and Port Manager rendering were outside this run.

### Dashboard WAN history (T14)

On 2026-12-08 the isolated test controller returned HTTP 200 for
`GET /proxy/network/v2/api/site/default/aggregated-dashboard?historySeconds=86400`.
Its `wan_history.wan_history_details` array was empty, so the response
provided no WAN point timestamps, values, or bucket width. The single
`wan.wan_details` entry had `status: null` and explicit zeros in its
activity rate summary. These are distinct observations. The 300-second
step in `traffic_flow_stats.history` belongs to a separate series.

The Dashboard response covered the [passive RB5009 window](TESTING.md#passive-rb5009-wan-window)
from 11:30 to 11:35 UTC. Independent counters increased in both
directions during that window. The device API had live WAN counters,
while `5minutes.site` returned explicit zero RX and TX at both candidate
boundary labels. The Dashboard response agrees with the reported
`Needs More Data` screen. It remains unknown whether the chart also
uses a separate history request.

The available fixtures do not pair a same-generation native UXG inform
with a known-good Dashboard result on this build. The
[earlier next-hop trial](RELEASE_CANDIDATE.md#wan-next-hop-ab-results)
also found no WAN points with a verified next hop. The available
evidence does not establish a required missing field or explain the
null WAN status.

The measured inform already declares the WAN group in
`config_port_table` and publishes live counters and rates through the
port, interface and network tables. Its `udapi_version` and zero
`udapi_caps` match the pinned emulator's UXGA6AA fixture. That fixture
checks gateway inform compatibility and contains no Dashboard response
or native history baseline. The measured `config_network_wan` is an
empty object. The synthetic profile uses a DHCP type, but supplies no
evidence that changing this field enables historical aggregation. A
Dashboard response from a site without a UniFi gateway is a negative
control and does not establish which fields a working UXG requires.

The authenticated system information endpoint confirmed Network 10.5.67
(build 35187) on the same controller. The documented engine selector,
`GET /proxy/network/v2/api/stats/source`, returned HTTP 404 with HTML on
this build. It did not report an engine value. The
[client's modern series method](https://github.com/Art-of-WiFi/UniFi-API-client/blob/main/API_REFERENCE.md#statistics-series)
requires Network 11.x, so no request for `wanBySite` or
`wanBySiteByDevice` was sent. The known-working five-minute report
endpoints remain applicable on this build. The selector's 404 is not
an empty WAN series and does not establish why the chart has no points.

On 2026-12-09 the same isolated controller ran Network 10.6.109 (build
36013). The authenticated engine selector returned HTTP 200 and
`LEGACY`. The `wanBySite` query to
`GET /proxy/network/v2/api/stats/recent/series` returned HTML HTTP 404.
The Dashboard response still had an empty `wan_history_details` array
while the gateway had fresh, advancing WAN counters. Both adopted device
records remained Online. This observation predates the v1 controller
baseline and leaves T14 open.

For T14 acceptance, first identify the chart's actual response source
and confirm its WAN group, units, bucket width and boundary convention
against a native UXG control with working history on the same Network
build. Then compare the StatFerry-backed chart's active RX and TX points
against independent same-window WAN measurements with a recorded
tolerance. Include a measured idle window and an unavailable window to
verify that zero and missing remain distinct. Confirm the corresponding
points on the Dashboard separately from device and site API checks.

## Optional SNMP counter comparison

The explicit MU-17 comparison reads RX and TX octets for selected IF-MIB
interface indices and checks each against the corresponding API counter
before and after the SNMP poll. The configured `ifIndex` must resolve to the
same interface name as the API counter source. Decreasing API counters or
uptime, out-of-range values and unavailable observations fail the comparison.
The RouterOS API remains authoritative for all bridge telemetry, including
resource metrics and link state. See [ADR 0004](adr/0004-evaluate-snmp-interface-counters.md) and
the [comparison instructions](DEVELOPMENT.md#optional-snmp-comparison).

The MU-17 lab run used RouterOS CHR 7.24.7 long-term (x86-64, VirtIO,
free license) on Proxmox VE 9.3.1. It used the Linux amd64 diagnostic built
with Go 1.27.4 from the MU-17 working tree based on `1c7b3da` and GoSNMP
`v1.47.0`. The diagnostic binary had SHA-256
`66d800ceea8f814adfe91af0aa5ed368285b1f2a8479cd6d22260579762ca12e`.
The CHR accepted SHA-1/AES `authPriv` and rejected SHA-256 when configuring
the account. The newer SHA-256 profile remains to be verified in the lab.

Two isolated traffic endpoints each sent and received replies to 24 routed
ICMP echo requests with a 768-byte payload. There were five comparisons
before, during and after traffic. Every RX and TX counter landed within its
236–247 ms API bracket. Both sources showed the same byte deltas from the
pre-traffic to the post-traffic observations.

| Mapped virtual port | API RX/TX delta (bytes) | SNMP RX/TX delta (bytes) |
| --- | ---: | ---: |
| WAN | 30,822 / 30,822 | 30,822 / 30,822 |
| LAN | 30,822 / 30,822 | 30,822 / 30,822 |

The operator restored the disabled SNMP service and original access rules.
The readable CHR configuration exports matched before and after, and the
isolated CHR returned to its stopped state. The controller stayed stopped
throughout. This comparison covers the two mapped routed virtual Ethernet
interfaces. Physical ports, VLANs, bridges, hardware offload, FastTrack,
and other RouterOS builds require separate verification.

## LLDP neighbor observations

On 2026-12-02, an isolated MU-16 check used RouterOS CHR 7.24.7 long-term
(x86-64, VirtIO, free license) on Proxmox VE 9.3.1. A temporary Linux
amd64 diagnostic built with Go 1.27.4 from source commit `6bbc238`
called the existing `PollTopology` and `topology.Map` through the dedicated
API-SSL management path. The native CHR console supplied the independent
neighbor observations. The test endpoint advertised only LLDP on the
isolated LAN interface.

| Phase | RouterOS console | StatFerry collector and mapper |
| --- | --- | --- |
| Before announcements | No neighbor row | Successful, empty LLDP result |
| Immediately after announcements | One LAN row, LLDP, age 1 second | One LLDP-only observation, age 0 seconds, unambiguous and fresh on slot 1 |
| After announcements stopped | Same LAN row, LLDP, age 9 seconds | Same slot and scope, age 7 seconds, stale under the diagnostic's three-second freshness budget |

The console checks followed the API reads and showed ages one and two
seconds greater in the two populated phases. The DHCP, ARP, and LLDP
queries completed in all three phases, and the mapper produced no IPv4
binding or unscoped client evidence for the peer's MAC. The check establishes
discovery scope on the selected virtual interface. Physical links, remote
ports, mixed-protocol behavior on this build, and UniFi topology display
require separate verification. The controller stayed stopped and the
diagnostic left its state directory empty.
The protected CHR configuration export matched before and after the clean
run byte for byte. The operator removed the temporary endpoints and
discovery list and restored the Linux bridge forwarding setting.

## UniFi companion LLDP informs

On 2026-12-03, two temporary Lite 8 PoE (`USL8LP`, firmware profile
`7.4.1.16850`) probes used the pinned wire codec in a disposable site on
UniFi OS Server 5.1.42 and Network 10.5.67 (build 35187). The switch payload
used StatFerry's measured companion port layout. The candidate LLDP fields
came from the OpenWrt AP inform description.
[OpenWrt inform field notes](https://github.com/antoniocosta/unifi-openwrt/blob/main/docs/internals.md#ports-if_table-port_table-ethernet_table).

Each row used a numeric `local_port_idx`, a string `local_port_name`,
`is_wired: true`, a chassis MAC string, and string chassis and port
descriptions and port ID. The managed trial paired source slot 4
(`eth3`) with child slot 1 (`eth0`).

| Synthetic input | Device API observation |
| --- | --- |
| Omit `lldp_table` | Field absent in the baseline switch record |
| Send one external LLDP neighbor on slot 4 | Informs accepted. The API returned no LLDP table or resolved peer for that row. |
| Send an explicit empty LLDP array | API returned an empty `lldp_table`. |
| Report reciprocal LLDP rows between both adopted switches | The API returned both rows with the expected local and remote ports. Neither switch reported a resolved peer. |
| Keep reciprocal rows and add the child's local `uplink` interface name and matching `if_table` entry | The child reported `lldp_uplink` and the expected parent. The payload supplied only a local uplink hint alongside the LLDP evidence. |
| Clear both LLDP arrays and remove the added local uplink fields | The arrays emptied. The child still reported the derived peer during the short clearing observation. |

The probes stopped and the temporary records and site were removed. The
original test site's adoption records and settings matched their baseline.
Port Manager Connection, Topology rendering, wired-client display, and
reliable removal of a derived relationship remain open for T12. This run
used synthetic informs only.

### UXG–USW port identity baseline

On 2026-12-07, the existing adopted UXG-Fiber and Lite 8 PoE came Online
on the isolated test site using the measured companion profile. A temporary
trace recorded only the port and interface identifiers from outgoing informs.
The read-only inventory was sampled before and after startup.

| Device | Outgoing inform | Online device inventory |
| --- | --- | --- |
| UXG-Fiber | WAN slot 5 uses `eth4` with role `wan` and group `WAN`. The only `if_table` row names `eth4` and has `physical_ports: [5]`. The local `uplink` is `eth4`. | Port 1 is retained as `lan`, port 5 is `wan` and marked uplink. Port 1 was already present offline. |
| Lite 8 PoE | Port 1 is `eth0` and marked uplink. Ports 2–8 are `eth1`–`eth7`. The inform omits `if_table` and top-level `uplink`. | Port 1 is `eth0`, media `GE`, and marked uplink. |

The UXG LAN row identifies an inventory slot for a future isolated test.
The WAN-only gateway profile supplies no LAN interface name for that slot.
The successful switch-to-switch control used source slot 4 and does not
establish the corresponding UXG payload. A separate loopback run with the documented standalone gateway LAN mapping
verified that slot 1 is emitted as `eth0` with role `lan` and group `LAN`.
The outgoing `if_table` still contained only the WAN row. This confirms
the local LAN name in standalone mode. The measured companion profile
continues to accept only WAN mappings on the gateway.

Both selected device records
had no LLDP rows or resolved LLDP parent. No link payload was sent and
the Topology and Port Manager views were not observed.

### UXG–USW virtual link experiment

On 2026-12-07, a temporary, destination-bound build at `321adb7` used the
existing adopted UXG-Fiber and Lite 8 PoE on the isolated test site.
It described one synthetic link from UXG LAN slot 1 to switch slot 1.
The child interface shape was based on the pinned emulator's
`TestAdoptedPayloadUSWUplinkIsInterfaceName`. No external device identities
or counter values were reused.

| Stage | Read-only device API observation |
| --- | --- |
| Both devices Online with normal informs | The UXG retained its WAN uplink on slot 5. The switch reported no uplink or peer. |
| Reciprocal LLDP rows using local port 1 and peer port ID `eth0` | Each device reported the expected peer row. The switch still reported no uplink. |
| Keep both rows and add the child's local `uplink: eth0` and matching `if_table` row with `name`, its own `mac`, `num_port: 1` and `up: true` | The switch's derived `uplink` reported the UXG's MAC as `uplink_mac`, `uplink_remote_port: 1` and local `port_idx: 1`. The separate `lldp_uplink` and `uplink_source` fields were absent. |
| Send empty LLDP arrays and omit the child's local uplink and interface row | Both LLDP tables were empty after 8 seconds. The switch still reported the derived UXG peer after 45 seconds, while both devices remained Online. |

The API confirms association with the expected peer and ports. Reliable
withdrawal and rendering in Topology and Port Manager remain open.
The temporary build was removed and the original identities were preserved.

#### Withdrawal follow-up

A second run on 2026-12-07 started the same isolated controller from
stopped. Before either device sent a new inform, both records were
Offline and had empty LLDP tables, but the Lite 8 PoE still reported the
UXG parent on ports 1 to 1 from the earlier run. Normal informs brought
both devices Online, and publishing the same link repopulated both LLDP
tables.

After sending empty arrays and omitting the child's uplink and interface
entry again, both tables were empty at every check from 8.1 through
360.1 seconds. At all nine checkpoints both devices remained Online and
had received successful HTTP inform replies in the preceding five
seconds. The same derived parent and port association was still
present at 360.1 seconds. Reappearance could not be tested because the
association never cleared. VM shutdown was confirmed at 08:06:43 UTC.

This is an API observation. Reliable withdrawal remains a release
blocker for publishing the virtual link. Topology and Port Manager
rendering were not checked in this follow-up.

#### Retained edge with a different active companion

On 2026-12-08 the running isolated controller held two Lite 8 PoE records.
The active StatFerry companion and the UXG were Online. The active companion
had an empty LLDP table and no controller-reported parent. The offline
companion also had an empty LLDP table, but its device API `uplink` object
still identified the UXG as parent, with local and remote port 1. All 68
wired stations in the current station API were associated with the active
companion across slots 2–8.

This separates the retained device-record relationship from current LLDP
and wired station placement. The read-only API observation does not
establish where the controller persists the relationship internally or
whether its Topology renderer uses any additional source. Before enabling
a virtual edge, require a test in which the intended active companion
acquires the parent, withdrawal clears it while both devices continue
normal informs, and the same relationship can be added again. Keep that
test separate from the active wired-client profile.

## UniFi companion wired-client informs

On 2026-12-03, one temporary Lite 8 PoE (`USL8LP`, firmware profile
`7.4.1.16850`) reported one locally administered synthetic client in a
disposable site on UniFi OS Server 5.1.42 and Network 10.5.67 (build 35187).
The probe used the pinned wire codec and the measured companion port layout.
The only added telemetry was a per-port `mac_table` with a MAC string,
numeric `age: 0` and `vlan: 1`, and boolean `static: false`. The probe
supplied no LLDP, uplink metadata, or client IP.
[OpenWrt port MAC row implementation](https://github.com/antoniocosta/unifi-openwrt/blob/main/internal/openwrt/unifi.go#L453-L473).

| Synthetic phase | Controller device and client API observation |
| --- | --- |
| Baseline without a MAC table | The active-client endpoint `stat/sta` returned no record for the synthetic client. |
| Report the MAC on slot 4 | After seven accepted informs, `stat/sta` reported the exact MAC with `is_wired: true`, the synthetic switch association, and `sw_port: 4`. |
| Clear slot 4 and report the same MAC on slot 6 | The same client MAC resolved to the same switch and `sw_port: 6` across the move phase. |
| Send empty MAC tables on both slots | Six accepted clearing informs over 20 seconds left the active wired record visible on slot 6. |

The device API omitted the per-port `mac_table` in every phase. The
active-client endpoint supplied the association evidence. The observation
tracked the switch heartbeat and client association. Client `last_seen`
was outside the sampled fields. The probe stopped and the temporary
switch and site were removed. The original site's adoption records and
settings matched the baseline.

A separate withdrawal trial used the same controller and switch profile.
Client `last_seen` advanced during the active feed and stayed fixed during
clearing. Measured from the first accepted empty inform with a monotonic
clock, `stat/sta` still listed the wired client at 304.5 seconds, omitted
it at 308.6 seconds, and confirmed its absence at 312.6 seconds. The switch
stayed Online with advancing heartbeats through 104 accepted clearing
informs. The largest delivery gap was 3.04 seconds. The follow-up removed
its temporary switch and site and verified the original adoption records
and settings. Native Clients, Port Manager Connection, and Topology
rendering remain open for T12.

## Optional IPFIX observation

On 2026-12-02, MU-18 used RouterOS CHR 7.24.7 long-term (x86-64, VirtIO, free
license) on Proxmox VE 9.3.1. The normal StatFerry service ran as a native
Linux amd64 binary inside an isolated Linux network namespace on Debian 13.
It was built with Go 1.27.4 from the MU-18 working tree based on `608e776`.
The lab binary had SHA-256
`5786fea26f1de8e4e81bed000163e7cc9e9239ef5801114df124d551805c1da1`.
This was a binary runtime test. Docker image build checks are separate.
The controller stayed stopped throughout.

The verified IPFIX export used regular fixed-width templates, 64-bit octet
and packet deltas, and 32-bit ingress and egress indices. Directly associated
IF-MIB indices matched the two mapped virtual interfaces. Two isolated IPv4
endpoints exchanged 420 UDP echo datagrams in each direction at 90 requests
per second with 768-byte payloads. The endpoints checked received sequence
numbers and payloads. The independent expected count was 334,320 IP bytes
per direction, including the 20-byte IPv4 and 8-byte UDP headers. Sampling
was disabled. The service flushed its last observation window on shutdown.

| Forwarding observation | WAN → LAN | LAN → WAN | Router FastTrack packet delta |
| --- | ---: | ---: | ---: |
| Ordinary routed traffic | 420 packets / 334,320 IP bytes | 420 packets / 334,320 IP bytes | 0 |
| FastTrack rule matched and marked the connection | 420 packets / 334,320 IP bytes | 420 packets / 334,320 IP bytes | 0 |

The measured byte counts are IP octets and do not measure Ethernet framing.
Four records used an unmapped interface and stayed out of the mapped pairs.
In the second phase the FastTrack rule counted 839 packets and CHR showed the
connection as marked. The router's accelerated packet and byte counters both
stayed at zero. Repeating the same traffic with the exporter disabled also
matched the rule 839 times and showed zero accelerated packets in both
directions of the tracked connection. Coverage with actual accelerated
forwarding remains open. Physical offload, bridges, VLANs, NAT, other RouterOS
builds and attribution by client require separate verification.

The operator restored the disabled exporter and original rules. The readable
configuration exports matched byte for byte, and both lab guests returned
to stopped state.
See [ADR 0005](adr/0005-evaluate-ipfix-reception.md) and the
[lab procedure](TESTING.md#ipfix-coverage-on-chr).

## Counter and topology limits

- The [port rate follow-up](RELEASE_CANDIDATE.md#port-rate-follow-up) verified
  live Port Manager rates on native amd64 and arm64 with UniFi Network 10.5.67.
  The same controller provided positive live WAN rates and gateway health
  history. Its site report still recorded zero WAN bytes and returned an
  empty WAN history series to the dashboard.

- CHR tests validate virtual WAN/LAN accounting and the end-to-end RouterOS
  integration. Evidence for physical port layout, SFP, PoE where available,
  or switch-chip offload requires a separate hardware test. Linux amd64 and
  arm64 refer to the bridge container. Both images can use the same CHR VM.
- FastTrack bypasses RouterOS facilities including IP Traffic Flow. Hardware
  offload can forward traffic outside CPU observation. Interface counters
  depend on the selected physical or logical source and hardware behavior.
  Verify each source under the forwarding modes used by the lab.
  See the [packet flow manual](https://manual.mikrotik.com/docs/firewall-and-quality-of-service/packet-flow-in-routeros/)
  and [Traffic Flow manual](https://manual.mikrotik.com/docs/diagnostics-monitoring-and-troubleshooting/traffic-flow/).
- WAN/LAN interface totals describe the selected observation points.
  Per-client traffic attribution needs additional evidence. SNMP can supply
  interface counters where exposed. IPFIX cannot recover flows skipped by the
  router's flow-export path.
- DHCP leases, ARP entries, and LLDP neighbors describe different observations
  with different lifetimes. The controller may display only part of an inferred
  topology. Document source, freshness, and coverage before enabling it.
- Keep FastTrack and hardware offload settings as configured during validation.
  Record gaps instead of changing the forwarding path to manufacture coverage.
