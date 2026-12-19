# StatFerry implementation plan

The MVP is one Go service in one Docker container for Linux amd64 and arm64.
On a designated MikroTik CHR VM running RouterOS 7, it collects real virtual
WAN/LAN interface counters, link state, CPU load, RAM, and uptime over API-SSL.
It derives live rates from successive counters and reports telemetry through
an emulated UXG-Fiber adopted into a separate test site on a
non-production controller. StatFerry v1 requires UniFi OS Server 6 or newer
and UniFi Network 11 or newer. A volume preserves the adopted identity and
session across container replacement. The router stays in charge
of forwarding and configuration.

Follow the [roadmap](../ROADMAP.md), [architecture](ARCHITECTURE.md),
[read-only ADR](adr/0001-read-only-routeros.md), and
[emulator ADR](adr/0002-evaluate-unifi-emu.md). Each backlog item is sized as a
reviewable change or a lab investigation. The IDs can be used as issue titles.

## Implementation backlog

| ID | Subtask | Depends on | Done when |
| --- | --- | --- | --- |
| MU-01 | Prepare the isolated CHR lab | — | Pin the RouterOS 7 CHR image and controller build. Set up isolated virtual WAN/LAN segments, traffic endpoints, and a restricted API-SSL management path. Record the CHR license tier and virtual NIC type, create a reset snapshot, and verify test-site gateway eligibility. Designate a local, Git-ignored evidence location. |
| MU-02 | Evaluate upstream packet, session, and model reuse | — | Choose the smallest viable integration at a pinned revision. Record how telemetry is injected, replies are constrained, and sessions are restored. Verify notices, dependency licenses, and model data provenance before incorporating third-party material. |
| MU-03 | Bootstrap the Go service and configuration | MU-02 | Pin the Go toolchain and selected dependencies. Validate RouterOS and inform destinations, source mappings, poll limits, secret-file paths, and state directory on startup. Define a synthetic sample type for tests. Wire cancellation and redacted health/error logging. |
| MU-04 | Implement the persistent identity store | MU-03 | Persist a locally administered unicast MAC, synthetic serial, model, controller binding, and session data. Use a versioned record, a single writer, and atomic commits. Invalid, mismatched, or unreadable state stops startup with a recoverable error. |
| MU-05 | Implement inform and controller reply handling | MU-03, MU-04 | Inform with synthetic samples and support manual adoption. Validate the response and destination before applying or persisting changes. Reject unapproved endpoint changes and reset requests while preserving the last valid adopted state. Keep controller actions local and advertise only capabilities the adapter can honor. |
| MU-06 | Validate adoption and same-record reconnect | MU-01, MU-05, MU-11 | Adopt into the lab site, sustain heartbeats, restart the process, and recreate the container with its existing volume. The same controller record reconnects without readoption. Record the minimal provisioning exchange and any controller-specific limitations. |
| MU-07 | Implement the read-only RouterOS collector | MU-01, MU-03 | Use verified TLS, typed allowlisted command/argument combinations, and field projections confirmed on the lab build. Read interface counters, link state, CPU, memory, and uptime. Handle deadlines, cancellation, backoff, and partial or missing records. |
| MU-08 | Normalize observations and manage freshness | MU-03 | Preserve unsigned byte counters, timestamp samples, and normalize units. Compute rates only with a valid baseline. Clear that baseline on reboot, counter decrease, or source changes. Expose missing and stale values explicitly. |
| MU-09 | Map RouterOS telemetry to the UXG-Fiber payload | MU-05, MU-08 | Validate unique configured slots and source interfaces. Derive uplink and port relationships from explicit roles. Map health and WAN/LAN counters into the controller-facing payload. Preserve measured fields when processing provisioning replies. |
| MU-10 | Connect the collector, mapper, and inform loop | MU-06, MU-07, MU-09 | Run them in one process and keep informing while RouterOS is unavailable. Verify authentic samples, freshness, and recovery end to end. Controller replies have no access to RouterOS command execution. |
| MU-11 | Package the single container | MU-03 | Build a non-root image for Linux amd64 and arm64. Mount configuration and secrets read-only and adoption state read-write. Validate shutdown, restarts, and the image startup path. The image contains the service and all enabled components. |
| MU-12 | Add Gitea CI | MU-03, MU-11 | Run formatting, vet, unit and race tests, and both image builds on relevant changes. Use synthetic fixtures for routine CI. Keep live lab tests and lab credentials outside those jobs. |
| MU-13 | Run release-candidate acceptance | MU-10, MU-11, MU-12 | Verify the accepted live telemetry scope against the same CHR lab baseline for both bridge image architectures. Record deferred presentation checks separately. |
| MU-14 | Prepare and verify release artifacts | MU-13 | Verify artifact digests, license notices, lab setup instructions, and upgrade/rollback behavior. Tag and publish only when separately authorized. |

