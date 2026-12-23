# Development

The service uses Go 1.27.4. The Go module pins `go.yaml.in/yaml/v3` v3.0.5
for strict YAML parsing. Preserve the parser's Apache 2.0 license and the
MIT notice for its libyaml-derived files when redistributing binaries. The
inform adapter uses the [selected codec](adr/0002-evaluate-unifi-emu.md) and
the [accompanying notices](../THIRD_PARTY_NOTICES).

## Development checks

Use synthetic fixtures for routine development. Before opening a pull request:

```sh
gofmt -l cmd internal
go mod verify
go vet ./...
go test ./...
go test -race ./...
```

Build the Docker image for Linux amd64 and arm64; test process startup, signal
handling and state recovery separately from image builds. See [GitHub CI and
Container Registry](GITHUB_CI.md) for automation and [testing](TESTING.md) for the lab.
Keep credentials and live lab traffic outside CI.

## Configuration

Use a read-only configuration mount for endpoints, an absolute CA bundle path,
interface mapping, and polling limits. Mount router credentials as separate
secret files. Create the dedicated writable state directory before starting
the process. The service user must own it and must be the sole writer.

```yaml
routeros:
  endpoint: router.lab.example:8729
  ca_file: /run/config/router-ca.pem
  username_file: /run/secrets/routeros_user
  password_file: /run/secrets/routeros_password
unifi:
  inform_url: http://192.0.2.10:8080/inform
  inform_interval: 10s
  state_dir: /var/lib/statferry
ports:
  - {slot: 5, role: wan, counter_source: wan-test}
  - {slot: 1, role: lan, counter_source: lan-test}
polling:
  interval: 15s
  timeout: 5s
```

