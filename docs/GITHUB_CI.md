# GitHub CI and Container Registry

GitHub Actions checks formatting and Go modules, runs vet and tests (including
the race detector), and builds Linux amd64 and arm64 on pull requests and
pushes to main. CI smoke-tests the amd64 container without network access;
cross-building or pulling arm64 does not establish native runtime or lab
compatibility.

On main after RC3, the Docker build receives the exact checked-out source
SHA via `STATFERRY_REVISION`, validated and embedded in the binary. Both existing
`service started` and normal `service stopped` JSON log messages include
the same `version: "sha-<commit>"`. Run the image with `-version` to check it
offline without configuration or secrets; CI verifies the built and pulled
amd64 executable. Release aliases do not change the binary version. The
already published RC3 image predates this diagnostic.

A native Go build uses its VCS revision (with `-dirty` for a modified tree).
An unstamped local container reports `dev`. Only supply the Docker build
argument for a build context verified to match that exact clean source;
otherwise leave it unset. A normal stop log requires orderly shutdown;
an externally killed process cannot emit one.

Every verified push to main publishes a GitHub Container Registry (GHCR)
SHA-tagged development image. Pull requests never publish. A manual push to
GHCR can still be requested from main for recovery. No Docker Hub account,
secret, or repository variable is needed.

1. In GitHub Settings → Environments, configure the `ghcr` environment.
   Restrict it to main and enable a reviewer if available and appropriate.
2. For this public project, independently confirm GHCR package visibility
   and that this repository is allowed to publish to it before merging or
   manually dispatching.
   Visibility is a separate setting from repository visibility; new private
   test packages must not be made public without approval.
3. After merging, **CI and Docker image** runs automatically. If manually
   recovering a failed publication, run it on main with **publish** checked.
   The workflow tests that commit before signing in with the short-lived
   `GITHUB_TOKEN`, scoped to package writes only in the publish job. It pushes
   `ghcr.io/stealth-ip/statferry:sha-<commit>`, verifies the amd64/arm64 registry
   index and pulls both variants by digest. It checks the attached minimal
   provenance, image labels and environment, and bundled notices without
   printing the raw metadata. Pin the exact reference from the job summary
   where you deploy.

To pull a private package outside GitHub Actions, authenticate to GHCR with a
GitHub personal access token (classic) that has `read:packages` and package
access. A public GHCR package can be pulled anonymously. See
[GitHub's Container Registry documentation](https://docs.github.com/en/packages/working-with-a-github-packages-registry/working-with-the-container-registry).

No latest tag, release tag or deployment is produced by this workflow.
Run the separate [release checklist](PUBLIC_RELEASE.md) before promoting
an exact digest to a version tag or advertising release compatibility.
The [release notes](RELEASE_NOTES.md) identify the published candidates;
a SHA image on main is not a stable release or approval to deploy.

For an explicitly approved release candidate, manually run **Promote
verified RC image** on protected `main`. Supply the unused `vX.Y.Z-rc.N`
version (for example `v0.2.0-rc.1`), the full 40-character source commit,
and the exact verified `sha256:` OCI index digest recorded by the successful
SHA-image publication job. The source commit must be an ancestor of the
current main checkout; also supply the exact successful main-push CI run
ID. The workflow independently checks the source run's identity, successful
standard/race/build/verify/publish jobs and the index digest recorded in the
successful publish job's Buildx log. It does not display raw logs. The
existing SHA tag and immutable index bytes must match that digest. The workflow checks both Linux platform manifests, provenance
attachments, anonymous pulls, revision labels and the embedded amd64
`-version`, then copies the exact index bytes, without rebuilding. A different
existing RC digest is rejected; a matching alias is idempotent. All RC
promotions are serialized and the target is rechecked immediately before a
conditional PUT. Do not run direct registry tag writers concurrently: not
all registries guarantee compare-and-set semantics for conditional tag
writes. Verify the resulting version alias/index and record the exact source
and immutable index in the GitHub prerelease record (separate action). A release candidate does
not replace any stable version or `latest`, does not change the stable Compose
example, and does not authorize a deployment. Keep RC image and deployment
pins explicit and separate from stable references.

Stable v0.2.0 was explicitly approved and promoted from the existing
RC2 index via a separate exact-digest release job. The stable/index and
`latest` aliases match the tested artifact, previous version/RC aliases
are unchanged, and a GitHub stable release points to the exact source
commit. See the [release record](RELEASE_NOTES.md#v020); promotion does
not authorize a production deployment.
