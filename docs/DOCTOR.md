# Read-only preflight diagnostics

Use `-doctor` before adoption to check the configured RouterOS API-SSL
transport, current accounting mappings, available sensor readings, and
basic reachability of the UniFi controller. It is available from RC3;
older images such as RC2 do not include it. In the v0.2.0-rc.1
[compact format](COMPACT_CONFIG.md), doctor validates both source types,
scoped PVE discovery and visible guest/NIC counts, but is explicitly
source-only: it makes no controller connection, inform, adoption, identity
creation or state write. It is not a substitute for controller acceptance.

With a configured container deployment on the intended restricted lab
network, use the same image and configuration as the service. For a
Compose example with a service named `statferry`, before starting it:

```sh
docker compose run --rm --no-deps statferry -config /run/config/config.yaml -doctor
```

For the Docker CLI quick start, use the same read-only mounts, writable
state volumes, image, and independently restricted lab network as the
service, replacing its command with `-config /run/config/config.yaml -doctor`.
Unlike the offline check, do not set `--network none` for this diagnostic.
For a local development build:

```sh
./statferry -config /path/to/config.yaml -doctor
```

Unlike the offline `-check`, doctor needs network access to the configured
sources. Legacy RouterOS doctor additionally checks controller reachability;
compact doctor does not contact the controller. Do not run it on the offline validation service with
`network_mode: none`. The existing network restriction prerequisite still
applies; the default Docker bridge does not enforce egress restrictions.

## Interpreting the output

- **PASS**: the stated operation succeeded. The RouterOS transport verifies
  the configured CA and server name, then authenticates and performs read
  commands. The port checks compare configured or discovered sources with
  current interface counters and report counts and virtual slots, not
  custom interface names or identifiers. Automatic mode uses the same
  RB5009 route/bridge discovery as measured startup. In switch-only mode
  with an explicit `switch.uplink`, doctor checks the physical port and
  bridge without querying the IPv4 route table.
- **FAIL**: a required preflight check failed. Correct the connection,
  credentials, TLS trust, mapping, or state-directory access before starting.
  Exit status is 1 if any required check fails. Invalid flags exit 2.
- **WARN**: optional evidence is absent or a diagnostic read was unavailable.
  Device temperature, negotiated link speeds, SFP readings, PoE inventory
  and power, and the selected input budget are reported only if currently
  observed. A disconnected or unsupported port may legitimately have
  no reading. Optional warnings alone do not make the diagnostic fail.
- **INFO**: scope and limits, not a measured result.

RouterOS diagnostics use one authenticated session with the configured
poll timeout capped at ten seconds. The legacy RouterOS controller connection is independently bounded by the
same cap. For an HTTP endpoint, only the
TCP connection is checked. For HTTPS, the TLS handshake must also verify
the certificate and hostname with the normal system trust store. No
HTTP request or inform is sent; reachability is not proof that adoption
or the controller's inform protocol will work.

Doctor validates configuration and reads the mounted trust/credential
files. It checks state-directory owner and access permissions without
writing even a temporary file, taking an identity lock, creating an
identity. Legacy doctor does not read saved adoption state; compact doctor
also checks existing identity metadata/bindings read-only if present.
It therefore does not prove
future actual writability, lock availability, or compatibility of a
saved identity/layout. The virtual mapping shown is based on current
configuration/discovery, not an assertion of controller-assigned slots.

Successful reads confirm the queried operations; they do not prove the
account lacks write permissions. Use a dedicated RouterOS user with
exactly the documented `read,api` policy. Neither optional client/DHCP/ARP
tables, SLA, LLDP/STP, SNMP/IPFIX, nor all future optional operations are
exhaustively tested by this preflight. Diagnostic sensor reads do not
enable any feature in the router or StatFerry.

No secrets, raw peer addresses, custom interface names, serials or MAC
addresses are included in the report. Do not include private configuration
or identity files when sharing diagnostics.
