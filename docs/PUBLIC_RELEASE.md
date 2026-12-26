# Public release checklist

This is a checklist, not a publication decision. The public repository,
CI workflow and GHCR package are separate from the development and
private deployment automation. Do not treat a successful development build
as approval to promote a stable release or deploy.

## Review the exact source to publish

- Inspect the candidate tree and every commit, tag and branch that will be
  published. Check for credentials, private endpoints and identifiers, raw
  captures, adoption state and local configuration. Review screenshots and
  generated assets separately. Do not mirror development refs by default.
- If only a reviewed snapshot is suitable, preserve copyright and third-party
  attribution and record the source revision. Removing a file in a later
  commit does not remove it from published history.
- Keep private Gitea workflows, Homelab promotion scripts and deploy credentials
  out of the public source export. The separate [GitHub CI](GITHUB_CI.md)
  publishes SHA images on verified main pushes; review the source before merge.
  Review the Docker build context for local files and verify bundled license
  and data notices in both image variants.
- Review retained Actions logs and artifacts and any attached image provenance
  before opening visibility. Confirm package visibility separately and test
  anonymous pulls of the approved digest after public publication.
- Before changing visibility, review [SECURITY.md](../SECURITY.md) and plan a
  private reporting channel. Once the repository is public, enable and verify
  GitHub private vulnerability reporting before creating the release tag.

## Verify the release candidate

1. Record the exact source revision, OCI index digest, and both Linux platform
   manifests (amd64 and arm64). Run tests and build both images.
2. In an isolated site, record the RouterOS, UniFi OS Server and UniFi Network
   versions. Adopt the gateway, confirm live WAN/LAN counters and health,
   restart, and confirm the same device identity comes back Online.
3. If claiming Flex support, also verify that the companion adopts and
   reconnects with its own volume, LAN slots are not duplicated, and observed
   PoE data corresponds to the configured ports. Record which wired-client,
   WAN SLA, and ISP/SFP views were observed and which were not.
4. Exercise upgrade and rollback with protected lab state. Retain the previous
   image and state backup. Do not use a production state volume or claim a
   version or architecture works unless it was tested.
5. For the next candidate, exercise the [automatic discovery path](TESTING.md#automatic-rb5009-mapping)
   with a fresh identity and explicit-map upgrade/rollback as appropriate.
   Check Compose resolution, offline validation, actual container mounts and
   retained state. Keep the known-good previous image and configuration for
   rollback.
   Distinguish fixtures, synthetic controller UI and real router readings for
   STP, temperature and Loop Protect.
6. Record scope and known gaps in [release notes](RELEASE_NOTES.md). Keep
   Matter, historical WAN charts, and unverified UI behavior out of the
   release claims. Only promote a version or `latest` tag after explicit approval.
   When the verified image is public, align the applicable installation
   examples, version-specific notes and roadmap. An RC keeps stable
   `latest`, the stable quick start and stable Compose pins unchanged;
   document its separate version tag and immutable digest in the GitHub
   prerelease record. Do not advertise main-only configuration against an
   older published image.
