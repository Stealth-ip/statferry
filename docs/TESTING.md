# Testing

## Offline checks

Run the checks in the [development guide](DEVELOPMENT.md), including tests
with the race detector. Keep synthetic RouterOS and loopback controller
fixtures separate from lab and production credentials. See the
[sanitized RB5009 samples](RB5009_SAMPLES.md) for fixture conventions.
Build both Linux architectures; a cross-build is not a runtime test.
For Compose, verify the default and `check` profile configurations
(`docker compose config --quiet` and
`docker compose --profile check config --quiet`), and run the isolated
offline `check` service with dummy local configuration, file secrets and
the required state volumes (two for legacy or one for compact). Test the actual image UID, mount permissions and
state retention separately. The published examples pin v0.2.0; a local
source build uses the [separate override](COMPOSE.md#source-build-alternative).

## Isolated lab acceptance

Use the [isolated setup](LAB_SETUP.md). For every run, record the source
revision or image digest, CPU architecture, router model, RouterOS version,
controller versions and whether the observation came from a fixture, a
device record or a visible UI.

1. Validate the configuration and mounts with the offline CLI check. Run
   on the lab network with a verified RouterOS CA and a restricted account.
2. Adopt the pending gateway in an empty test site. Confirm that it becomes
   Online and that the mapped WAN and LAN values agree with separate RouterOS
   reads under known lab traffic. Check each direction independently.
3. Restart and replace the container with the same configuration, inform URL
   and state volume. Confirm an advancing heartbeat on the same device record.
   Check recovery from a router or controller interruption separately.
4. When testing the Flex companion, confirm its separate identity and state
   volume, factory-name mapping after a port rename, and the absence of
   duplicate slots. Check a known powered and unpowered port, and at least
   one expected wired client. Do not treat stale ARP or a lease as proof
   of live routed activity.
5. Check SFP readings, WAN SLA and ISP presentation separately. Compare values
   with RouterOS. Report name and logo separately; check autodetection without
   a manual override. Never manufacture a speed, optical reading or online
   state when evidence is absent.
6. Verify upgrade and rollback with a protected lab backup. Retain the
   previous image and configuration and only reuse state when compatible.

Historical chart data is a separate test from live Throughput. Do not
claim historical WAN coverage unless time-aligned chart buckets agree with
independent router counters.

## Automatic RB5009 mapping

Use the new automatic configuration on an isolated RB5009 before claiming
hardware validation. Verify startup from a fresh identity, restart with
the same identity and saved virtual WAN slot, gateway-only bridge counters,
and the optional companion's factory-numbered port map. With clients
explicitly enabled, verify the discovered bridge is the intended source.

Fixture cases must include route loss/recovery, multiple active defaults,
multiple bridges, a bridged WAN underlay, logical parent chains, malformed
rows, and conflicting overrides. Confirm a changed mapping withdraws
measurements without silently switching WAN or retaining client state.
Do not change an active production route or induce a network loop to test
these cases. A legacy adopted identity lacking layout evidence should
reject conversion to auto mode without any inform exchange.

## STP, temperature and observed loop faults

Use fixtures to exercise current, negative and stale evidence. A synthetic
controller inform can verify the visible Port Manager discarding warning,
Flex device temperature and Loop Protect System Log event. Keep UI checks
separate from physical RouterOS collector evidence. A down link or an
enabled Loop Protect setting is not a shutdown; do not deliberately create
a loop or disable connectivity on a running network. Loop Protect's current
scope is eight mapped RB5009 Flex LAN slots.

## Optional collector tests

For SNMP comparison, LLDP and IPFIX, first establish the relevant source
and permissions on the isolated lab. Preserve the existing forwarding
configuration, use the same test traffic, and note any FastTrack/offload
gaps. Do not export raw records, captures or client identifiers. See
[development diagnostics](DEVELOPMENT.md) and [security design](SECURITY.md).

## Recording evidence

Keep raw evidence outside Git. Put only sanitized, durable outcomes in
[compatibility](COMPATIBILITY.md) or the release record. Distinguish
verified, partial and untested results. No lab result changes production.