Start MU-01 and MU-02 together. After MU-03, the emulator and state work,
RouterOS collection, normalization, and packaging can proceed independently
until their listed dependencies converge. Pass MU-06 before integrating live
telemetry. A controller that can adopt the device but cannot display mapped
WAN/LAN counters or router health does not meet the MVP release gate. Record
the failing feature and revisit the payload or supported lab tuple.

### Design decisions to verify early

- **Port roles and measured fields (MU-09).** The reviewed upstream catalog
  flags UXG-Fiber slot 1 as its uplink even though it labels that slot LAN.
  Its gateway tables use that flag to select entries. Validate the mapping
  from RouterOS source to emulated name, slot, and controller UI before relying
  on it. Keep measured RX/TX, health, and configured mappings authoritative
  when a provisioning reply includes port data. Verify the uplink label and
  both directions of the counters in the UI.
- **Session and controller boundary (MU-04, MU-05).** The upstream session
  can change the inform destination, adopted key, and reset state before
  returning effects. Validate allowed transitions and destinations before
  mutation. Persist accepted identity and key changes consistently so a crash
  leaves a known recovery path. Keep reset and controller moves explicit and
  document how an operator recovers from a rejected or interrupted transition.
- **Private test material (MU-01, MU-14).** Keep configuration snapshots,
  state backups, and captures in an ignored local evidence location. Check
  that shared artifacts contain synthetic identifiers, add the verified
  upstream notices, and document an approved private reporting route before
  public release.

## Test matrix

Run the offline suite on every relevant change once the Go module exists.
Run lab tests against the designated test site and CHR VM using the procedures
in [Testing](TESTING.md). Each release candidate gets a fresh evidence record.

