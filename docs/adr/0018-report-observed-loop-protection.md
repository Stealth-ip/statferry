# Report observed RouterOS Loop Protect shutdowns

## Decision

Observe `loop-protect-status` in the existing bounded Ethernet inventory read
for an identified RB5009 with a configured Flex companion. Report only
`disabled` (or the older spelling `disable`), the state where RouterOS has
received its own Loop Protect packet and automatically shut down the interface.
Configuration values such as `loop-protect=on`, a down link, a disabled port,
STP state, BPDU-related settings, and lifetime counters do not establish a
Loop Protect event. See the
[MikroTik Loop Protect manual](https://manual.mikrotik.com/docs/bridging-and-switching/user-guides/loop-protect/#how-it-behaves).

Require the same poll to confirm an administratively enabled, non-running
Ethernet port, a down link in interface telemetry, an unambiguous Flex slot and
physical identity, and unique enabled bridge membership. Only use the Flex
mapping with independently resolved WAN underlays. Reuse the bridge membership
read used for automatic mapping, or read it on demand when a fault candidate
exists. An unsupported extended Ethernet projection falls back to the existing
projection without a fault. A rejected or interrupted membership read omits
the fault without invalidating other observations.

Add only `error_disabled: true` and `error_disabled_reason: 1` to the
corresponding adopted Flex port's fresh inform. Do not claim recovery capability
or make configuration changes in UniFi or RouterOS. The next poll without
confirmed evidence or a stale snapshot omits those fields. Do not keep an event
counter or fault history.

## Evidence and limits

An isolated UniFi Network 11.1.61 test using a faithful synthetic down-port
inform for the USW Flex 2.5G 8 PoE model produced a **Network Loop Detected**
entry in System Log. This does not establish a Port Manager icon, Anomaly
Score integration, or output on other models/versions. UniFi can keep its
own event history. Actual hardware self-disable has not been exercised by
the project; the RouterOS API fields are covered by fixtures.
