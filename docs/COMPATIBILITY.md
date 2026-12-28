# Compatibility

StatFerry is experimental. The current stable release is
[v0.2.0](https://github.com/Stealth-ip/statferry/releases/tag/v0.2.0).
The following targets and observed combinations are not a claim that any
version matching a major version will work.

| Component | Target | Validation boundary |
| --- | --- | --- |
| MikroTik | RouterOS 7 over API-SSL | CHR is the repeatable baseline for counters, health and reconnect. Use physical RB5009 hardware for Ethernet/SFP, PoE and offload checks. |
| UniFi controller | Self-hosted UniFi OS Server 6 and UniFi Network 11 | Use an isolated site eligible to adopt a gateway; record exact controller builds. |
| Gateway | Virtual UXG-Fiber | Verify adoption, same-record reconnect, WAN/LAN counters and health separately. |
| Switch-only or companion | Virtual Flex 2.5G 8 PoE | Verify separate identity, port placement, PoE and any visible client or topology claim. |
| Container | Linux amd64 and arm64 | Both images can be built from the Dockerfile. Build success is not native runtime validation. |

## Evidence and limits

- [v0.2.0 stable](https://github.com/Stealth-ip/statferry/releases/tag/v0.2.0)
  is the exact tested RC2 image, no rebuild. Final amd64 isolated real-source
  acceptance verified two PVE-only identities across RC1 → RC2, restart,
  RC1 rollback and RC2 restoration, with positive native PVE rates on RC2.
  Fresh mixed adoption and restart preserved four identities and accepted
  sampled accounting; mixed PVE device graph rates remained zero in that
  lab run. See [v0.2.0 release notes](RELEASE_NOTES.md#v020).

- [v0.2.0-rc.2](https://github.com/Stealth-ip/statferry/releases/tag/v0.2.0-rc.2)
  exact image verified native WAN, mixed PVE topology and nonzero selected
  guest and Wi-Fi client DL/UL on Network 11.1.61 in a real home deployment
  with experimental opt-in sampled RouterOS accounting. Optional standard
  host LLDP was later confirmed on a real Flex Mini for both PVE nodes
  without manual uplink hints. Not full accounting, all clients, physical
  PVE link rates, cable-move reconvergence or arm64 runtime. See [RC2 notes](RELEASE_NOTES.md#v020-rc2).

- The v0.2.0-rc.1 compact preview runtime was verified in an amd64 isolated
  real-source lab with RB5009 RouterOS 7, two PVE 9 nodes and self-hosted
  UniFi OS Server 6.0.24 / Network 11.1.61. One UXGA6AA and two USL48
  reconnected simultaneously with preserved adopted identities. Native
  gateway WAN IPv4, ISP/ASN, 1 Gbps SFP+ link, increasing WAN counters and
  rates; four exact scoped VM/LXC logical clients with green ports and three
  QEMU TAP byte/rate pairs were verified. No LXC per-port counters,
  measured guest speed, physical PVE parent edges, all-guest coverage,
  native arm64 runtime, or live production migration are claimed.
  The known Wi-Fi-rate and WAN Speed Test limitations still apply.
  See [compact scope](COMPACT_CONFIG.md#verified-isolated-mixed-source-scope).

- v0.1.0 introduces standalone switch-only mode; a real RB5009 deployment
  reported physical ports and PoE, with native Wi-Fi activity restored after
  migration away from a virtual gateway. The isolated Network 11.1.61 lab
  also preserved wireless activity and rendered updated virtual Flex firmware
  metadata. Gateway mode retains the documented Wi-Fi activity limitation.
  Native arm64 runtime is not verified for this release.
  See [v0.1.0 release notes](RELEASE_NOTES.md#v010).

- The post-v0.1.0 explicit L2 uplink is verified with loopback TLS RouterOS
  and encrypted inform fixtures, including copper/SFP and no-default-route
  configurations. Topology rendering on a real bridged RB5009 and a Cloud
  Gateway's bundled controller has not been verified.

- The published RC1 candidate passed clean adoption, upgrade and reconnect on
  Linux amd64 with RouterOS CHR 7.24.7, UniFi OS Server 6.0.24 and UniFi Network
  11.1.61 (build 38169). Both gateway and companion kept their identities and
  counters after restart. Rollback and return to the candidate passed on copied lab state.
  See the [candidate record](RELEASE_CANDIDATE.md) for precise scope.

- Earlier lab work observed live CHR counters and reconnect on both
  architectures using Network 10 and an older build of StatFerry. That is
  historical evidence, not validation of the current Network 11 candidate.
- RC2 adds cumulative port counters and observed LLDP. An isolated Network
  11.1.61 test retained/withdrew synthetic LLDP and retained port counters;
  real AP topology rendering was not verified. See [RC2 release notes](RELEASE_NOTES.md#v010-rc2).
- The RB5009 factory LAN slot mapper, routed clients, PoE and WAN operator
  lookup have fixture coverage. Treat controller UI display as a separate
  check; neither a fixture nor a successful build proves it.
- RC3 automatic WAN/LAN discovery is RB5009-specific. Fixtures cover unique,
  ambiguous and changing route/bridge evidence. An actual RB5009
  `-doctor` run confirmed a single WAN, eligible Flex LAN mapping,
  negotiated speed, SFP optics/module temperature, PoE and device temperature.
  Doctor sent no informs; controller TCP reachability is not adoption.
  Other models need explicit maps.
- RC3 STP, Flex temperature and observed Loop Protect have fixture
  coverage and synthetic Network 11.1.61 UI observations. Loop Protect
  produced a System Log event on a synthetic port, not an anomaly score
  or proven physical shutdown. This implementation is scoped to the eight
  mapped RB5009 Flex LAN slots.
- The exact RC3 image passed real amd64 Docker Compose offline validation,
  mount and runtime checks, and fresh synthetic gateway/companion adoption
  with preserved identities and measured fixture counters on container
  replacement. This confirms the packaging and protocol fixture, not
  fresh adoption or upgrade/rollback against a real UniFi controller.
  Native arm64 runtime remains unverified for RC3. See the
  [RC3 release notes](RELEASE_NOTES.md#v010-rc3).
- UniFi's WAN history, logo selection and exact client/topology display depend
  on the controller. Historical charts and Matter are not release guarantees.
- FastTrack can bypass Traffic Flow. Hardware offload can forward traffic
  outside CPU observation. Keep the forwarding configuration unchanged during
  validation and document gaps; do not infer per-client rates from port totals.
- DHCP, ARP and bridge observations age independently from UniFi's client
  list. A lease does not establish that a device is online.

See the [test plan](TESTING.md), [candidate status](RELEASE_CANDIDATE.md),
and [release notes](RELEASE_NOTES.md).
