# RC1 release candidate record

This is the historical isolated acceptance record for RC1, not the current
installation pin. Published RC2, RC3 and v0.1.0 artifact identities and additional
evidence are in the [release notes](RELEASE_NOTES.md). The
[quick start](../README.md#quick-start) pins v0.1.0.

The first experimental prerelease, [`v0.1.0-rc.1`](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.1), is published. Its Git tag points to the exact source revision below.

## Artifact identity

| Item | Value |
| --- | --- |
| Image source revision | `5a7f9c014108fb4e027b3404dc924c4439f2eb6c` |
| OCI index | `sha256:636c1c6c186afcba65039fc9bae2237d1484abb02fe979eaf0ebee4eef27574c` |
| Linux amd64 manifest | `sha256:a36247cbc5ed3ae85ac845988627405db0bd7b34b525214beadbd2cc10e15466` |
| Linux arm64 manifest | `sha256:0e70896bd627444cf68e21f91b7e5f13794d5d438909f728f37063c7b21df7dd` |

The RC1 image was `ghcr.io/stealth-ip/statferry@sha256:636c1c6c186afcba65039fc9bae2237d1484abb02fe979eaf0ebee4eef27574c`.
The CI pipeline verified tests, both registry pulls, OCI metadata, minimal
provenance and bundled notices. Native runtime testing was on amd64; the arm64
image was built and retrieved, not exercised on a native arm64 controller lab.

## Isolated lab validation

- RouterOS CHR 7.24.7 (long-term, x86_64), self-hosted UniFi OS Server 6.0.24,
  UniFi Network 11.1.61 (build 38169).
- A fresh virtual UXG-Fiber and Flex 2.5G 8 PoE adopted in a separate test site.
  Both became Online and reported RouterOS counters, retained their controller
  identities across restart, and continued updating telemetry.
- Upgrade of an existing synthetic gateway/companion pair on isolated copied
  state retained both controller identities, the existing logical uplink and
  measured WAN/LAN traffic counters.
- Rollback to the prior verified lab image and return to the candidate both
  passed on the isolated copied state; both identities and the existing uplink
  persisted, with advancing counters at each step.
- The fresh site did not configure the optional logical uplink. This run does
  not establish fresh-uplink rendering. Physical SFP, PoE, wired-client display,
  SLA visualization and ISP logo rendering were not validated in this CHR run.
  See the [compatibility matrix](COMPATIBILITY.md).

For future releases, follow the [release checklist](PUBLIC_RELEASE.md).
No production deployment was part of this check.
