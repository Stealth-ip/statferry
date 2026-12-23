# Docker Compose (RB5009 + Flex)

The [Compose example](../compose.yaml) is for a fresh installation with a
separate gateway and Flex companion. It pins the same published multiarch
GHCR image as the [quick start](../README.md#3-validate-start-and-adopt).
A Docker Engine with the Compose v2 plugin is required. No Docker registry
login is required.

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
addresses and the WAN counter source with the actual test endpoints and
RouterOS interface name. The manual WAN mapping is required by the pinned
release candidate. On an identified RB5009 the Flex LAN ports are mapped
automatically; no `companion.ports` list is needed.

```yaml
routeros:
  endpoint: 192.0.2.20:8729
  ca_file: /run/config/router-ca.pem
  username_file: /run/secrets/routeros_user
  password_file: /run/secrets/routeros_password
unifi:
  inform_url: http://192.0.2.10:8080/inform
  state_dir: /var/lib/statferry
ports:
  - {slot: 5, role: wan, counter_source: wan-test}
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
previous configuration. Validate before restarting. Do not run
`docker compose down -v`: it deletes the named volumes, and new volumes
create new device identities.

An existing installation may have different volume names. Do not start
this fresh example alongside it. For migration, stop the previous instance
and explicitly configure Compose to reuse the actual existing volumes
as external volumes with their exact names; preserve their mount paths and
inform URL. Back up state first.
