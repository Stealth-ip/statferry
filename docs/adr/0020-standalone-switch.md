# ADR 0020 — Standalone Flex representation

**Status** — Implemented; pending stable release and physical RB5009 acceptance.

## Motivation

On an isolated self-hosted UniFi OS Server with Network 11.1.61, a
synthetic AP reported increasing station byte counts. With a third-party
gateway, the controller derived live station rates. After adopting a
virtual UXG Fiber, a newly associated station on the same AP had increasing
byte totals but no rate fields. With only a Flex adopted, a new station's
controller-derived rates responded to a controlled change in byte-counter
slope (approximately 1/2 to 3/6 Mbit/s). Stopping a previously adopted UXG
did not restore those missing rate fields. This observation applies to the
tested controller version; it does not establish behavior on every release.

## Decision

An opt-in `mode: switch-only` selects a single independently adopted
USWED37 (Flex 2.5G 8 PoE). Default gateway and companion behavior is unchanged.
The state mount must contain a Flex identity or be empty. Physical factory
names determine the complete RB5009 port map (eight copper slots; SFP in
slot 10; the other combo position has no traffic). Unique supported default
route underlay selects the physical uplink, without a logical peer or
gateway counters. A mapping change or incomplete discovery withdraws port
evidence rather than silently rebinding sources. Optical sensor evidence
comes from the physical SFP, not inferred from a logical WAN. Optional
wired-client, PoE, LLDP, STP and temperature observations use the existing
read-only collector policies.

No RouterOS configuration, controller changes, per-client throughput
invention, persistent traffic history or controller patches are part of this
mode. Native Wi-Fi client statistics stay the AP/controller's responsibility.
A controller with an existing adopted virtual gateway can still suppress
rates; the operator must plan migration explicitly. A Flex identity can be
preserved via its existing protected state mount; UXG identity state is
never converted automatically.

## Validation

Loopback TLS RouterOS and encrypted inform tests check nine mapped physical
counters, renamed ports, SFP link/optics, role selection, absence of gateway
fields, one identity, and withdrawal on mapping loss. In the same isolated Network 11.1.61 controller, the candidate Flex retained
its adopted identity, showed one in-use SFP in Port Manager, and stored
all nine physical-port counter rows (slot 10 carried simulated speed,
RX/TX optical power, vendor and temperature; slot 9 had no counters).
A fresh AP station again changed from approximately 1/2 to 3/6 Mbit/s.
Real-controller experiments use synthetic AP/port data only. The physical RB5009-specific
observations must be verified separately before claiming hardware support.
