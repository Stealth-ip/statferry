# ADR 0006 — Evaluate an eight-port UniFi layout

## Status

Opt-in experimental runtime implemented. MU-20 remains open pending T11.

## Evidence

The physical layout to represent is one SFP WAN and seven distinct Ethernet
LAN members on one RouterOS device. The existing UXG-Fiber identity is the
baseline. Its profile has seven positions total.

The five current Independent Gateways reviewed have two (Lite), five (Max),
seven (Fiber), six (Enterprise), and four (Pro) port positions in the
`unifi-emu` snapshot pinned in [ADR 0002](0002-evaluate-unifi-emu.md). This
review found no current standalone gateway with the required capacity. Ubiquiti
directs operators of self-hosted UniFi Network to the UXG series because Cloud
Gateways run their own Network application. See the
[Independent Gateway catalog](https://store.ui.com/us/en/category/accessories-advanced-hosting),
[Gateway Fiber specifications](https://techspecs.ui.com/unifi/cloud-gateways/uxg-fiber),
[self-hosting documentation](https://help.ui.com/hc/en-us/articles/34210126298775-Self-Hosting-UniFi),
and [pinned model profiles](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/model_profiles.json).

The same snapshot has a profile for the legacy USG-XG-8. Its hardware has
eight SFP+ positions and one RJ45 position. Adoption on the target Network
build and representation of seven Ethernet LAN measurements remain
unverified. See the [USG-XG-8 quick-start guide](https://dl.ui.com/qsg/USG-XG-8/USG-XG-8_EN.html)
and [legacy product list](https://help.ui.com/hc/en-us/articles/1500001268521-Ubiquiti-s-Vintage-and-Legacy-Products).

## Candidate

Keep the existing UXG-Fiber and evaluate an opt-in Lite 8 PoE companion
(`USL8LP`) in the same site. The switch profile has eight Ethernet positions.
Reserve one for any controller-required uplink role, leaving seven positions
for the observed LAN ports. Any reserved position stays unmeasured and
unassociated with a physical interface. The switch profile and upstream
payload tests justify the layout trial below. See the
[Lite 8 PoE specifications](https://techspecs.ui.com/unifi/switching/usw-lite-8-poe?s=us)
and [pinned switch payload tests](https://github.com/jamesbraid/unifi-emu/blob/aba02353ca21efb9bbd94933882db9654a4047fe/inform/payload_test.go).

One StatFerry process collects one read-only RouterOS snapshot per poll
and publishes two separately adopted records with independent inform sessions
and identity volumes. Preserve the gateway identity and its stored adoption
state. The gateway owns the SFP WAN observation and the routed WAN totals.
Each Ethernet LAN measurement appears once on the switch. Keep any logical
bridge measurements separate from the physical rows and exclude them from
aggregates that already count the bridge's member traffic. Publish only
observed link state and counters. The companion record conveys no LLDP
neighbor, physical uplink, or topology edge between the records.

The runtime uses existing RouterOS projections. Operators map current
physical LAN interface names to positions 2–8. The configuration requires
WAN-only gateway mappings and rejects a source assigned more than once
across the devices. The companion uses its own state directory and sends
to the gateway's existing bound inform URL. Gateway-only deployments can
upgrade with their current configuration and persisted identity.

The runtime keeps the switch model, reserved position, and local
`ethernet_table` entry from the synthetic trial. It omits the trial's
simulated management `if_table` and top-level `uplink`, link speed, duplex,
and PoE state. The reserved model position carries no link measurement,
and LAN counters and rates come from the shared snapshot. The measured pilot
below verified adoption and port display with this payload. Local fixtures
exercise both separate sessions, continued gateway inform after a companion
HTTP error, the shared poll, and measurement omission.

## Controlled experiment

1. Use a disposable site on an isolated UniFi OS Server. Start with the
   previous lab versions (UniFi OS Server 5.1.42 and Network 10.5.67 build
   35187) and record the actual versions tested. Save the baseline gateway
   configuration and preserve its identity volume. Adopt the companion with a
   separate synthetic identity and fresh volume. Production sites and the
   existing pilot are outside this experiment.
2. Feed eight distinct synthetic measurements through a single polling
   cycle. In Port Manager, verify that the two devices appear in the same
   site and display one SFP WAN and seven independently mapped Ethernet LAN
   entries. Vary RX and TX on one interface at a time and make one sample
   unavailable to check mapping and stale-data handling. Verify the
   accounting boundary using the controller's displayed totals and verify
   that Topology shows no fabricated link.
3. Restart and verify that both adoptions persist. Disable the companion
   and simulate a companion inform failure to check that gateway publication
   and adoption survive. Confirm that controller replies are confined to
   the corresponding inform session and the RouterOS query allowlist is
   unchanged.
4. To pass [T11](../IMPLEMENTATION_PLAN.md#test-matrix), repeat the
   selective traffic and physical link checks with a designated spare RB5009
   and record its model, RouterOS version, and SFP configuration. CHR and
   fixtures can exercise collection and mapping ahead of this step. T11
   requires the spare hardware and the isolated site.

If the controller hides or merges rows, requires a fabricated uplink or
neighbor, double-counts traffic or leaves accounting unverified, or loses
the baseline gateway during rollback, reject this layout for the tested
build. Roll back by disabling the companion, restoring the previous gateway
artifact and configuration with its existing identity volume, and verifying
the previous view. Remove the experimental companion record through the
normal controller UI within the disposable site. Record both the result and
the rollback outcome before deciding whether to proceed.

## Synthetic controller result on 2026-12-03

A temporary Go `USL8LP` probe used the pinned `unifi-emu` wire package and
model fixture on isolated UniFi OS Server 5.1.42 with Network 10.5.67 (build
35187). The pinned switch tests for the local management interface and uplink
field passed. The switch advanced from Pending to Online in the test site
alongside the retained adopted UXG-Fiber, which was offline during the run.

- The controller's device API returned seven distinct LAN rows with the
  exact synthetic RX and TX byte counters. The reserved management position
  appeared without counters.
- Increasing RX and TX for one position changed only its counters. Omitting
  the sample for another position removed its counters from the device API
  while the six available rows retained their expected counters.
- The switch record reported no LLDP entries, parent reference, or resolved
  uplink peer. The probe stopped before the temporary record was removed.
  The remaining UXG-Fiber kept its original record identity and adoption.

### Native UI follow-up

On the same controller versions, Port Manager displayed all eight numbered
positions on the temporary Lite 8 PoE. Each of positions 2–8 showed distinct,
positive values in the Tx Sum, Rx Sum, Tx Rate, and Rx Rate columns. Reserved
position 1 displayed `0 B` and `0 bps`. The table stayed unchanged during
short observations after a selective rate increase and an unavailable
sample. Live refresh and its rendering of unavailable data remain open.

In the native Topology view, both device labels appeared while the synthetic
switch was Online and the existing UXG-Fiber was offline. The graph showed
no edge between them. The device API also reported no LLDP entries, parent,
or resolved uplink peer for the switch. The temporary records were removed
and the original UXG-Fiber remained adopted.

### Disposable-site preflight

The same controller exposed one site to the lab account. The native site
switcher stayed closed when activated and exposed no site-creation action.
The read-only preflight could not confirm the state of the controller-wide
Multi-Site Management setting. The original gateway remained adopted and
offline, and site and device records stayed unchanged.
[Ubiquiti site migration guide](https://help.ui.com/hc/en-us/articles/360008976393-Backups-and-Migration-in-UniFi).

### Disposable-site API follow-up

On the same controller versions, two bounded trials each created an empty
disposable site through the local API. In both runs the returned ID and name
matched the new entry in the site listing. Exact-ID removal restored the
original site listing. The adopted offline UXG-Fiber and the original site's
settings matched the baseline. Browser automation ended with a local error
before native access to the new site was verified.
[UniFi API client site commands](https://github.com/Art-of-WiFi/UniFi-API-client/blob/main/src/Client.php#L1817-L1841).

The second trial advertised one temporary Lite 8 PoE. Both site listings
showed the Pending device. A read-only inventory check resolved its owner to
the controller's global discovery bucket. It found no persisted switch
record and no device assigned to the disposable site. The probe stopped
before adoption, and the discovery entry expired after cleanup. The fresh
gateway probe never started.

## Measured companion pilot on 2026-12-03

The `linux/arm64` image from StatFerry commit `7cb1cf5` ran on local Docker
Desktop with Engine 29.9.3 and the isolated UniFi OS Server 5.1.42 and
Network 10.5.67 (build 35187) test site. The fixed read-only API-SSL
inventory on an RB5009 identified an active SFP WAN and seven active Ethernet
LAN interfaces with counters. The inventory did not record the RouterOS
version. The mapping omitted the logical LAN bridge.

- The existing UXG-Fiber kept its controller record and adoption and
  reported one measured WAN row on slot 5. The Lite 8 PoE adopted with a
  separate persisted identity and reported seven measured rows on slots
  2–8. Both were Online at the same time. Companion slot 1 carried no
  measured counters.
- The device API reported RX and TX byte counters and rates for all eight
  sources. Every counter pair advanced across the observed samples.
  Native Port Manager showed eight `In Use` rows with positive rates.
  `All Ports` also included two disconnected port-1 model placeholders,
  one on each device.
- Native Topology showed both device labels without a connecting edge
  while the device API reported both Online. The switch record reported
  no LLDP neighbor or parent. The old container and configuration were
  retained for rollback.

The controlled spare-hardware trial still requires a disposable site and
fresh identities. Selective physical link and traffic changes, aggregate
accounting, restart persistence, and failure isolation remain open for T11.
