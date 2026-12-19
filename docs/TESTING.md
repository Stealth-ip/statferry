# Test plan

See the [implementation test matrix](IMPLEMENTATION_PLAN.md#test-matrix) for
test ownership by subtask and the evidence required at each release gate.

## Offline tests

- Feed the collector synthetic API responses. Cover field parsing, missing
  properties, invalid units, authentication errors, timeouts, and reconnection.
  Assert the entire outgoing command and argument allowlist.
- Verify normalization, RX/TX orientation, counter deltas, resets, stale
  values, invalid mappings, and distinct logical and physical interfaces.
- Drive a fake inform endpoint through adoption, provisioning, disconnect, and
  reconnect. Check payload shape and capability flags, endpoint restrictions,
  and that controller actions cannot issue RouterOS requests.
- Reopen persisted state after process or container restart. Exercise partial
  writes, corrupt state, duplicate writers, and controller mismatch. Check that
  failure paths do not silently allocate a replacement identity.
- Verify logs and artifacts with synthetic secrets and identifiers to confirm
  redaction.
- Use [sanitized RB5009 snapshots](RB5009_SAMPLES.md) for offline checks of
  physical RouterOS telemetry.
- Verify the optional SNMP comparison's fixed IF-MIB GET list, 64-bit
  counter types, authentication level, index-to-name matching, deadlines,
  and ambiguous or unavailable API observations.
- Verify the optional IPFIX listener's literal configuration, template scope
  and expiry, unknown formats, bounded cache, and atomic rejection of invalid
  messages. Use synthetic data and compare slot-pair aggregates only.

## CHR lab setup

Follow the [lab runbook](LAB_SETUP.md) for network layout and readiness
checks. Record the versions selected for the v1 run.

Use a dedicated MikroTik CHR VM running RouterOS 7 and a non-production
controller running UniFi OS Server 6 or newer and UniFi Network 11 or newer. Proxmox VE is the planned CHR host. Create a separate
test site on the controller and confirm that it can accept a gateway. See the
[MikroTik CHR installation guide](https://manual.mikrotik.com/docs/getting-started/installation-and-upgrade/install/chr-installation/).

- Attach CHR to isolated virtual WAN and LAN segments and provide a restricted
  management path for API-SSL. Put one traffic endpoint on each segment so test
  traffic traverses CHR. Record the interface names, roles, and virtual NIC type.
- Prepare a restricted lab API-SSL account and synthetic emulator identity.
  Retain a clean VM snapshot for repeatable runs. Use a local, Git-ignored
  location for private evidence and use manual controller administration for
  adoption and cleanup.
- Record the CHR license tier and keep test traffic within its interface rate
  limits. See the [MikroTik CHR licensing guide](https://manual.mikrotik.com/docs/getting-started/routeros-licensing/chr/chr-licensing/).
- Run the amd64 and arm64 StatFerry images on their respective Linux hosts
  against the same CHR baseline. Keep the live lab suite opt-in.

### Live LLDP observation

Enable discovery only on the designated lab interface and use an isolated
Layer 2 endpoint with a synthetic MAC to advertise LLDP. Check the
RouterOS console summary independently of the fixed API-SSL projection.
Compare a successful empty read, a fresh observation on the configured
slot, and an aged observation after advertisements stop. Use a declared
freshness budget and record differences in sampling time. Check that the
LLDP-only peer remains separate from DHCP and ARP client evidence. If the
Linux lab bridge needs a temporary LLDP forwarding change, retain its
original setting and restore it with the CHR discovery settings. See
[MU-16 results](COMPATIBILITY.md#lldp-neighbor-observations).

### UXG–USW relationship in Topology (T12)

Use a designated isolated site with an adopted test UXG-Fiber and Lite 8 PoE.
Record the controller build, both test identities, and the expected parent and
child slots from the fixture. Start with both devices Online and record the
baseline in Topology and Port Manager.

The default profile publishes no logical edge. The isolated fixture can set
`companion.logical_uplink.gateway_mac` and
`companion.logical_uplink.companion_mac` to the two exact adopted identities
in canonical lowercase MAC format. This selects a logical link between port 1
on each device and requires gateway port 1 to be free of WAN mappings. Keep
the option disabled on the active profile while controller withdrawal is
unverified. Removing the option stops publication, but earlier experiments
showed that the controller can retain the derived parent.

Compare the selected slots to the outgoing inform. The
[UXG–USW baseline](COMPATIBILITY.md#uxgusw-port-identity-baseline) found UXG
port 1 in the controller inventory, while the measured companion profile
published only UXG WAN port 5. Confirm the UXG-side local LAN interface
and the child's local uplink row on the isolated pair before the staged
replay.

1. Replay the evidence stages from the
   [companion LLDP experiment](COMPATIBILITY.md#unifi-companion-lldp-informs).
   Keep reciprocal observations and the child's local uplink hint as separate
   stages. The published experiment used two switches, so its resolved API
   parent is a control observation for this test.
2. At each stage, record whether Topology shows the expected edge and whether
   the Port Manager Connection column shows the expected peer on the mapped
   port. Capture the read-only device API result separately.
3. Withdraw the observations while both test devices continue informing.
   Record elapsed time until each surface clears the relationship. If it
   persists throughout the observation window, record the duration and
   leave relationship removal open.

### Trace negotiated port speed on the test site

Use `statferry -config FILE -trace-port-speed` for a short measured
test-site run with the appropriate local state. Run only one collector
for each adopted test identity. The flag is off by default.
The trace stops after two minutes or 24 attempted informs per device,
whichever comes first. The collector continues normal operation when
the trace ends.

Match the JSON log time and slot with an independent read-only RouterOS
Ethernet monitor observation and the test controller's device record.
The log reports source freshness and age, and whether the generated
`port_table` row contains `speed`, with its value in Mbps if present.
The log is emitted before sending the request and does not establish
controller acceptance. Use the recorded source age when aligning
independently sampled values.

### Verify WAN history on the v1 controller (T14)

Record the controller versions and confirm fresh device and WAN observations
through the authenticated test site. With certificate-verified TLS, read
`GET /proxy/network/v2/api/stats/source` and record the returned value
or HTTP error. If the engine reports `MODERN`, consult the controller's
supported schemas and compare the available WAN time series for the same
interval as the independent counter reads. The
[UniFi API client](https://github.com/Art-of-WiFi/UniFi-API-client/blob/main/API_REFERENCE.md#statistics)
documents the schema and recent-series requests. Record `LEGACY` as a
controller result if returned. The release check has no older-report fallback.

A missing route, a successful empty series, null values and explicit zeros
are distinct outcomes. Check the actual Dashboard Throughput chart or its
verified export separately before using the bucket comparison below. Fresh
device counters or gateway health do not establish WAN history.

### Historical five-minute UniFi reports (Network 10.x)

The following procedure documents how the earlier observations were obtained.

Authenticate on the isolated controller over certificate-verified TLS and
confirm the test site's slug with the read-only site list after Network is
ready. Reuse that session's cookie and the CSRF header supplied by the
controller when required. Keep both private. On UniFi OS, make these
read-only report requests with the verified test site slug in place of
`SITE` and `Content-Type: application/json`.

| Method and path | JSON request attributes |
| --- | --- |
| `POST /proxy/network/api/s/SITE/stat/report/5minutes.site` | `["time","wan-rx_bytes","wan-tx_bytes"]` |
| `POST /proxy/network/api/s/SITE/stat/report/5minutes.gw` | `["time","cpu","mem"]` |

Send JSON with `attrs`, `start`, and `end`. Use the same UTC interval
for both requests, with integer Unix milliseconds for `start` and `end`.
The corresponding request bodies are documented in the
[UniFi API client](https://github.com/Art-of-WiFi/UniFi-API-client/blob/master/src/Client.php)
under `stat_5minutes_site` and `stat_5minutes_gateway`.

Require HTTP 200 with JSON, `meta.rc == "ok"`, and a `data` array before
interpreting the result. Record row count, timestamps, and separate
counts of missing, zero, and positive WAN fields. An empty report gives
no bucket values. A site row with zero WAN bytes is an explicit report
value. Gateway CPU and RAM rows establish gateway reporting activity,
while independent WAN deltas are needed to assess site WAN values.

On 2026-12-07 the isolated controller returned successful empty arrays
for both reports between 2026-12-06 15:40 and 2026-12-07 15:40 UTC.
No test traffic was generated for this check. This differs from the
[earlier traffic run](RELEASE_CANDIDATE.md#wan-next-hop-ab-results),
which returned site rows with zero WAN bytes and separately found no
dashboard points. The historical browser capture identifies the
`aggregated-dashboard` suffix but does not establish a standalone
request path or body. Capture the chart response or use a verified
export separately when browser access is available.

#### Active WAN window on the isolated controller

On 2026-12-07, a loopback RouterOS API-SSL fixture advanced the WAN
counters at 125,000 RX and 375,000 TX bytes/s over 16:05–16:10 UTC
and held them flat before and after. StatFerry at `c06c174` polled every
two seconds and sent measured informs every five seconds to the already
adopted lab UXG-Fiber. The isolated controller was the lab deployment
recorded as UniFi OS Server 5.1.42 with Network 10.5.67 (build 35187).
The device API stayed online with advancing `last_seen`, showed about
1/3 Mbit/s RX/TX on WAN slot 5 during the pulse, and showed zero
instantaneous rates with the final cumulative counters after the pulse.

Both report APIs started returning fresh rows on five-minute boundaries.
At 16:15:12 UTC the site report still had explicit zero RX/TX values for
the 16:05 and 16:10 labels, as well as the 16:00 and 16:15 labels. The
gateway report had CPU 1% and memory 50% for all four labels. The offline
normalizer produced 37,500,000 RX and 112,500,000 TX bytes for
[16:05, 16:10) from the fixture's exact boundary counters. Comparing
either adjacent site label as a candidate for that window failed in
both directions. The API alone did not establish the label convention.

This run establishes a mismatch between the observed device counters and
site report values under simulated WAN observations. It did not exercise
CHR forwarding or inspect the Dashboard chart. T14 remains open.

#### Passive RB5009 WAN window

On 2026-12-08 the existing test profile delivered actual RB5009 WAN
counters to the isolated UniFi controller, with no generated traffic.
Bracket the five-minute UTC window by taking verified API-SSL cumulative
samples just before and after each boundary. With monotonic counters and
an uninterrupted observed uptime, normalize the inner and outer sample
intervals separately to bound the byte delta. Keep the recorded times
and do not relabel these samples as exact boundary reads.

For 11:30–11:35 UTC the inner and outer deltas bounded RX at
6,151,510,919–6,322,567,348 bytes and TX at
332,300,196–340,861,184 bytes. The device API's WAN slot 5 cumulative
values at the first boundary fell between the adjacent independent
reads in both directions, and its live rates were nonzero. At 11:35:35
UTC the site report returned explicit zero RX and TX for both the
11:30 and 11:35 labels. Both candidates fell outside the independent
bounds. The gateway report returned CPU and RAM for both labels.
The Dashboard chart and the report's exact label convention remain open.

### Compare T14 WAN chart buckets

Export or transcribe the visible series and independently bracket WAN
counters at the same UTC bucket boundaries. Normalize each to a JSON array
of half-open windows with integer Unix seconds and interval byte totals,
for example `{"start": 1800, "end": 2100, "rx_bytes": 1250, "tx_bytes": 680}`.
Use `0` only for verified idle, and retain a window with `null` in each
unavailable direction after an outage, reset, or missing chart point.
Record the chart, build, time range, counter layer and tolerance beside the
private evidence. Compare one series and one accounting layer at a time.

```sh
python3 tools/lab/compare-wan-buckets.py reference.json observed.json --tolerance-bytes 100
```

Prepare the independent reference directly from cumulative WAN counter reads
with the offline normalizer. Supply a samples JSON array with rows such as
`{"at": 1800, "epoch": "run-a", "rx_bytes": 10000, "tx_bytes": 7200}`
and a windows JSON array with rows such as `{"start": 1800, "end": 2100}`.
Use the same counter source throughout. Label each uninterrupted counter
lifetime with the same epoch and change it after a reboot, known reset, or
source change. Include explicit outage observations, using null for unknown
counters or epoch. Missing boundary samples, epoch changes, and decreases
or null readings invalidate the affected deltas. A missing epoch or epoch
change invalidates both directions. Unchanged observed counters yield zero.

```sh
python3 tools/lab/normalize-wan-counters.py samples.json windows.json > reference.json
```

The normalizer uses exact timestamps and does not interpolate or infer
events between samples. Record a gap explicitly when evidence shows one.
The window width comes from the observed chart rather than the tool.

The comparator requires identical window boundaries and applies the
absolute tolerance to positive byte counts per direction. A missing
window, shifted boundary, or missing-versus-zero value fails comparison. An empty
observed array (`[]`) reports every reference window as missing. The
reference must contain at least one window.
Only normalize a chart to bytes if its units and bucket semantics have
been established independently. This helper consumes normalized input
and verifies neither the controller API nor chart rendering.

## Isolated lab acceptance

1. Start with synthetic telemetry and adopt the emulated UXG-Fiber in the test
   site. Verify the emulated model, site placement, and sustained connected state.
2. Restart the process, then recreate the container with its existing volume.
   Verify the same controller record, identity, and resumed heartbeat without
   readoption. Confirm a mismatched controller or corrupt state is refused.
3. Connect the read-only lab collector. Compare CPU, total/free RAM, and uptime
   with RouterOS observations from the same measurement interval. Verify the
   controller displays data backed by router samples and record any UI gap.
4. Generate known bidirectional WAN and LAN traffic. Compare RouterOS counter
   deltas with normalized samples and the controller's reported direction,
   rates, and mapped ports. Record sampling interval, tolerance, observation
   point, and active forwarding mode.
5. Interrupt each upstream connection, then restore it. Verify stale data
   handling, bounded retries, and recovery. Verify counter resets after a
   CHR reboot. Review collector requests and compare operator-controlled
   configuration snapshots before and after the test to confirm read-only behavior.
6. Record the results for each Docker architecture. Stop the bridge, remove
   only the synthetic device from the test site, and revoke temporary lab
   credentials when the test is finished.

## IPFIX coverage on CHR

Use separate isolated WAN and LAN test endpoints to exchange known unicast
traffic with packet and IP-byte totals available outside the router. Enable
IPFIX on the dedicated CHR without sampling. Compare mapped ingress and egress
slot totals after flow expiry, allowing for exported records from test setup.
Use separate connections for the ordinary and FastTrack phases. Confirm the
FastTrack packet and byte counters changed before treating the accelerated
phase as measured. Make any packet capture at the Linux endpoints. Running
Torch or the packet sniffer on CHR can change FastPath eligibility. Restore
the lab exporter, temporary forwarding rules and namespaces when done. See
the [forwarding requirements](https://manual.mikrotik.com/docs/firewall-and-quality-of-service/packet-flow-in-routeros/#requirements).

## Evidence

Record the exact CHR and UniFi Network versions, CHR license tier, hypervisor
and virtual NIC type, controller hosting mode and version where applicable,
emulator revision, image architecture and digest, test conditions, and pass/fail
per feature. Use synthetic identifiers in shared results. Scope
[compatibility](COMPATIBILITY.md) to the observed CHR configuration. Record any
physical RB5009 tests separately.

### Selecting the primary MAC of a new Lite 8

Set `companion.mac` to a canonical lowercase, nonzero unicast Ethernet
address (documentation example: `00:00:5e:00:53:08`). Keep the existing
gateway state and use a separate, empty, private `companion.state_dir`.
If using `logical_uplink`, set its companion and gateway addresses to the
selected Lite MAC and the actual saved gateway MAC. Keep this configuration
on subsequent starts. Omitting the option on fresh state generates a random
locally administered address as before.

With the service stopped, `statferry -config FILE -init-companion` opens
both configured identities, creates missing records, then exits without
polling or informing. Use temporary directories for rehearsal. A different
explicit MAC cannot replace a saved Lite record. Changing identity requires
normal adoption. Keep the old Lite directory, configuration and controller
card until verification. To roll back, stop the service and restore the old
configuration pointing to the original Lite state. Controller history and
visual topology continuity are not guaranteed.
