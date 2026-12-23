# StatFerry

StatFerry shows MikroTik RouterOS telemetry in UniFi Network without replacing
your router. It runs in a separate Docker container, reads RouterOS over
API-SSL, and presents the measurements as a virtual UXG-Fiber gateway.
An optional Flex 2.5G 8 PoE companion shows individual LAN ports.

**Experimental and unofficial.** Start in a separate test site, not in a site
with a real gateway. StatFerry does not configure RouterOS, forward user
traffic, or replace UniFi device management. Use a dedicated, read-only
RouterOS account and keep adoption state private.

## Quick start

The published version is [v0.1.0-rc.2](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.2).
The instructions below use that pinned image with explicit WAN mapping.
Features documented as **main-only** require a source build; they are not
available in RC2. See the [unreleased changes](docs/RELEASE_NOTES.md#unreleased-main).

### 1. Prepare RouterOS and UniFi

- Use a Docker host that can reach RouterOS API-SSL and the UniFi inform
  endpoint over a restricted network. The image supports Linux amd64 and
  arm64. Building it locally requires Docker Buildx.
- On RouterOS 7, use a dedicated account in a custom group with exactly
  `read,api`. Assign a server certificate to `api-ssl`. Its subject alternative
  name must match the IP address or DNS name used in `routeros.endpoint`.
  Keep the public CA certificate for the StatFerry configuration.
- The initial public release targets self-hosted UniFi OS Server 6 with
  UniFi Network 11. This is a release target, not a compatibility claim for
  every build. Use a dedicated test site that can adopt a UXG-Fiber. Copy the exact
  inform URL advertised for that site, including `/inform`.
  See the [compatibility matrix](docs/COMPATIBILITY.md) for test evidence.

See the [lab setup guide](docs/LAB_SETUP.md) for service access and test-site
preparation.

### 2. Configure StatFerry

In the directory where you plan to run StatFerry, create the two local directories.
If you plan to build from source, use the repository root.

```sh
mkdir -p config.local.d secrets
```

Save this example as `config.local.d/config.yaml`. Replace the example
addresses and `counter_source` names with the values for your deployment.
This example is gateway-only. For **RB5009 + Flex**, use the
[automatic LAN setup](docs/CONFIGURATION.md#optional-flex-companion): keep
only the WAN mapping here and omit `companion.ports`.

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
  - {slot: 1, role: lan, counter_source: lan-test}
polling:
  interval: 15s
  timeout: 5s
```

Place the CA certificate in `config.local.d/router-ca.pem`. Put the RouterOS
username and password in `secrets/routeros_user` and
`secrets/routeros_password`, respectively, one value per file. Limit access
on the host and give container UID `10001` read access to the mounted files
and traversal access to their directories. Both directories are Git-ignored.
Use non-overlapping accounting sources so that a LAN bridge and its member
ports do not count the same bytes twice.

### 3. Validate, start, and adopt

For an RB5009 with the Flex companion, the [Compose quick start](docs/COMPOSE.md)
provides both persistent state volumes, file-backed secrets and an offline
validation service. The following commands show the gateway-only Docker CLI
alternative.

Pull the public, pinned Linux amd64/arm64 image from GitHub Container Registry
(GHCR). No registry login is required. See the
[`v0.1.0-rc.2` release](https://github.com/Stealth-ip/statferry/releases/tag/v0.1.0-rc.2).

```sh
IMAGE=ghcr.io/stealth-ip/statferry@sha256:d1765e08c1f8133ab51fa6e506d0cd4bc6850e9bcfef4e7c8a8374d9652ce20e
docker pull "$IMAGE"
```

Alternatively, build from the repository root instead of pulling (this uses
the checked-out source, not the published release):

```sh
docker buildx build --load -t statferry:local .
IMAGE=statferry:local
```

For a fresh RB5009 lab running main, see the
[automatic WAN and LAN configuration](docs/CONFIGURATION.md#automatic-rb5009-mapping-main-not-in-v010-rc2):
omit the entire `ports` list, and optionally add the Flex companion with its
separate state volume. Use this only with a source build. Existing explicit
maps remain valid; older adopted identities without virtual-layout evidence
must retain their explicit map.

Validate the configuration and mounts before starting. The validation command
does not contact the router or controller.

```sh
docker volume create statferry-state
docker run --rm --network none --read-only --cap-drop ALL \
  --security-opt no-new-privileges \
  --mount type=bind,src="$PWD/config.local.d",dst=/run/config,readonly \
  --mount type=bind,src="$PWD/secrets",dst=/run/secrets,readonly \
  --mount type=volume,src=statferry-state,dst=/var/lib/statferry \
  "$IMAGE" -config /run/config/config.yaml -check
```

After validation succeeds, start the service on a Docker host with independently
verified network restrictions. The default Docker bridge alone does not
restrict outbound access.

```sh
docker run -d --name statferry --restart unless-stopped \
  --read-only --cap-drop ALL --security-opt no-new-privileges \
  --mount type=bind,src="$PWD/config.local.d",dst=/run/config,readonly \
  --mount type=bind,src="$PWD/secrets",dst=/run/secrets,readonly \
  --mount type=volume,src=statferry-state,dst=/var/lib/statferry \
  "$IMAGE"
docker logs -f statferry
```

In the test site, open **Devices**, adopt the pending UXG-Fiber, and check
that it comes **Online**. In **Port Manager**, confirm that the mapped WAN
and LAN slots show counters and that rates update while traffic flows.
Use `docker stop statferry` to stop the service and keep its adoption volume.
Reuse `statferry-state` and the exact inform URL when replacing the container
to preserve the adopted device. Keep one container attached to that state
volume at a time.

## Features and limits

- **Gateway:** WAN and LAN link, counters and live rates; CPU, RAM and uptime
  when RouterOS supplies them. Historical WAN charts are not a release promise.
- **Optional WAN details:** SFP measurements, Netwatch latency and availability,
  and offline ISP name lookup for a public DHCP IPv4 address. ISP name and logo
  are different: logo rendering is up to the controller.
- **Optional Flex companion:** physical ports, available PoE readings and wired
  clients when the current RouterOS evidence is sufficient. Missing fields are
  not guessed; wired-client discovery does not provide per-client throughput.
- **Not included:** Matter and Thread integration.

**On main, not in RC2:** automatic single-WAN and LAN-bridge discovery for
eligible RB5009 devices, read-only STP observations, Flex device temperature,
and observed Loop Protect shutdowns on mapped RB5009 Flex LAN ports. These
are covered by fixtures or isolated synthetic controller tests, not a general
hardware compatibility claim. See [compatibility](docs/COMPATIBILITY.md). The
[Compose quick start](docs/COMPOSE.md) is an installation example for the
published RC2 image; an optional source-build override is separate.

See [optional configuration](docs/CONFIGURATION.md) for WAN, Flex and wired
clients. See [compatibility](docs/COMPATIBILITY.md) and
[release notes](docs/RELEASE_NOTES.md) to distinguish historical lab results
from the published public release candidate.

## Documentation

- [Lab setup](docs/LAB_SETUP.md), [Docker Compose](docs/COMPOSE.md),
  [development and Docker](docs/DEVELOPMENT.md), and [testing](docs/TESTING.md)
- [Architecture](docs/ARCHITECTURE.md) and [roadmap](ROADMAP.md)
- [Public release checklist](docs/PUBLIC_RELEASE.md) and
  [GitHub CI and Container Registry](docs/GITHUB_CI.md)
- [Contributing](CONTRIBUTING.md), [security reporting](SECURITY.md), and
  [third-party notices](THIRD_PARTY_NOTICES)

StatFerry is independent of MikroTik and Ubiquiti. Licensed under [MIT](LICENSE).