| Test | Level and owner | Pass criteria |
| --- | --- | --- |
| T01 Configuration and permissions | Unit and container, MU-03/MU-11 | Invalid trust or destination settings, duplicate mappings, absent secret files, and unusable state directories produce clear errors. The non-root image uses the intended mounts. Logs omit secrets and private data. |
| T02 Adopt and reconnect | Fake controller and lab, MU-05/MU-06 | One synthetic gateway is seen pending, is manually adopted in the target site, stays connected, and resumes the same adopted record after process restart and container replacement. |
| T03 Persist and reject | Fault injection, MU-04/MU-05 | A partial write, second writer, corrupt record, or wrong controller cannot silently create a new identity. An unapproved endpoint or reset reply leaves the live and persisted endpoint, key, and adopted state intact. |
| T04 Enforce read-only access | Fake RouterOS API and lab, MU-05/MU-07 | Trace shows only the expected typed API commands and arguments. Bad certificates and credentials fail closed. Representative controller provisioning, reboot, upgrade, and reset replies produce no RouterOS writes. Operator-reviewed lab configuration snapshots agree. |
| T05 Normalize and map | Unit and fake controller, MU-08/MU-09 | Known fixture values produce the expected units, port indices, roles, RX/TX, and rate deltas. Counter decreases, device reboot, changed sources, and missing samples invalidate the right baseline. Provisioning preserves mapped measured fields. |
| T06 Validate live measurements | CHR lab, MU-10/MU-13 | Generate bidirectional traffic through the CHR virtual WAN and LAN interfaces within the license rate limit. Compare CHR counters and resource readings with normalized values and visible controller metrics. Record collection and UI intervals and predeclare acceptable timing and rate tolerances. Verify no duplicate accounting at the chosen observation points. |
| T07 Outage and recovery | Integration and lab, MU-10/MU-13 | Interrupt the router and controller connections separately. Bound retries, preserve identity, resume informing, and represent stale samples without presenting replayed values as fresh. Reestablish a baseline after router reboot. |
| T08 Runtime on both architectures | Image and CHR lab, MU-11/MU-13 | Run the actual amd64 and arm64 release images on their respective Linux hosts against the same CHR baseline. Confirm startup, signal handling, live polling, inform, port and health display, and state recovery after container replacement. |
| T09 Release upgrade and rollback | Lab, MU-14 | Upgrade a running lab deployment and resume the same adopted record. Demonstrate rollback from a protected state backup if the state format changes. Verify image digests and review the contents of shared artifacts. |
| T10 Physical port inventory | API fixture and CHR, MU-19 | An operator sees separate physical interface rows, identifiers, link state, and RX/TX counters through the read-only diagnostic. Cover the eight-port layout in fixtures and confirm the RouterOS field projection on CHR. Physical coverage on designated spare hardware is a separate check in T11. |
| T11 Physical ports in UniFi | Designated spare hardware and isolated test site, MU-20 | Port Manager shows one SFP WAN and seven Ethernet LAN entries with distinct mappings. Selective lab traffic and link changes affect the expected entries. Aggregate traffic uses one accounting layer for the bridge and its members. Restart and migration preserve the documented adoption behavior, and rollback restores the previous view. |
| T12 Client and topology display | Fixtures and isolated test site, MU-21 | Clients and Topology display the expected synthetic wired client and verified neighbor relationship. LLDP-only peers remain separate from IP client bindings. Stale or ambiguous evidence yields no confirmed link. Observe the update after the peer is removed or the evidence expires. |
| T13 Live Dashboard Throughput | CHR and isolated test site, MU-22 | Known bidirectional WAN traffic produces visible, correctly oriented Dashboard Throughput rates within the declared sampling tolerance. Verify that missing or stale samples do not appear as fresh rates, and that Port Manager rates still agree with RouterOS. |
| T14 Historical traffic charts | CHR and isolated test site, MU-23 | `Internet Activity` and the supported per-port charts show positive RX/TX points in the correct active buckets and zero in verified idle buckets. Outages and counter resets leave gaps or restart the baseline. Compare chart buckets with independent deltas and check for duplicate accounting. |

Record the exact CHR build, license tier, hypervisor and virtual NIC type,
controller build and hosting mode, upstream emulator revision, bridge image
architecture and digest, observation points, and active forwarding mode.
Capture pass/fail per test. Record FastTrack settings and observed coverage.
Keep physical RB5009 port and offload validation separate from the CHR release
gate. Update the [compatibility matrix](COMPATIBILITY.md) using observed results.

## Release plan

Versions below are proposed tags. Internal lab artifacts can be identified by
commit SHA and digest until there is authorization to tag or publish them.

| Milestone | Scope | Exit gate |
| --- | --- | --- |
| `v0.1.0-alpha.1` — internal lab pilot | Synthetic telemetry, manual UXG-Fiber adoption, persistent identity, one container | MU-06 and the adoption, restart, and rejection tests T02–T03 pass on an explicitly recorded lab tuple. Label all sample telemetry as synthetic. |
| `v0.1.0-rc.1` — internal MVP candidate | Read-only API-SSL collection from CHR, live counters, rates and health, explicit WAN/LAN mapping, both container architectures | MU-13 meets T01–T08 for the [accepted MVP scope](adr/0003-mvp-live-telemetry-scope.md). The [candidate report](RELEASE_CANDIDATE.md) retains the partial results for the deferred WAN history checks. |
| `v0.1.0` — MVP release | Single multi-platform image and operator documentation for the verified lab scope | MU-14 and T09 pass for the release artifacts. Review licenses, notes, rollback, reporting route, and the intended publication destination before releasing. |
| Post-MVP releases | Physical ports, client visibility, topology, live Dashboard Throughput, historical traffic charts, and optional collectors | Apply T10–T14 to the features included in each release. Release each capability with fixtures, a verified lab case, and explicit coverage and privacy limits. Keep optional collectors disabled until configured. |

### Build, promotion, and rollback

