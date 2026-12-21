# GitHub CI and Container Registry

GitHub Actions checks formatting and Go modules, runs vet and tests (including
the race detector), and builds Linux amd64 and arm64 on pull requests and
pushes to main. CI smoke-tests the amd64 container without network access;
cross-building or pulling arm64 does not establish native runtime or lab
compatibility.

Publishing to the GitHub Container Registry (GHCR) is manual and only allowed
from main. No Docker Hub account, secret, or repository variable is needed.

1. In GitHub Settings → Environments, configure the `ghcr` environment.
   Restrict it to main and enable a reviewer if available and appropriate.
2. Keep the GitHub repository and GHCR package private until separately
   approved for public release. On first publication GHCR creates a private
   package. If a package already exists, independently confirm its visibility
   and that this repository is allowed to publish to it before dispatch.
3. In GitHub Actions, run **CI and Docker image** from main and enable
   **publish**. The workflow retests that commit and signs in with the short-lived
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

No latest tag, release tag, Homelab PR or deployment is produced by this
workflow. Run the separate [release checklist](PUBLIC_RELEASE.md) before
opening the repository or advertising a supported release.
