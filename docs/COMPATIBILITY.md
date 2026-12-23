# Compatibility

StatFerry is experimental. The current published prerelease is
[v0.1.0-rc.2](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.2).
The following targets and observed combinations are not a claim that any
version matching a major version will work.

| Component | Target | Validation boundary |
| --- | --- | --- |
| MikroTik | RouterOS 7 over API-SSL | CHR is the repeatable baseline for counters, health and reconnect. Use physical RB5009 hardware for Ethernet/SFP, PoE and offload checks. |
| UniFi controller | Self-hosted UniFi OS Server 6 and UniFi Network 11 | Use an isolated site eligible to adopt a gateway; record exact controller builds. |
| Gateway | Virtual UXG-Fiber | Verify adoption, same-record reconnect, WAN/LAN counters and health separately. |
| Optional switch | Virtual Flex 2.5G 8 PoE | Verify separate identity, port placement, PoE and any visible client or topology claim. |
| Container | Linux amd64 and arm64 | Both images can be built from the Dockerfile. Build success is not native runtime validation. |

## Evidence and limits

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
- Main-only automatic WAN/LAN mapping is RB5009-specific; fixtures cover
  unique, ambiguous and changing route/bridge evidence. A populated
  physical RB5009 and controller acceptance are still required. Other
  models need explicit maps.
- Main-only STP, Flex temperature and observed Loop Protect have fixture
  coverage and synthetic Network 11.1.61 UI observations; the Loop Protect
  result is a System Log event on a synthetic port, not a verified anomaly
  score or physical shutdown. The implementation is scoped to the eight
  mapped RB5009 Flex LAN slots. See the
  [unreleased notes](RELEASE_NOTES.md#unreleased-main) for exact limits.
- The Compose example targets RC2; configuration-model validation is not a
  substitute for container runtime, real mount permissions or adoption tests.
- UniFi's WAN history, logo selection and exact client/topology display depend
  on the controller. Historical charts and Matter are not release guarantees.
- FastTrack can bypass Traffic Flow. Hardware offload can forward traffic
  outside CPU observation. Keep the forwarding configuration unchanged during
  validation and document gaps; do not infer per-client rates from port totals.
- DHCP, ARP and bridge observations age independently from UniFi's client
  list. A lease does not establish that a device is online.

See the [test plan](TESTING.md), [candidate status](RELEASE_CANDIDATE.md),
and [release notes](RELEASE_NOTES.md).