1. Build the candidate from one source commit. Test and record the amd64 and
   arm64 image digests and their multi-platform manifest. Keep the same tested
   artifacts for promotion, or repeat applicable checks on rebuilt artifacts.
2. Prepare release notes with verified hardware and controller versions,
   measured features, known gaps, the image digest, configuration examples,
   and persistent-volume instructions. Include notices and instructions for
   reporting issues privately.
3. Use Gitea for development CI. Evaluate GitHub Actions and a public image
   registry when public distribution is authorized. Confirm the destination
   and visibility before tagging or publishing.
4. For rollback, stop the candidate and redeploy the previous known-good
   image by digest. Reuse the same state volume when versions are compatible.
   If state changed, restore the matching protected pre-upgrade backup before
   startup. Verify the existing gateway record and telemetry in the lab.

## Post-MVP subtasks

| ID | Subtask | Depends on | Done when |
| --- | --- | --- | --- |
| MU-15 | Collect DHCP leases and ARP observations | MU-10 | Observations carry source and age. Tests cover stale entries, multiple IPs, and absent leases. |
| MU-16 | Collect and map local topology evidence | MU-15 | DHCP, ARP, and LLDP retain provenance and freshness. The mapper handles partial and ambiguous data. The [CHR LLDP check](COMPATIBILITY.md#lldp-neighbor-observations) covers the collector and local mapping. MU-21 covers publication and visible relationships. |
| MU-17 | Evaluate optional SNMP polling | MU-10 | Compare mapped interface counters with the baseline API collector and record source precedence, coverage, and lab evidence. See the [SNMP decision](adr/0004-evaluate-snmp-interface-counters.md). |
| MU-18 | Evaluate optional RouterOS Traffic Flow/IPFIX | MU-10 | Run the receiver inside the same container using an operator-configured exporter. Measure attribution and gaps with the lab forwarding modes, document privacy limits, and keep the feature opt-in. See [ADR 0005](adr/0005-evaluate-ipfix-reception.md). |
| MU-19 | Inventory physical RouterOS ports | MU-07, MU-08 | A local operator diagnostic reads and reports physical interface identity, link state, and counters independently of the seven UXG display slots. It distinguishes missing observations and uses only fixed API-SSL projections. Pass T10. |
| MU-20 | Represent all eight mapped ports in UniFi | MU-19, MU-04, MU-09 | Verify a controller representation with capacity for one SFP WAN and seven Ethernet LAN ports using the experiment proposed in [ADR 0006](adr/0006-evaluate-eight-port-unifi-layout.md). Record the supported model or record layout and any adoption migration or rollback. Verify the accounting boundary between physical members and the logical bridge. Pass T11. |
| MU-21 | Publish verified clients and neighbor relationships | MU-16 | Verify the target model's inform fields and types against a designated lab control. Publish only relationships the source evidence supports and scope the UI claim to that model and controller version. Pass T12. |
| MU-22 | Populate live Dashboard Throughput | MU-10 | Verify the controller input consumed by the Dashboard widget and map real WAN rates to it. Preserve confirmed Port Manager behavior. Pass T13. |
| MU-23 | Populate historical WAN and per-port traffic charts | MU-09, MU-10 | Identify the aggregation inputs for the target controller, verify the supported charts under sustained traffic and recovery, and record coverage and retention for the tested build. Reverify the charts for any new port representation from MU-20. Pass T14. |
| MU-24 | Display negotiated port speed in UniFi Port Manager | MU-19, MU-20 | Read the negotiated link speed for each mapped physical RouterOS port using a verified read-only API-SSL projection. Verify the controller field and units, then check that Port Manager shows the expected speed on the corresponding port after link negotiation changes. Keep speed absent when the link is down or its speed is unknown or stale. Cover representative rates and unavailable values in fixtures, then confirm the display on an isolated test site. |
| MU-25 | Display per-port PoE in UniFi Port Manager | MU-19, MU-20 | Verify PoE support, actual power delivery, and reported watts on designated hardware. Preserve missing readings and confirm the UniFi mapping and a change in power delivery on the test site. The experimental `routeros.poe_inventory: true` option adds observations to `-inspect-ports` using the [RouterOS PoE-Out inventory and monitor](https://help.mikrotik.com/docs/spaces/ROS/pages/19136769/PoE-Out). |
