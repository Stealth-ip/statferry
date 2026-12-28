# Security design

## RouterOS access

Use a dedicated lab account in a custom RouterOS group with only `read` and
`api` policies as the starting point. MikroTik's built-in `read` group
includes additional privileges, including reboot and access to sensitive
configuration. Restrict the account and service to the collector's management
network or address. Verify TLS against the expected router identity and trusted
CA. Fail closed on certificate or authentication errors.
See the MikroTik [user policy reference](https://manual.mikrotik.com/docs/authentication-authorization-accounting/user/)
and [API transport reference](https://manual.mikrotik.com/docs/developer-guides/api/).

Expose typed collection operations backed by a fixed allowlist of command and
argument combinations. Limit the properties retrieved to needed telemetry.
Exclude mutation commands, arbitrary scripts, file operations, and general
command passthrough. Treat controller replies and reported interface names
as untrusted input. Validate configured destinations and reject redirects or
controller-directed endpoint changes outside explicitly trusted lab endpoints.

Use SNMP only for an explicit lab comparison. Configure a dedicated SNMPv3
`authPriv` account with `read-access=yes`, `write-access=no` and a source
restriction to the collector's isolated management address. Disable access via
the default `public` community before enabling the agent. Store the username
and separate authentication and privacy passphrases in protected files. The
client sends only fixed indexed GETs. RouterOS SNMP service changes remain
operator actions. [RouterOS SNMP manual](https://manual.mikrotik.com/docs/diagnostics-monitoring-and-troubleshooting/snmp/)

IPFIX is opt-in over an isolated UDP management path. Restrict ingress at the
host firewall to the explicitly configured exporter and publish only the
needed UDP port. The source address is a filter. UDP IPFIX has no transport
authentication or confidentiality. Restrict what the operator exports because
IPFIX fields can reveal client identifiers and network activity. The process
reports counters by configured slot, with no raw records, endpoint addresses,
or transport ports in logs or stored adoption state. Keep any captures made for
lab validation private and separate from the repository.

## UniFi and container isolation

Use a designated non-production controller and a separate test site. Restrict
the inform path to trusted lab peers. An HTTP inform endpoint provides no TLS
transport protection. Keep such endpoints on a restricted management network
or private tunnel. Complete adoption manually in the test site so the bridge
needs no UniFi admin credentials.

The opt-in wired-client report can send MAC addresses, available IPv4 and
VLAN information to the bound controller. Enable it only on the test site
authorized to receive this data. RouterOS and the controller each apply their
own retention for learned records. The bridge keeps these observations in
memory and excludes them from identity state and logs. See
[ADR 0007](adr/0007-publish-wired-clients-from-bridge-hosts.md).

For the v0.2.0-rc.2 opt-in sampled routed client accounting path,
use a dedicated local UniFi OS **Network View Only** account with no
other grants. Never provide an administrator, API key or Control Plane
credential. The optional API origin is independently operator-configured
HTTPS with exact certificate validation and optional trusted CA.
The only auth POST is login with rememberMe false; the session TOKEN
is in memory, never persisted or logged, and is attached only to the
fixed local self/site/device-basic/native-network GET paths. Before
each proof the current role must be precisely non-owner, non-super-admin,
custom only Network readonly, and the explicit site scope and matched
adopted gateway/companion must verify. No redirect/proxy, unauthenticated
fallback, controller configuration write, adoption action or role
elevation is available via this API path. Expiration, denial, malformed
or changed cookie, role/scope/config mismatch and stale data withdraw
accounting. Doctor remains source-only.

The optional accounting sampler opens a separate bounded verified
RouterOS API-SSL session. It requires exact current native FDB/ARP
bindings and WAN/route scope, explicit inactive/stable FastTrack and
zero hardware-offloaded connections. It performs only scoped
count/print reads, bounded to 20 commands, two seconds, 512 KiB combined
I/O, 128 client candidates, 512 scoped records and 4096 global count.
It never enables features, resets counters, modifies rules or reads
an unfiltered connection table of records. Remote address/port tuples
are used transiently to validate a read and create a process-keyed opaque
flow digest; they are not retained in logs or persistent state, or sent
to UniFi. Only fresh exact per-client MAC/IP/VLAN and sampled cumulative
observed bytes go to the authorized controller. In-memory identity-bound
baselines break on gaps, resets or ambiguity. This is a lower bound on
sampled public IPv4 SNAT traffic, not total activity, complete history,
or a forensic/billing source. Opt-out leaves existing source access
and controller behavior unchanged.

Run the container as a non-root user with minimal permissions, a read-only
root filesystem, and a dedicated writable state mount. Protect the adoption
key as a credential. Restrict state to the process owner and keep backups, if
needed to recover the identity, under the same access controls. Treat state
loss, key rotation, and explicit readoption as operator recovery procedures.

## Logging and fixtures

Keep credentials, adoption keys, raw controller replies, private addresses,
MACs, serials, client names, and captures out of logs, CI artifacts, and Git.
Log protocol state and error categories using synthetic or redacted identifiers.
Use generated fixtures for public examples and check sanitized reproductions
before sharing. See the [reporting policy](../SECURITY.md).
