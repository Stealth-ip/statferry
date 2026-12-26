# Architecture

StatFerry runs as a single Docker container outside the router. It bundles
the collectors, telemetry normalization, mappers, and the UXG-Fiber inform
adapter. The RouterOS collector polls the router over the binary
API with TLS. The adapter sends inform messages to the designated lab
controller and processes its replies. User traffic flows through RouterOS.

```text
                                   +-- StatFerry container -------------------+
RouterOS 7 <---- read-only API --- | RouterOS collector                       |
                                   |           v                              |
                                   | Telemetry normalization and mapping      |
                                   |           v                              |
Lab UniFi Network <---- inform --- | UXG-Fiber inform adapter                 |
                                   +-----------|------------------------------+
                                               v
                                     Adoption state volume
```

The container keeps gateway adoption state on a mounted volume and optional
Flex adoption state on a separate volume. In opt-in switch-only mode, only
a Flex identity uses the configured state volume; no gateway adapter runs.
See [ADR 0020](adr/0020-standalone-switch.md) and
[ADR 0021](adr/0021-explicit-bridged-switch-uplink.md). Each deployment requires
one bridge container and uses the existing RouterOS device and UniFi Network
controller. The bridge requires no separate database.

Collectors and mappers run in the same container. Diagnostic SNMP and the
optional IPFIX receiver use the same binary; IPFIX remains disabled until
configured and requires an operator-configured RouterOS exporter.

## Built-in source boundary

The application explicitly selects the RouterOS constructor through the
immutable registry in `internal/source`. Registration is inert: only
opening a selected adapter invokes its constructor. Unsupported kinds
and constructor failures do not fall back to another source. All existing
live acquisition entry points, including mapping discovery, doctor,
port inspection and the API side of SNMP comparison, use this boundary.
Offline validation still does not construct an adapter.

The registry is independent of configuration and UniFi models. It
defines the adapter lifecycle contract and supports typed read capabilities. The current
RouterOS collector still carries the legacy projection inputs and
`telemetry.Sample`; that is a temporary compatibility seam, not a
required observation type for new sources. The Proxmox inventory uses a separate typed acquisition capability.
See [ADR 0022](adr/0022-compiled-in-source-adapters.md).

The source-independent profiles in `internal/profile` describe model
identity, virtual firmware metadata and port geometry. The existing
RouterOS renderers still apply their existing projection rules. The
USL48 profile has 52 positions: 47 guest NIC slots, copper uplink 48
and four unassigned SFP slots. Profile metadata is not link or client
evidence. The USL48 projection consumes typed Proxmox inventory, assigning
current node-bound NICs to ephemeral numeric VMID/net-index slots and
rendering configured guest labels. A fresh eligible configured MAC becomes
a static logical inventory client with logical link-up, not a learned
attachment or measured physical carrier. The same ownership eligibility
controls both the row and green link; no speed or duplex is fabricated. The PVE
adapter is independent of UniFi metadata and legacy telemetry.Sample;
configuration and running-state evidence never imply live physical
connectivity. Only identity/adoption state persists; guest positions
are never written or restored. See [ADR 0023](adr/0023-stateless-proxmox-logical-inventory.md). The existing inform session is reused; the optional configured
parent hint is not a measured or reciprocal link.
See [Proxmox preflight](PROXMOX.md) for the bounded API and ACL scope.
Version 3 supervises up to eight PVE instances with independent pollers,
v2 identity stores and inform clients. A process-local coordinator
commits validated inventory facts and reserves exact outgoing logical
claims under one mutex; no network I/O occurs under that lock. Duplicate
MAC/VMID evidence and unacknowledged migration handoffs suppress both
logical rows and traffic while healthy siblings continue. No persisted
guest state or slot allocations. See [ADR 0024](adr/0024-coordinate-proxmox-instances.md).

