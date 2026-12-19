# Architecture

StatFerry will run as a single Docker container outside the router. It bundles
the collectors, telemetry normalization, mappers, and the UXG-Fiber inform
adapter. In the MVP, the RouterOS collector polls the router over the binary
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

The container keeps adoption state on a mounted volume. Each deployment requires
one bridge container and uses the existing RouterOS device and UniFi Network
controller. The bridge requires no separate database.

After the MVP, collectors for DHCP, ARP, and neighbor observations and the
client and topology mappers will run in the same container. The SNMP diagnostic
and optional IPFIX receiver use the same binary. IPFIX remains disabled until
configured and relies on an operator-configured RouterOS exporter.

## RouterOS collector and telemetry

The collector reuses one authenticated API-SSL connection verified against the
configured CA and endpoint identity. Polls run serially. A transport or protocol
failure discards the connection so the next poll can reconnect. Each poll reads
CPU load, total and free memory, and uptime through
`/system/resource/print`. It reads interface names, link state, and byte
counters through `/interface/print` with `=stats=`. See the
[validated CHR projections](COMPATIBILITY.md#routeros-collector-pilot).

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
Go fixtures exercise the projected queries and mapper. The fixed LLDP
projection and slot mapping were also verified on
[RouterOS CHR 7.24.7](COMPATIBILITY.md#lldp-neighbor-observations).

The code keeps the DHCP, ARP, and LLDP observations in memory and outside
controller informs. The published UniFi Network 10.5.67 client API reads records the controller
already knows. The pinned emulator describes access point stations, a
gateway bridge lease count, and topology evidence from a switch on Network
10.6.106. A synthetic Lite 8 PoE test on Network 10.5.67 returned an LLDP
parent in the device API when reciprocal LLDP rows and the child's local
uplink fields were present. The derived parent survived the short
clearance check after both LLDP arrays emptied. Publication stays disabled
pending native rendering and relationship removal checks. A separate
synthetic Lite 8 PoE test placed and moved one active wired client using
`port_table[].mac_table`. A timed follow-up showed the client association
staying visible in the active-client API for about five minutes after
explicit clearing, with its last-seen time frozen while the switch stayed
Online. Native rendering and the UXG-Fiber payload remain unverified. Keep
any control captures private.
[Companion LLDP observations](COMPATIBILITY.md#unifi-companion-lldp-informs),
[companion wired-client observations](COMPATIBILITY.md#unifi-companion-wired-client-informs),
[UniFi client API](https://developer.ui.com/network/v10.5.67/getconnectedclientoverviewpage),
[pinned emulator protocol](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/docs/PROTOCOL.md),
[switch fixture](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/inform/payload_test.go#L180-L185)

The optional wired-client path adds the fixed Ethernet inventory and bridge
host projections at the end of the same API-SSL poll. It scopes observed
dynamic MAC addresses to one bridge and publishes them only on mapped, up
Lite 8 PoE LAN ports. The companion sends empty arrays when client evidence
is missing or stale. Traffic statistics continue after an optional read
failure. See [ADR 0007](adr/0007-publish-wired-clients-from-bridge-hosts.md).

## Interface and port mapping

Map RouterOS interface names to stable emulated port slots with an explicit
WAN or LAN role. The physical port that provides link state may differ from
the logical interface that provides counters, for example with a VLAN, bridge,
or PPPoE connection. Choose an accounting source for each reported role.
Avoid summing a bridge with its member ports or counting a logical interface
and its underlying link in the same total. Validate duplicate slot assignments,
missing sources, RX/TX orientation, and controller port labels. Unmapped slots
carry no measured statistics.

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

## UniFi adapter and identity

Use one synthetic identity per deployment and bind adopted state to the
configured lab controller. Persist the MAC, serial, device model, and session
state needed to resume informing, including the adopted key and negotiated
mode. Store state atomically and allow one writer per state directory. Fail
safely on invalid or mismatched state and require an explicit operator action
to reset or move the identity. Use a persistent container mount.

Keep controller response handling within the adapter. Apply supported protocol
state transitions locally and handle other actions as unsupported. Never
forward provisioning, network settings, firmware actions, or scripts to
RouterOS. The adapter owns capability reporting and includes only capabilities
it can honor in the lab. See the [upstream evaluation](adr/0002-evaluate-unifi-emu.md)
and [security design](SECURITY.md).
