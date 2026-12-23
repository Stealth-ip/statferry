# Roadmap

## Published

- The first experimental prerelease, v0.1.0-rc.1, and the subsequent
  v0.1.0-rc.2 are published with immutable Linux amd64 and arm64 GHCR images.
  RC2 adds observed LLDP and cumulative packet, error and drop counters.
  See [release notes](docs/RELEASE_NOTES.md) for version-specific evidence.
- Main now includes read-only STP observations, Flex device temperature,
  observed RB5009 Loop Protect shutdowns, and automatic WAN/LAN mapping for
  eligible RB5009 devices. These are not in RC2. A Compose example targets
  the published image.

## Next: evaluate RC3

- Run the [release checklist](docs/PUBLIC_RELEASE.md) against the exact
  proposed source and both platform image manifests. Confirm anonymous
  retrieval and preserve the previous digest for rollback.
- In an isolated test site, verify gateway/companion fresh adoption, restart,
  and upgrade/rollback with protected state. Validate the Compose runtime,
  including the offline check, file secrets and both volumes.
- Validate automatic WAN/LAN discovery on a populated RB5009 and compare
  independent readings for WAN, LAN, PoE, SFP and clients. Confirm missing or
  ambiguous discovery evidence never selects a different WAN silently.
- Distinguish fixture and synthetic controller observations of STP,
  temperature and Loop Protect from physical hardware evidence. Do not
  induce a loop on live equipment. Confirm native arm64 runtime separately.
- Only after verification and publication approval, tag the reviewed image,
  update the README and Compose pin together, and record exact release
  evidence and remaining limits. RC3 is not yet published.

## Later

- Improve topology and supported model mappings where observations are
  reliable; do not guess links, online state or unsupported port layouts.
- Track historical WAN charts separately from live counters and rates.
- Keep optional collectors and per-client reporting scoped to observable data.
- Matter and Thread integration is [deferred](docs/adr/0014-defer-matter-research.md).

See the [test plan](docs/TESTING.md) and [compatibility matrix](docs/COMPATIBILITY.md).
