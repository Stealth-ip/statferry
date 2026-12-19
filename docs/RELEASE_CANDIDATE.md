# Release-candidate validation

On 2026-11-29, the isolated lab tested images built from source commit
`525706343936bc76104dd234489d516824fa2655`.
The bridge delivered measured telemetry and recovered the same controller
record on both architectures. A [follow-up](#port-rate-follow-up) verified the
per-port rate fix. The [MVP release notes](RELEASE_NOTES.md) identify the
selected images and record the T09 upgrade and rollback result. WAN history
remains open.

## Tested deployment

- Proxmox VE 9.2.32 with MikroTik CHR 7.24.7 long-term x86-64, VirtIO NICs,
  and the free license. Tests used one virtual WAN and one virtual LAN
  accounting interface. The CHR had no FastTrack rule. This run covers
  virtual ports and software forwarding.
- UniFi OS Server 5.1.42 with UniFi Network 10.5.67 (build 35187) on Debian
  13. The isolated local site retained the previously adopted UXG-Fiber
  emulator record. Both images used the same controller and CHR baseline.
- The native amd64 run used Podman 5.4.2 on Debian 13. The native arm64 run
  used the Linux arm64 Docker Desktop engine (Docker 29.9.3). Isolated
  test relays preserved the controller's configured inform URI and the CHR
  TLS endpoint identity. The bridge networks had no default route.

| Image | OCI manifest digest | Image configuration digest |
| --- | --- | --- |
| Linux amd64 | `sha256:4eeed4caf9c9d1e569f5150b757cd115392251c891939e7b9919f878452549c4` | `sha256:13ae26d32cde623ba300b40892a4d93959f00ac95fe9a4277c1f0468b37beb49` |
| Linux arm64 | `sha256:fdc964678a6e7cf4b73bb77a9a53cf5ea850d4fe308a17248807d5c676f2037f` | `sha256:24e83ad67b1f9f089ff4ec2095a98ff6f31860b8332b53f0bef0e808c9308823` |

These are the original per-architecture validation artifacts. The
[MVP scope decision](adr/0003-mvp-live-telemetry-scope.md) selects the later
port-rate artifacts for MU-14 and defers historical WAN presentation.
The live T06 and T08 evidence meets that scope. The original wider
presentation checks remain partial as recorded below.

## Candidate checks

| Test | Result | Evidence |
| --- | --- | --- |
| T01 Configuration and permissions | Pass | Both images ran as UID 10001 with read-only config and secrets, a writable identity volume, and a read-only root. Configuration validation and missing-config rejection passed. The Go suite verified invalid fields and redaction. |
| T02 Adopt and reconnect | Reconnect passed | The fresh synthetic controller suite passed the adoption handshake. The live manual adoption evidence is from the [synthetic pilot](COMPATIBILITY.md#synthetic-adoption-pilot). The candidate reused that record. Each image resumed two measured Online heartbeats after both process restart and container replacement. |
| T03 Persist and reject | Pass | The fresh fault-injection suite passed contention, invalid state, rejected reset and destination change, and write failures. Both images preserved the same state bytes through restart and replacement. |
| T04 Read-only access | Pass | The TLS fixture recorded the fixed query allowlist, rejected an untrusted peer and bad credentials, and exercised unsupported controller commands separately from the router interface. The CHR session used exactly `read,api`. The operator-reviewed, normalized CHR configuration exports matched before and after the tests. |
| T05 Normalize and map | Pass | Fresh fixtures verified exact unsigned counters, link states, slot mappings, rate baselines and missing data. Provisioning preserved measured fields. |
| T06 Live measurements | Partial | Both images delivered real CHR counters and health to the controller and the UI displayed rounded port totals, memory and uptime. The follow-up verified positive per-port rates on both architectures. WAN history remains open. |
| T07 Outage and recovery | Pass for bridge behavior | Router loss omitted measured fields while inform heartbeats advanced. Controller-only interruption stopped informs while CHR polling continued. Both paths recovered the same device. A real CHR reboot lowered observed uptime and resumed measurements on a new baseline. The controller's display of missing and zero values remains part of T06. |
| T08 Both architectures | Runtime passed; presentation partial | Native amd64 and arm64 ran the measured path, passed clean shutdown, and recovered the same record from preserved state. Both used the verified UI presentation scope in T06. |

## Measurement and presentation

The lab polled every three seconds with a two-second timeout. Healthy informs
were ten seconds apart. Before the run, the test required exact paired
wire-to-controller counter values and independent CHR before/after brackets;
the limits were 15 seconds for uptime, ten percentage points for CPU and five
percentage points for used RAM when sampling instants differed. The display
check allowed 60 seconds for a device-panel refresh and accounted for chart
aggregation. Each phase used independent reads at the interface level and
compared both directions per port without summing overlapping observations.

Each architecture routed two 100-request ICMP streams with 1,000-byte payloads
at four requests per second per endpoint. All requests received replies. Each
measured interface direction advanced by more than 200,000 bytes. Positive
wire rates occurred within the independent CHR counter brackets. Aligned
controller records matched the outgoing inform's four port counters and
CPU, RAM and uptime fields. The nearest independent CHR samples on each
architecture differed by three seconds of uptime, at most three CPU
percentage points and less than 0.01 used RAM percentage points, with
identical total RAM. On arm64, for example, 54,338 received bytes
appeared as `54.3 KB` in Port Manager while the Tx total showed `61.6 KB`.
In another aligned inform, WAN rates were about 7,812 Rx and 8,026 Tx
bytes/s on the wire, while the controller recorded about 10,602 Rx and
10,877 Tx bytes/s for its uplink. The controller's per-port rate fields
were zero and the browser displayed `0 bps` in both port rate columns.

The WAN dashboard displayed **Needs More Data** after more than 32 minutes
of controller service uptime. Two further bidirectional traffic runs each
delivered 2,400 of 2,400 requests per direction at twenty requests per
second, below the CHR license limit. The final observation followed the next
five-minute reporting boundary. The dashboard request returned HTTP 200
with an empty WAN history series. The visible device panel retained uptime
and memory readings and showed dashes for WAN Download and Upload Activity.
CPU was verified in the controller record. The WAN history and per-port
rate display checks remain unresolved.

The test interrupted the bridge's CHR path, then its controller path, in
separate amd64 runs. During the latter interruption, the bridge opened eleven
connections on the CHR polling path and the controller's last heartbeat stopped
advancing. Restoring the path resumed fresh same-record heartbeats. A CHR
reboot lowered controller-reported uptime from 649 to 32 seconds across the
test window. Wire evidence showed omitted measurements during the reboot
and lower uptime after recovery, with no rate spike across the interruption.
The offline suite also checked that the first sample on a reset baseline
has no carried-over rate.

## Port rate follow-up

On 2026-11-30, the same CHR and UniFi release tuple was tested with the
port-rate change applied to `6a420793b4de9b3bb32988f981f80db58cd94a06`.
Native amd64 and native arm64 ran serially on the existing adopted record.

| Image | OCI manifest digest | Image configuration digest |
| --- | --- | --- |
| Linux amd64 | `sha256:c78ea24cdea47770bbf99d0898f3db6d63cf1c2828252d1c5b56e89f9cc91e03` | `sha256:af005901ec1b4fa6317629ef08c5a1ca9b5a27e8f5ff2ee863d7ed37e8ae4a5d` |
| Linux arm64 | `sha256:4833c1ed7bbe82ce75b4add4a59cc2245927edb335dc296a80c2811bcfc058b2` | `sha256:ce9e68f75df0d4516779709f7ff5f7a5c14c41163d05ff3775402d84b22ee626` |

A diagnostic inform that added only hyphenated byte rates to `port_table`
still yielded zero per-port rates. Adding `rx_rate` and `tx_rate` as measured
bits per second made UniFi project the values as bytes per second in the
device record. The two corrected images changed only the `port_table` rates.
Same-heartbeat cumulative counters matched exactly. For both port directions,
the controller's projected rates agreed to within one byte per second of
the emitted rates divided by eight. Port Manager showed positive rates for
slots 1 and 5 on both architectures. The ARM browser showed approximately
302–304 Kbps during one traffic sample. The bridge still omits rates when
measured snapshots or rate baselines are unavailable.

### WAN history follow-up

The local controller returned positive rates in its live WAN health report.
Its historic five-minute gateway report contained CPU and memory values.
The separate five-minute site report contained the same time buckets with
zero WAN RX and TX bytes. The dashboard response contained no points for
the WAN history series, and the browser displayed `Needs More Data`.

A temporary diagnostic inform also reported the real lab WAN interface
address and netmask observed on CHR. UniFi exposed the address in its live
WAN health report. The site report still contained zero WAN bytes and the
dashboard series stayed empty. The selected WAN interface had a manually
configured lab address, the DHCP client was searching, and CHR had no
default route. The experiments preserved that topology and kept the normal
read-only collector unchanged.

The final arm64 run covered a complete five-minute reporting bucket with
continuous routed traffic. All 7,600 test packets in each direction received
a reply. UniFi recorded seven gateway and seven site
samples in the observation window. The most recent gateway and site rows
included the boundary after that interval. The live WAN rates at the check
were approximately 40 KB/s in each direction, while all site WAN byte
values remained zero and WAN history remained empty. This locates the gap
before dashboard rendering. It does not establish how UniFi decides which
inform data to aggregate as WAN history. T06 and T08 remain partial on this
controller build and topology.

### WAN next-hop experiment design

The address and netmask variant ran for approximately two minutes. The full
reporting bucket used the port-rate fix without that address variant. The
observations established that the controller had live rates and was creating
history buckets. Before the next-hop experiment, the address variant had
only been observed for part of a bucket and no test had supplied a verified
default next hop.

1. Use the same [isolated lab](LAB_SETUP.md) and controller build. Put a test
   responder behind an isolated WAN peer. The lab operator configures an
   active default route through that peer for both phases. Verify that route
   by read-only observation. Keep the peer without public egress. Keep the
   bridge read-only and restore the fixture after testing.
2. Run the same bidirectional traffic below the CHR license limit and the
   same temporary address and netmask reporting in both phases. In A, omit
   the next hop from `if_table.gateways`. In B, add the actual default next
   hop there. Keep the router configuration, identity, inform cadence and
   measured fields otherwise the same. Observe two complete five-minute
   buckets per phase. Match the new site report rows, WAN health, dashboard
   series and browser chart by time bucket.
3. Positive history in A shows the field is unnecessary with this fixture.
   The comparison to earlier runs cannot separate retaining the address
   across full buckets from changing the fixture. Positive history only in
   B implicates the reported next hop on this build and topology. A return
   to A can distinguish that lead from delayed aggregation. If site WAN
   bytes are positive and the chart is empty, investigate dashboard
   selection.

### WAN next-hop A/B results

On 2026-11-30, a native Linux amd64 diagnostic build from `29083f4` reused
the adopted record on the same CHR and UniFi release tuple. The operator's
temporary active default route went through an isolated WAN peer with a
test responder and no public egress. A test probe verified the address and
route through the lab's restricted read-only API account. Both phases kept
the same topology, default route, adopted identity, sampling cadence and
traffic. Both reported the verified WAN address and netmask in `if_table`
and `network_table`. Only B reported the observed next hop in
`if_table.gateways`.

Each phase covered two complete five-minute buckets. Both endpoints sent
1,000-byte ICMP payloads at 20 requests per second. All 12,800 requests
per endpoint received replies in both phases, and independent CHR reads
showed increases greater than 26 MB in each measured interface direction.
Aligned informs and UniFi live WAN health showed positive rates in both
directions during traffic. UniFi's live device response exposed the verified
next hop as its uplink gateway in B. Both phases produced five-minute
gateway rows with CPU and RAM values.

| Phase | Complete traffic window (UTC) | Five-minute site WAN RX/TX | WAN history |
| --- | --- | --- | --- |
| A | 12:15–12:25 | Zero bytes at each observed reporting boundary | Zero points |
| B | 12:30–12:40 | Zero bytes at each observed reporting boundary | Zero points |

The browser displayed `Needs More Data` in both phases. Reporting the real
next hop was insufficient to populate site WAN history on this build and
fixture. T06 and T08 remain partial. The next useful control is a gateway
with previously verified WAN history in a separate isolated test site on
the same UniFi build, if available. Positive site WAN bytes with that
control would narrow the gap to MikroUniFi's reporting or eligibility on
this fixture. Zero bytes with that control would leave controller or fixture
behavior unresolved.

After testing, the normalized CHR configuration export and stored adoption
record matched their pre-test copies byte for byte. Both lab guests returned
to their pre-test stopped state.

## StatFerry archive requalification

On 2026-12-02, both native images from `statferry-bc1d33d.oci.tar` met T06 and
T08 for the accepted live telemetry scope. The archive came from source
`bc1d33d15c0e4bbc033dc2963133554757567528`. The import on each runtime matched
the configuration digest and all seven uncompressed layer digests in the
verified archive. The isolated lab used CHR 7.24.7 long-term x86-64 with
VirtIO NICs and the free license on Proxmox VE 9.3.1. Its Debian 13 amd64
guest ran UniFi OS Server 5.1.42, Network 10.5.67 build 35187, and Podman
5.4.2 for the amd64 image. The arm64 image ran on the native Linux arm64
Docker Desktop engine 29.9.3. The application networks had no default route.

| Architecture | OCI manifest digest | Lowest independent CHR byte increase across the four directions |
| --- | --- | ---: |
| amd64 | `sha256:e2c2f2a6b5fe27605e0e5bdad3ac161be7eae91d07dcfcf8d1cdf09ff3e3bebc` | 206,400 |
| arm64 | `sha256:00bcbd45facdfcf94d008e050b4c358547076f828973203a74c4cfd15cbe6bb4` | 204,316 |

On each architecture the two endpoints each received all 100 ICMP replies
with 1,000-byte payloads at four requests per second. Both live port slots
reported link up. Their four byte counters matched between the aligned
inform and controller record and fell within the independent CHR counter
brackets. The controller's projected rates matched the inform within one
byte per second. Port Manager displayed positive totals and rates on both
slots. CPU, RAM, and uptime matched in the inform and controller record.
Nearest independent CHR samples differed by at most three seconds of uptime,
two CPU percentage points, and 0.009 RAM usage percentage points.

Each image ran as UID and GID 10001 with a read-only root filesystem,
read-only config and secrets, and a dedicated copy of the writable identity
volume. Same-container restart preserved the container ID and changed the
PID. Replacement changed the container ID. Each stop returned exit code
zero. After each transition the controller received two fresh measured
Online heartbeats on the original adopted record and the test volume's
identity bytes matched the pre-transition copy.

The scoped T07 checks on amd64 interrupted the two isolated relays
separately. When CHR was unreachable, the same identity kept informing and
the stale measurements were omitted. When the controller was unreachable,
its heartbeat stopped advancing while the bridge made five API-SSL TCP
connection attempts in 15 seconds. Each path recovered with two fresh
measured Online heartbeats on the same record. The CHR reboot scenario
remains covered by the earlier candidate run above.

The normalized CHR config and original adoption volume matched their
protected baseline copies. Temporary networks, relays, containers, and state
copies were removed, and both guests returned to their stopped state.
WAN history remains deferred. The archive's upgrade and rollback check is
tracked separately in the [release notes](RELEASE_NOTES.md).
