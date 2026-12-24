# Roadmap

## Published

- Experimental prereleases RC1, RC2 and RC3 are published with immutable
  Linux amd64 and arm64 GHCR images. RC2 introduced observed LLDP and
  cumulative packet, error and drop counters.
- RC3 adds read-only STP observations, Flex device temperature, observed
  RB5009 Loop Protect shutdowns, automatic WAN/LAN mapping for eligible
  RB5009 devices, preflight diagnostics, and the Compose quick start.
  RC3 has an actual RB5009 preflight and real amd64 Compose validation
  using loopback protocol fixtures. See [release notes](docs/RELEASE_NOTES.md)
  for version-specific evidence and limits.

- v0.1.0 is published with switch-only RB5009 mode, ISP ASN metadata,
  virtual Flex firmware metadata and version logging. The physical RB5009
  switch-only deployment restored Wi-Fi rates. See [release notes](docs/RELEASE_NOTES.md#v010).

## Next: expand validation

- Exercise the exact stable image on an isolated real UniFi test site:
  gateway/companion fresh adoption, restart, and upgrade/rollback with
  protected state and preserved identities. Confirm native arm64 runtime
  separately.
- Compare independent readings for physical WAN, LAN, PoE, SFP and wired
  clients against the UniFi UI. Confirm missing or ambiguous discovery
  evidence never selects a different WAN silently.
- Verify actual LLDP and STP behavior where safe, and continue to distinguish
  physical observations from synthetic controller evidence. Do not induce a
  loop or disable connectivity on live equipment.
- Follow the [release checklist](docs/PUBLIC_RELEASE.md) for the exact
  verified source, OCI index and both platform artifacts. Future stable releases
  require separate approval.

## Later

- Improve topology and supported model mappings where observations are
  reliable; do not guess links, online state or unsupported port layouts.
- Track historical WAN charts separately from live counters and rates.
- Keep optional collectors and per-client reporting scoped to observable data.
- Matter and Thread integration is [deferred](docs/adr/0014-defer-matter-research.md).

See the [test plan](docs/TESTING.md) and [compatibility matrix](docs/COMPATIBILITY.md).
