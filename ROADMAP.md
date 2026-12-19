# Roadmap

See the [implementation plan](docs/IMPLEMENTATION_PLAN.md) for subtasks,
dependencies, test gates, and release milestones.

## 1. UXG-Fiber adoption and persistent identity

- Evaluate the pinned emulator revision and confirm the smallest reusable API
  surface. See the [emulator ADR](docs/adr/0002-evaluate-unifi-emu.md).
- Adopt one emulated UXG-Fiber through the UniFi Network UI in a separate lab
  site on a dedicated non-production controller. Verify that the intended site
  can host a gateway before testing.
- Persist a locally administered unicast MAC, synthetic serial, and the
  controller-bound session state across restarts and container recreation.
  Verify that the controller reconnects to the same record without readoption.
- Restrict controller commands to the emulator. Verify that provisioning,
  restart, upgrade, and reset requests cannot trigger RouterOS actions.

## 2. Read-only RouterOS telemetry and MVP exit criteria

- Use a MikroTik CHR VM running RouterOS 7 as the integration and release
  test router. Validate the exact API-SSL query and field set with a
  restricted lab account.
- Map one WAN and at least one LAN accounting interface to explicit UniFi
  presentation slots. Verify RX/TX direction and counter deltas under known
  lab traffic. Validate CPU load, RAM, and uptime against RouterOS.
- Verify missing or stale inputs, counter resets, router reboot, controller
  outage, and recovery. Preserve the read-only boundary throughout.
- Verify the single-container deployment on Linux amd64 and arm64, with the
  RouterOS collector, mappers, and inform adapter all active against the same
  CHR lab baseline. Record the exact lab compatibility tuple and gaps before
  making a release claim.
- Treat adoption, reconnect, and visible real telemetry as separate
  acceptance checks. All three must pass on the documented lab tuple.
  The [MVP scope](docs/adr/0003-mvp-live-telemetry-scope.md) covers live
  WAN/LAN totals and rates, link state, and router health. Follow the
  [test plan](docs/TESTING.md) for the lab checks.

## 3. Clients, topology, and optional collectors

- Evaluate DHCP leases, ARP, and existing neighbor discovery data such as
  LLDP. Track each observation's source and age. Handle multiple IPs per
  client, stale neighbors, and ambiguous topology with incomplete data.
- Evaluate optional SNMP for interface metrics and RouterOS Traffic Flow/IPFIX
  for flow reporting. Package collectors and mappers added in this phase in
  the same container. Document coverage and privacy tradeoffs before enabling
  either optional source in a lab. FastTrack and hardware forwarding can leave
  gaps.
- Add Gitea CI for repeatable tests and Docker builds. Evaluate GitHub CI and
  image publication if the project is approved for public release.

## 4. Physical ports and UniFi visibility

- Inventory physical RouterOS ports through read-only API-SSL. Use the
  RB5009 layout with one SFP WAN and seven Ethernet LAN ports as the
  eight-port acceptance case. Verify a controller representation that shows
  each port's own counters and link state. Keep bridge totals separate from
  physical member counters.
- Publish client and neighbor relationships to the test site's UniFi
  topology after verifying the target model's inform fields. Keep ambiguous
  or stale observations from creating visible links.
- Verify live Dashboard Throughput independently of the Port Manager rate
  columns. Verify historical WAN and per-port traffic charts against timed
  lab traffic and preserve gaps when observations are unavailable.

These are post-MVP features. Use CHR and fixtures for repeatable tests and
designated spare hardware for physical-port validation. The
[post-MVP subtasks](docs/IMPLEMENTATION_PLAN.md#post-mvp-subtasks) define the
controller and accounting checks.