For explicit maps, each slot is unique within 1–7 and each counter source
maps to one slot; a gateway-only configuration needs both WAN and LAN
mappings. With a Flex companion, at least one WAN mapping is required in
this mode; LAN mapping is handled by the companion. This is the configuration
path for older releases such as RC2 and continues to be supported. RC3 can
omit `ports` for eligible RB5009 automatic mapping; see the
[complete minimal configuration and limits](CONFIGURATION.md#automatic-rb5009-mapping).
Synthetic mode, SNMP and IPFIX still require explicit mappings. The polling
interval ranges from 1s to 1h. The timeout ranges from 100ms to the configured
interval. The UniFi inform interval ranges from 5s to 1m and applies to both
the gateway and the companion. Failed informs back off up to 1m. The example
shows the defaults when those settings are omitted.

Run `go run ./cmd/statferry -config /absolute/path/to/config.yaml -check`
to validate the YAML and local mounts. The check reads the configured CA and
secret files and briefly creates and removes a temporary file in the state
directory to verify access (both directories when a companion is configured).
It does not connect to RouterOS or resolve automatic mappings. Normal
startup creates or opens `identity.json` for each emulated device under
its exclusive directory lock. Reuse the same directory and exact inform
URL across restarts. Stop the service before backing up or restoring this
directory, and protect the backup
as a credential. Restore a valid backup to recover invalid state. A fresh
directory creates a new identity and requires separate adoption.

Omit `-check` to start measured mode. A configuration without
`ports` must first resolve its mapping from RouterOS before informs start.
Polls and informs then run independently until SIGINT or SIGTERM.
See [read-only preflight diagnostics](DOCTOR.md) for the networked
`-doctor` diagnostic before measured startup. Use `-synthetic` explicitly for an
adoption pilot that sends synthetic telemetry without connecting to RouterOS.
For the lab, configure the controller's advertised IP-literal inform URL
exactly as published. The adapter rejects redirects and replies that request
a different destination.

Use the inform transport supported by the exact lab controller and keep that
path on a restricted network. See the [security design](SECURITY.md) for
trust boundaries and secret handling.

### Physical port inventory

Run the one-shot `-inspect-ports` diagnostic against a designated lab
router. An existing configuration works, and a minimal file with `routeros`
and optional `polling` settings also works. The command needs no controller
connection or adoption state.

```sh
statferry -config /run/config/config.yaml -inspect-ports
```

The JSON report lists each Ethernet or SFP interface exposed by
`/interface/ethernet/print` with its current name, factory name when
available, and link state. It joins the standard interface byte counters by
exact current name, with no dependency on UniFi slot mappings. Bridge and
VLAN totals are outside this inventory. A `counter_status` of `missing`,
`ambiguous`, or `unavailable` leaves RX and TX as `null`. Link state remains
available when only the counters are missing. A failed statistics query
returns the inventory with unavailable counters and a nonzero exit status.
Keep the report private because interface names can identify local equipment.
See the [hardware/virtual test boundary](COMPATIBILITY.md).

### Optional SNMP comparison

Add this section to an isolated lab configuration and point both endpoints at
the same lab router. Use the router's own `/interface print oid where name=...`
output to obtain each selected `ifIndex`. The sample indices are synthetic.

```yaml
snmp:
  endpoint: 192.0.2.20:161
  username_file: /run/secrets/snmp_user
  auth_protocol: sha256
  auth_password_file: /run/secrets/snmp_auth_password
  privacy_password_file: /run/secrets/snmp_privacy_password
  interface_indices:
    wan-test: 10
    lan-test: 20
```

The default authentication protocol is `sha256`. Use `auth_protocol: sha1`
only when the designated lab router's SNMPv3 account requires it. Both
profiles require AES privacy. The client uses only the configured profile.

Use `statferry -config /run/config/config.yaml -compare-snmp` for one
comparison. Run it with the same binary and mounted configuration as other
commands. It polls API-SSL, SNMPv3 and API-SSL in sequence, using the configured
timeout for each poll. It opens no UniFi session or persisted adoption identity.
It emits timestamped JSON with both API observations, the SNMP value and two
bracket results per selected slot. Exit status is zero when every SNMP value
falls within the corresponding API range. Keep the output with private lab
evidence and share only sanitized results. SNMP is activated only by the
explicit comparison flag.

### Optional IPFIX observation

Add an `ipfix` section to the measured deployment to bind a passive UDP
listener. Omit the section to keep it disabled. `-check` validates the
settings without binding. Synthetic and SNMP comparison modes leave the
listener disabled. If the configured socket cannot bind, normal startup
fails with a redacted error. An error after startup stops IPFIX reception
and leaves the API-SSL polling and inform loops running.

```yaml
ipfix:
  listen: 0.0.0.0:2055
  exporter: 192.0.2.21
  interface_indices: {1: 20, 5: 10}
```

Choose an isolated management listener. For Docker, restrict UDP publishing
to the isolated host management address, for example
`--publish 192.0.2.20:2055:2055/udp`. Restrict the network path to the
configured exporter and verify that the container sees its actual source
address. All example addresses and indices above are synthetic.

On the designated lab router, the operator creates the IPFIX target and
selects the accounting interfaces. Disable sampling for a coverage comparison.
Keep `bytes`, `packets`, `in-interface`, and `out-interface` enabled in the
RouterOS IPFIX fields. Disable unnecessary identity, address, and transport
fields at the exporter. Set the target's template refresh interval to five
minutes or less and confirm the exported indices against the router's
`/interface print oid where name=...` output. Each mapping key is an existing
port slot. Each value is the positive index that IPFIX places on the wire.
Recheck mapping after a router or interface change.

Read `IPFIX observed flow totals` from the standard service logs. Each
30-second window contains received record counts, packet counts and IP
octets by mapped ingress and egress slot, with counts for rejected datagrams,
ignored sets and unmapped records. Shutdown flushes the remaining window.
Use the result as a flow-export observation. Export expiry, sampling, UDP
delivery, and forwarding mode all affect coverage. See the
[Traffic Flow manual](https://manual.mikrotik.com/docs/diagnostics-monitoring-and-troubleshooting/traffic-flow/)
and [ADR 0005](adr/0005-evaluate-ipfix-reception.md).

## Docker

Build and load the image for your Linux target. Run the two builds separately
when checking both architectures with a local Docker image store.

```sh
docker buildx build --platform linux/arm64 --load -t statferry:arm64 .
docker buildx build --platform linux/amd64 --load -t statferry:amd64 .
```

The runtime runs as numeric UID and GID `10001`. It contains the static Go
binary, a system CA bundle for HTTPS, and readable notices under
`/usr/share/licenses/statferry/`. RouterOS API-SSL uses the lab CA from the
configuration. The image starts with `/run/config/config.yaml` by default.

Save the configuration example in `config.local.d/config.yaml` and place its
CA bundle in `config.local.d/router-ca.pem`. Store the RouterOS credentials
in separate files under `secrets/`. Give UID `10001` read access to the
mounted files and traversal access to the mounted directories. Keep that
access restricted on the host. Docker initializes a fresh local named volume
from the image's owner-only state directory. For an existing volume or a bind
mount, provide a dedicated state directory owned by UID `10001` with mode
`0700`.

```sh
docker volume create statferry-state
docker run --rm --read-only --cap-drop ALL --security-opt no-new-privileges \
  --mount type=bind,src="$PWD/config.local.d",dst=/run/config,readonly \
  --mount type=bind,src="$PWD/secrets",dst=/run/secrets,readonly \
  --mount type=volume,src=statferry-state,dst=/var/lib/statferry \
  statferry:arm64 -config /run/config/config.yaml -check
```

To start the measured service, run the command on the restricted lab network
with just the image name at the end. For a synthetic pilot, replace `-check`
with `-synthetic`. Choose the tag for your host and reuse the same state volume
and exact inform URL when replacing the container.

For an existing deployment, keep its volume name and mount target, including
`/var/lib/microfi` or `/var/lib/mikrounifi` if configured. To switch to
`/var/lib/statferry`, stop the old container, mount the same volume at the new
target, and set `unifi.state_dir` to match. Keep the same inform URL. Update
direct invocations and entrypoint overrides to use `/usr/local/bin/statferry`.

Use the offline CLI check for mounted configuration, and the
[isolated lab acceptance](TESTING.md#isolated-lab-acceptance) for measured
telemetry and restart behavior.

## Negotiated link speed

Set `port_speed: true` under `routeros` to enable experimental link speed
telemetry for mapped physical ports. The collector adds one Ethernet inventory
and one bounded, one-shot Ethernet monitor query to the measured poll. It
reports speed in megabits per second on ports observed up and omits the field
when speed is unavailable, the link is down, or the sample is stale. This
setting is off by default.

RouterOS describes the monitor's `status` and `rate` in its
[Ethernet documentation](https://help.mikrotik.com/docs/spaces/ROS/pages/8323191/Ethernet#Ethernet-Monitor).
The `port_table[].speed` representation follows the
[unifi-openwrt port telemetry description](https://github.com/antoniocosta/unifi-openwrt/blob/main/docs/internals.md#ports-if_table-port_table).
The StatFerry fixture checks the outgoing inform fields. Confirm the display
and how it clears after a link change on a designated isolated controller
before claiming model-specific compatibility.
