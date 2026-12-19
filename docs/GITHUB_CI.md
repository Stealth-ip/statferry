# GitHub CI and Docker Hub

GitHub Actions checks formatting and Go modules, runs vet and tests (including
the race detector), and builds Linux amd64 and arm64 on pull requests and
pushes to main. CI smoke-tests the amd64 container without network access;
cross-building arm64 does not establish arm64 runtime or lab compatibility.

Docker Hub publishing does not run on a pull request, push or merge. To set
it up after the GitHub repository is initialized:

1. Create the intended Docker Hub repository before the first push and check
   its visibility. A private GitHub repository does not make its Docker Hub
   image private. Keep both private until ready to publish.
2. In GitHub Settings → Environments, create the environment named
   dockerhub, restrict it to main, and enable a reviewer if available.
   Add environment variable DOCKERHUB_IMAGE (namespace/statferry) and
   environment secrets DOCKERHUB_USERNAME and DOCKERHUB_TOKEN. Use a
   dedicated token with the narrowest available push access and no delete
   permission. Leave the credentials unset while testing ordinary CI.
3. When authorized to push an image, run CI and Docker image from main and
   explicitly enable publish. The workflow retests that commit and pushes
   its SHA tag. It records the verified amd64/arm64 index digest in the job
   summary. Pin that digest where you deploy.

No latest tag, release tag, Homelab PR or deployment is produced by this
workflow. Run the separate [release checklist](PUBLIC_RELEASE.md) before
opening the repository or advertising a supported release.
