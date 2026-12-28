# Docker Compose (RB5009 + Flex)

The [Compose example](../compose.yaml) is for a fresh installation with a
separate gateway and Flex companion. It pins the same published multiarch
GHCR v0.2.0 image as the [quick start](../README.md#3-validate-start-and-adopt).
This default Compose example retains the existing RouterOS-only legacy
schema and separate gateway/Flex state volumes. For compact v3 with
RouterOS and/or Proxmox, use the [separate compact installation](#compact-mixed-source-installation)
with its own state root, CA files and credentials.
A Docker Engine with the Compose v2 plugin is required. No Docker registry
login is required. For switch-only mode, use the single-state-volume
[Docker CLI quick start](../README.md#quick-start) instead.

Start on an isolated test site and a Docker host with separately enforced
network restrictions. Allow the container to reach the assigned RouterOS
API-SSL and UniFi inform endpoints; restrict other network paths as required
by the lab. The default Compose bridge is **not** an outbound access policy.
The example publishes no ports. See the [lab setup](LAB_SETUP.md) for
prerequisites and RouterOS read-only API access.

## 1. Prepare local files

From the repository root (or a private directory containing `compose.yaml`):

```sh
mkdir -m 0750 config.local.d
mkdir -m 0700 secrets
```

Save the following as `config.local.d/config.yaml`. Replace the documentation
addresses with the actual test endpoints. A fresh eligible RB5009 discovers
one main-table IPv4 WAN and eligible LAN bridge automatically; there is no
`ports` or `companion.ports` list. Use the
[explicit map](CONFIGURATION.md#explicit-port-mapping) for other models,
ambiguous discovery or older adopted identities without layout evidence.

```yaml
routeros:
  endpoint: 192.0.2.20:8729
  ca_file: /run/config/router-ca.pem
  username_file: /run/secrets/routeros_user
  password_file: /run/secrets/routeros_password
unifi:
  inform_url: http://192.0.2.10:8080/inform
  state_dir: /var/lib/statferry
companion:
  state_dir: /var/lib/statferry-lan
```

Export the public RouterOS CA certificate (not its private key) to
`config.local.d/router-ca.pem`. Store the dedicated RouterOS read-only
account name and password in `secrets/routeros_user` and
`secrets/routeros_password`, one value per file. Do not put credentials in
the Compose YAML, environment variables, Git, or shell command arguments.
Both local directories are Git-ignored in this repository.

The image runs as UID/GID `10001:10001`. With a conventional rootful Docker
Engine on Linux, for files created by the operator, the following permissions
allow the container to read configuration and secrets without making them
world-readable:

```sh
sudo chgrp 10001 config.local.d config.local.d/config.yaml config.local.d/router-ca.pem
chmod 0750 config.local.d
chmod 0640 config.local.d/config.yaml config.local.d/router-ca.pem
chmod 0700 secrets
sudo chown 10001:10001 secrets/routeros_user secrets/routeros_password
sudo chmod 0400 secrets/routeros_user secrets/routeros_password
```

Compose mounts these file-based secrets read-only at `/run/secrets/`.
They are not an encrypted secret store, and Docker Compose does not remap
the ownership of a host-backed secret file. If using rootless Docker or
user-namespace remapping, grant the mapped host UID/GID equivalent read and
traversal permissions instead of assuming the numeric container IDs match.

## 2. Validate before starting

```sh
docker compose pull statferry
docker compose config --quiet
docker compose run --rm --no-deps check
```

The one-shot `check` service uses the same configuration, secret files, UID,
image and state volumes as `statferry`, but has no network access. It runs
StatFerry's offline `-check`, which checks local configuration and mounts
without adopting devices or contacting endpoints. The profile keeps it out
of normal `docker compose up`. Stop any running instance before reusing its
state volumes for validation.

To check actual discovery and peer reachability before adoption, use the
same restricted network as the service:

```sh
docker compose run --rm --no-deps statferry -config /run/config/config.yaml -doctor
```

See [preflight diagnostics](DOCTOR.md) for what PASS/WARN/FAIL establish.
Doctor sends no inform and does not write adoption state. It does not
replace the isolated offline check.

## 3. Start and adopt

Once validation succeeds and network restrictions are independently verified:

```sh
docker compose up -d statferry
docker compose logs -f statferry
```

Adopt the pending gateway in the dedicated test site first, then the pending
Flex companion. Confirm both devices come Online and check live port
measurements in Port Manager. See the
[optional configuration](CONFIGURATION.md#optional-flex-companion) for other
features and the [release notes](RELEASE_NOTES.md) for version-specific support.

## Source-build alternative

To test a local source build instead of the published image, use the same
[automatic configuration](CONFIGURATION.md#automatic-rb5009-mapping) where
supported. Use a separate test directory/checkout, test site and fresh
project state, not a running instance or its adoption volumes. Prepare the same
local secret and CA paths with the permissions above.

From that checkout, build the image:

```sh
docker buildx build --load -t statferry:local .
```

Save the following as the ignored local file
`config.local.d/compose.source.yaml` to override the image for both services
without changing the release pin:

```yaml
services:
  statferry:
    image: statferry:local
  check:
    image: statferry:local
```

Use the same project name and override on every command. This example
uses a separate fresh project `statferry-source`.

```sh
docker compose -p statferry-source -f compose.yaml -f config.local.d/compose.source.yaml config --quiet
docker compose -p statferry-source -f compose.yaml -f config.local.d/compose.source.yaml run --rm --no-deps --pull never check
docker compose -p statferry-source -f compose.yaml -f config.local.d/compose.source.yaml up -d --pull never statferry
```

The last command starts measured discovery. Verify the independent network
restrictions first. The offline check alone does not establish that a
router's topology is eligible. Use explicit mapping when discovery is
ambiguous, or when an older adopted identity lacks virtual-layout evidence.

## 4. Preserve identity and roll back

The two Compose named volumes, `gateway-state` and `lan-state`, are created
from the image's private writable state directories. With the default Compose
project name `statferry`, their Docker volume names are
`statferry_gateway-state` and `statferry_lan-state`. Keep the same project
name, both volumes and the exact inform URL when updating the image.
Only one running StatFerry instance should use this pair.

```sh
docker compose stop statferry
```

Stop the service before backing up either volume or restoring a backup.
Keep both backups private, because they contain adoption credentials.
For an upgrade, save the previous Compose image digest and configuration as
well. To roll back, stop the instance, restore the prior image reference,
and, if needed for compatibility, both matching saved volumes and the
previous configuration. When rolling back from automatic maps in RC3 to RC2,
restore the corresponding explicit configuration and compatible state backup.
Validate before restarting. Do not run
`docker compose down -v`: it deletes the named volumes, and new volumes
create new device identities.

An existing installation may have different volume names. Do not start
this fresh example alongside it. For migration, stop the previous instance
and explicitly configure Compose to reuse the actual existing volumes
as external volumes with their exact names; preserve their mount paths and
inform URL. Back up state first.

## Compact mixed-source installation

Use [compose.compact.yaml](../compose.compact.yaml) in a new private
directory with the [compact v3 configuration](COMPACT_CONFIG.md). Both
examples pin the same v0.2.0 image; the compact example uses a separate
project and one writable state volume, not the existing legacy volumes.

Save the compact document as `config.local.d/config.yaml` using the
paths under `/run/config` and `/run/secrets` in the
[README example](../README.md#v020-compact-mixed-source-configuration).
Place the CA files in `config.local.d/` and only the needed mounted
credential files in `secrets/`. For rootful Linux Docker, give container
UID/GID 10001 read access to the files and directories while keeping
credentials private. For example, after creating the files:

```sh
sudo chgrp 10001 config.local.d secrets
chmod 0750 config.local.d secrets
sudo chgrp 10001 config.local.d/config.yaml config.local.d/*.pem
chmod 0640 config.local.d/config.yaml config.local.d/*.pem
sudo chown 10001:10001 secrets/*
sudo chmod 0400 secrets/*
```

Adjust host ownership for user-namespace mapping or rootless Docker.
Only include relevant files; directory bind mounts are read-only but
visible to the application. The examples publish no ports and do not
enforce outbound network isolation.

```sh
docker compose -f compose.compact.yaml pull statferry
docker compose -f compose.compact.yaml config --quiet
docker compose -f compose.compact.yaml run --rm --no-deps check
docker compose -f compose.compact.yaml run --rm --no-deps statferry -config /run/config/config.yaml -doctor
docker compose -f compose.compact.yaml up -d statferry
```

Run doctor and startup only on the independently restricted test network.
Adopt the intended devices in an isolated site. On update, keep the exact
inform URL, source keys, profile/bridge identities and state volume.
Stop before backing up or restoring state, and never use `down -v`.
Use the explicit offline import and rollback procedures in
[compact configuration](COMPACT_CONFIG.md) rather than pointing the new
state root at unrelated legacy volumes.
