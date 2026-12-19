# Roadmap

## Next: first public candidate

- Complete the [release checklist](docs/PUBLIC_RELEASE.md) against the precise
  image and controller builds. Verify fresh adoption, reconnect, live
  telemetry and rollback before making a compatibility claim.
- Validate the RB5009 + Flex user experience, including factory-name mapping,
  optical WAN information, PoE and wired clients where current evidence exists.
- Set up the intended distribution channel and publish only reviewed source
  and verified multi-platform images.

## After the candidate

- Improve topology and presentation where observations are reliable. Record
  controller-specific behavior rather than guessing links or online state.
- Track historical WAN charts separately from live counters and rates.
- Keep optional collectors and per-client reporting scoped to observable data.
- Matter and Thread integration is [deferred](docs/adr/0014-defer-matter-research.md).

See the [test plan](docs/TESTING.md) and [compatibility matrix](docs/COMPATIBILITY.md).
