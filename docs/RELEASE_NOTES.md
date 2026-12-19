# Release notes

## Public release candidate (pending)

No public release or public container image is recorded here yet. The initial
public candidate targets self-hosted UniFi OS Server 6 / UniFi Network 11.
Record the exact candidate commit, OCI index digest, platform manifests, and
lab results before tagging. The [public release checklist](PUBLIC_RELEASE.md)
defines the evidence required. The older internal candidate below is not
validation of the new controller or Flex companion.

## Historical internal v0.1.0 MVP candidate

## Supported lab scope

- The bridge reads telemetry through verified RouterOS API-SSL. The lab
  account uses the `read` and `api` policies, and polling uses fixed read
  projections. The controller can update the bridge's own adoption session.
- The emulated UXG-Fiber reports live WAN/LAN RX and TX counters and rates,
  interface state, CPU, RAM, and uptime. A persistent volume keeps the
  same controller record after container replacement.
- The verified lab used MikroTik CHR 7.24.7 long-term x86-64 with VirtIO
  interfaces and the free license, and UniFi OS Server 5.1.42 with UniFi
  Network 10.5.67 build 35187. The selected StatFerry images ran on native
  Linux amd64 and arm64 against that tuple. See the
  [acceptance report](RELEASE_CANDIDATE.md#statferry-archive-requalification).

Historical WAN charts are outside this MVP. During sustained traffic,
the verified UniFi build showed live rates while the site history recorded
zero WAN bytes. DHCP and ARP collection, client and topology presentation,
SNMP, and IPFIX belong to subsequent work. Physical RB5009 observations
are a separate validation target.

## Artifact identity

The previous verified candidate was built under the original MikroUniFi
name from `29083f4b7eff6232110e8203822621e96f30d02d`. Its build inputs matched
the inputs of the two port-rate images byte for byte. A local OCI archive
combines those exact manifests, configurations, and layers. Both
architectures share a single
[OCI image index](https://github.com/opencontainers/image-spec/blob/v1.1.1/image-index.md).

| Artifact | SHA-256 digest |
| --- | --- |
| Image index | `bc9d149e1c23bf0504bb0bab3e4aee7fb50ccef257507b8b4bb99eb43fe671c0` |
| OCI archive | `bfc1e7daa53a16e68b12ddab76d48c8cc5948595bfc0f1b82a1fb8c1676c6a07` |
| Linux amd64 manifest | `c78ea24cdea47770bbf99d0898f3db6d63cf1c2828252d1c5b56e89f9cc91e03` |
| Linux arm64 manifest | `4833c1ed7bbe82ce75b4add4a59cc2245927edb335dc296a80c2811bcfc058b2` |

The image includes the project [MIT license](../LICENSE) and
[third-party notices](../THIRD_PARTY_NOTICES), along with YAML, Go, and
Debian CA bundle notices under `/usr/share/licenses/mikrounifi/`. The
runtime checks verified these files independently for each architecture.

## Upgrade and rollback validation

The original candidate passed T09 on 2026-11-30 on native Linux amd64 with
Podman 5.4.2 and the lab versions above. The starting image came from
`525706343936bc76104dd234489d516824fa2655` with manifest
`sha256:4eeed4caf9c9d1e569f5150b757cd115392251c891939e7b9919f878452549c4`.
The test started that image, upgraded to the candidate, and rolled back to
the previous image. Each phase produced two fresh Online heartbeats on the
same adopted record with CHR counters for WAN and LAN slots 1 and 5,
CPU, RAM, and uptime. Each container shut down cleanly. The dedicated state
volume kept the same bytes as the protected pre-upgrade backup, and the
original lab state remained byte-identical. The images use the same state
format. Native arm64 has live telemetry and restart evidence from the
[port-rate follow-up](RELEASE_CANDIDATE.md#port-rate-follow-up).

## StatFerry packaging check

On 2026-12-02, Docker Desktop's Linux arm64 engine (Docker 29.9.3,
Buildx 0.38.1) built the local archive `statferry-bc1d33d.oci.tar` from
`bc1d33d15c0e4bbc033dc2963133554757567528` using the pinned Dockerfile.

| Artifact | SHA-256 digest |
| --- | --- |
| OCI archive | `8d885dd90d2938e8b95a6d6624ef106ccf883dcae32b44291d0e7a8d94256746` |
| Multi-platform image index | `486b5b7390c902d199a9e5d4a627fe7a0d3402ac0c8ed6831cd8272362dbb8f3` |
| Linux amd64 manifest | `e2c2f2a6b5fe27605e0e5bdad3ac161be7eae91d07dcfcf8d1cdf09ff3e3bebc` |
| Linux arm64 manifest | `00bcbd45facdfcf94d008e050b4c358547076f828973203a74c4cfd15cbe6bb4` |

The check verified image configurations, layer digests, and bundled
notices on both platforms. Runtime imports from the archive matched the
verified configuration and uncompressed layer digests. Native arm64 and
emulated amd64 ran `statferry -help` and the networkless `-check` with
read-only synthetic configuration and disposable writable volumes at
`/var/lib/statferry`, `/var/lib/microfi`, and `/var/lib/mikrounifi`.

The same archive passed the [live T06 and T08 checks on native amd64 and arm64](RELEASE_CANDIDATE.md#statferry-archive-requalification).
The exact image imports displayed live port totals and rates in UniFi,
reported measured router health, and reconnected to the existing record
after restart and container replacement.

## StatFerry upgrade and rollback

On 2026-12-02, the selected StatFerry archive passed T09 on native Linux
amd64 with Podman 5.4.2 and the
[same isolated CHR and UniFi lab](RELEASE_CANDIDATE.md#statferry-archive-requalification).
The sequence was the previous candidate from `29083f4`, the StatFerry image
from `bc1d33d`, and the previous candidate again. The archive and manifest
digests were verified before import. Each imported image matched its
archive's configuration and uncompressed layer digests.

Each phase used the same fixed inform URL and a protected copy of the same
adoption volume at `/var/lib/mikrounifi`. Each phase produced two advancing
measured Online heartbeats for the same adopted record, with observed WAN
and LAN link state and byte counters in slots 1 and 5, CPU, RAM, and uptime.
All three containers shut down gracefully with exit code zero. The test
volume and original lab adoption state matched the pre-upgrade backup
byte for byte, so rollback reused the volume directly. The normalized CHR
configuration also matched the pre-test baseline. Both guests returned to
their stopped state after the temporary resources were removed.

Together with the two-architecture live checks, this selects
`statferry-bc1d33d.oci.tar` as the verified internal v0.1.0 candidate. Retain
the previous archive as the tested rollback image.

## Operator checklist

1. Prepare the [isolated lab](LAB_SETUP.md) and follow the
   [configuration and container instructions](DEVELOPMENT.md#docker).
   Use the architecture-specific manifest and retain the previous verified
   image for rollback. Preserve the exact inform URL and controller binding.
2. Stop the old container and take a protected backup of the adoption state
   volume. Start one candidate container as UID/GID `10001` with the same
   configuration and state volume. Verify the same adopted record is Online
   and receives fresh counters and health.
3. To roll back, stop the candidate and start the verified previous image by
   digest with the same volume. Check the same record and fresh telemetry.
   Keep the pre-upgrade backup private. If restoration is needed, restore
   it with both containers stopped and retain the state directory's ownership
   and permissions.

For vulnerabilities, use the [private reporting procedure](../SECURITY.md)
agreed with the maintainer. A private reporting channel that public users can
find still needs maintainer verification before public release. Tag,
registry, and public-release approval are tracked separately in the
[release plan](IMPLEMENTATION_PLAN.md#release-plan).
