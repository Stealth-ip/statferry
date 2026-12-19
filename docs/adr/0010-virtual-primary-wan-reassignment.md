# Allow virtual primary WAN reassignment

## Context

Network 11.1.61 accepts a primary WAN reassignment in Internet Settings for
an eligible adopted gateway. It stores the assignment as a device override.
The gateway receives a new configuration version and a JSON `system_cfg`
with UDAPI interfaces. The captured primary Ethernet interface carried a
virtual name in `identification.id` and an enabled `WAN` role in `status`.

## Decision

Offer virtual reassignment on an adopted GCM session when a fresh poll
confirms that the single configured WAN source is an active physical SFP
link and the Gateway Fiber SFP WAN slot is available. Reuse the physical
WAN discovery that supplies the port's media and optics. Accept the primary
Ethernet assignment only through Network provisioning. Retain the saved
assignment across missing observations and restarts, suspending changes
until the discovery conditions are met again. Accept the legacy YAML key
for compatibility and ignore its value. Reject ambiguous, unsupported or conflicting assignments before
acknowledging the version. Store the virtual slot and version in the same
atomic session update. The operator-configured RouterOS accounting source,
WAN probe scope and logical Flex uplink continue to define telemetry.

Publish Ethernet names in the gateway port tables when offering or reporting
a virtual WAN assignment.
Network 11 uses these names when serializing the Internet Settings form and
rejects a role label such as `lan` as an interface name.

A gateway with a companion publishes one virtual Ethernet LAN row without
traffic measurements so that Network can serialize the form.