Unversioned configurations keep their v1 adoption state. The [opt-in
v2 configuration](CONFIGURATION.md#opt-in-model-profiles) requires a
fresh state directory bound to the exact controller URL, model and
source/projection identifiers. It never converts or reuses v1 state.

## RouterOS collector and telemetry

The collector reuses one authenticated API-SSL connection verified against the
configured CA and endpoint identity. Polls run serially. A transport or protocol
failure discards the connection so the next poll can reconnect. Each poll reads
CPU load, total and free memory, and uptime through
`/system/resource/print`. It reads interface names, link state, and byte
counters through `/interface/print` with `=stats=`. See the
[compatibility notes](COMPATIBILITY.md).

Samples use CPU percentage, byte counters and memory, `time.Duration` uptime,
and a timestamp. An incomplete resource record or counter row is omitted.
If RouterOS rejects the resource query but the connection and interface
query still work, independent measurements continue at the normal cadence.
Board-dependent measurements require an identified model.
A valid counter row may have an unknown link state. The same poll can still
return its other complete observations. See the
[RouterOS API](https://manual.mikrotik.com/docs/developer-guides/api/),
[resource fields](https://help.mikrotik.com/docs/spaces/ROS/pages/40992875/Resource),
and [interface counters](https://help.mikrotik.com/docs/spaces/ROS/pages/139526175/Interface%20stats%20and%20monitor-traffic).

Keep cumulative counters as unsigned values. Compute rates from observed
deltas and elapsed time when consecutive samples have the same source and
a valid baseline. Rebaseline after a reboot, counter decrease, or mapping
change. Represent missing or stale values explicitly and validate what the
controller displays in those cases. The collector applies a deadline to each
poll, reconnects on the next attempt, and backs off after errors. The inform
loop runs independently. It reads a snapshot that expires after two poll
intervals plus a timeout. A failed poll with no observations clears the
current snapshot and rate baselines. Partial polls supply their valid fields.

The one-shot `-compare-snmp` diagnostic reads explicitly mapped IF-MIB octet
counters between API-SSL polls. It keeps the raw observations separate and
checks each direction against its API bracket. API-SSL supplies the normal
bridge telemetry stream without an SNMP fallback. See
[ADR 0004](adr/0004-evaluate-snmp-interface-counters.md).

The optional IPFIX listener runs beside the measured poller. It converts the
RouterOS export's packet and IP-octet deltas into log aggregates by ingress
and egress slot. It has no interface to the adoption store, UniFi inform or
API-SSL baselines. See [ADR 0005](adr/0005-evaluate-ipfix-reception.md).

A measured Flex companion can report current device temperature from the
RouterOS system health table. The same fixed projection is reused when the
PoE budget also needs health values. No SFP sensor, historical value, or
synthetic reading is substituted. See
[ADR 0017](adr/0017-report-observed-device-temperature.md).

## Client and neighbor observations

The explicit topology poll reads fixed projections of IPv4 DHCP leases, ARP,
and the existing neighbor summary in one bounded API-SSL session. Each source
indicates whether its read was available, independently of its row count.
The measured polling loop reads interface and system telemetry by default.

Each binding carries its source and observation time. DHCP observations are
limited to bound leases, prefer the active address and MAC pair, and retain a
reported last-seen age and expiry when available. A bound lease describes an
assignment. ARP preserves interface and VRF context, highlights stale
neighbors, and treats permanent or probing entries as unconfirmed.
The ARP projection supplies no last-seen age. The mapper retains distinct IPs
and VRFs in each explicitly mapped interface scope. A DHCP lease can corroborate
one current, unambiguous ARP binding with the same MAC and IP. Lease-only,
expired, or ambiguous assignments remain unscoped. The mapper labels scoped
ARP conflicts and evaluates freshness against a caller-supplied age limit.

The RouterOS neighbor summary supplies `discovered-by` from 7.7 onward. The
collector accepts rows with LLDP participation and reads the local interface,
peer MAC, discovery age, and discovery protocols. Only LLDP-only rows with a
reported age can establish fresh LLDP evidence. A mixed row's age covers the
most recent packet from any listed protocol. An empty successful read can
reflect an empty or disabled discovery table. [MikroTik Neighbor Discovery](https://help.mikrotik.com/docs/spaces/ROS/pages/24805517/Neighbor%20discovery)

Neighbor slots indicate exactly named configured interfaces. Multi-interface
rows stay unscoped, and competing observations for one MAC retain the row
scopes and carry an ambiguity flag. These scopes describe where discovery was
reported. They supply neither a remote port nor a physical adjacency. LLDP
rows lack VRF information in this projection and remain separate from
DHCP and ARP bindings.

The implementation uses the RouterOS 7.26 [DHCP lease
reference](https://manual.mikrotik.com/docs/cli-reference/ip/dhcp-server/lease/)
and [ARP reference](https://manual.mikrotik.com/docs/cli-reference/ip/arp/).
Go fixtures exercise the projected queries and mapper. The optional
wired-client mapper uses current bridge forwarding evidence and adds IPv4
only when an observation can be matched unambiguously. On mapped routed
LAN ports it requires a currently reachable neighbor in the connected
subnet. The collector does not retain client history. The controller's
own retention and rendering are separate. See
[ADR 0007](adr/0007-publish-wired-clients-from-bridge-hosts.md) and
[compatibility](COMPATIBILITY.md).

## Interface and port mapping

With explicit mapping, map RouterOS interface names to stable emulated
port slots with a WAN or LAN role. The physical port that provides link state may differ from
the logical interface that provides counters, for example with a VLAN, bridge,
or PPPoE connection. Choose an accounting source for each reported role.
Avoid summing a bridge with its member ports or counting a logical interface
and its underlying link in the same total. Validate duplicate slot assignments,
missing sources, RX/TX orientation, and controller port labels. Unmapped slots
carry no measured statistics.

An empty gateway map selects measured RB5009 automatic
discovery. It resolves one active main-table IPv4 default route with a unique
Ethernet underlay and one eligible LAN bridge, scoped explicitly by a
wired-client bridge selector when supplied. The route interface is the
WAN accounting source. The LAN bridge is the gateway-only aggregate source
or the companion's factory-slot membership scope, never both. Ambiguous or
unavailable discovery cannot start informs. During a run the mapping stays
fixed: loss or change of evidence withdraws dependent telemetry and resets
rate baselines until the same mapping is confirmed. Manual maps retain the
original semantics. See [ADR 0019](adr/0019-discover-rb5009-wan-lan.md).

The standalone physical-port diagnostic reads an Ethernet-specific identity
and link projection and joins it to the same standard interface counters
by current name. Its output stays local and independent of emulated port
slots and adoption state. See the [operator command](DEVELOPMENT.md#physical-port-inventory).

The inform mapper provides configured roles in `config_port_table`, per-slot
counters in `port_table`, and WAN observations in `if_table`, joined by the
interface name. The first two WAN entries use the reviewed `WAN` and `WAN2`
network groups. Rates require two valid polls. The `if_table` and `network_table`
rate fields report bytes per second. The lab controller reads `port_table`
`rx_rate` and `tx_rate` in bits per second for Port Manager. A single
configured LAN source can supply `br0` network statistics. Multiple LAN
sources remain per-port measurements. Missing and stale measurements are
left out of the outgoing payload. In measured mode,
adopted informs still carry device identity and the configured port layout
when measurements are unavailable. The `-synthetic` pilot uses separate
fixture measurements and leaves the collector idle.

Active, mapped physical LAN bridge ports can also supply transient STP
observations. The mapper sends only the current reported state; it does
not present a UniFi capability for controlling STP. See
[ADR 0016](adr/0016-report-observed-stp.md).

An identified RB5009's Flex companion can report a currently confirmed
Loop Protect shutdown on a mapped, bridged physical port. This is independent
of STP and does not advertise recovery controls. See
[ADR 0018](adr/0018-report-observed-loop-protection.md).

## UniFi adapter and identity

Use a separate emulated identity for the gateway and optional Flex companion;
bind their adopted state to the same configured lab controller. Persist the MAC, serial, device model, and session
state needed to resume informing, including the adopted key and negotiated
mode. Store state atomically and allow one writer per state directory. Fail
safely on invalid or mismatched state and require an explicit operator action
to reset or move the identity. Use separate persistent mounts for the devices.
The automatic mapper can retain only virtual WAN layout proof alongside
adoption state; physical source names and telemetry stay in memory.

Keep controller response handling within the adapter. Apply supported protocol
state transitions locally and handle other actions as unsupported. Never
forward provisioning, network settings, firmware actions, or scripts to
RouterOS. The adapter owns capability reporting and includes only capabilities
it can honor in the lab. See the [upstream evaluation](adr/0002-evaluate-unifi-emu.md)
and [security design](SECURITY.md).
