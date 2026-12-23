# Resolve the WAN operator offline

## Context

The configured provider name already uses the adopted gateway inform field
`geo_info.<WAN group>.isp_name`. IPtoASN provides a public mapping from
routed addresses to an origin AS and its technical description. The routed
network operator, the subscriber-facing ISP brand and a controller logo may
differ.

## Decision

Use the existing active IPv4 routes in the RouterOS main table and the
read-only DHCP-client projection. Resolve only the uniquely selected default
route's mapped, up interface within WAN or WAN2. It must have a single bound,
enabled IPv4 lease. An ambiguous default or lease, an address outside public
IPv4, or a snapshot miss leaves the operator unknown. Route evidence is scoped
to the main table. Static, PPPoE and IPv6-only WANs can use the manual name.

Store the discovered ASN and AS description together in the current sample.
Pass the AS description verbatim as the display-name fallback through
`geo_info.<WAN group>.isp_name`. A configured `isp_name` takes
precedence and can supply a familiar brand. UniFi receives the name using the
same field as for a manual name. For a fresh automatic observation, also
publish the numeric ASN in `geo_info.<WAN group>.asn`. The native Network
UI prefers this numeric ASN for its logo lookup, then tries the name; the
logo catalog may not contain every ASN. Manual names remain name-only, and
controller clearing of a previous label requires its own verification. A fresh measurement without eligible evidence
omits the automatic name from the inform.

Run the automatic DHCP read after counter and routed-client collection, or
reuse the result when `report_wan_lease` has already read that interface.
Address publication still requires the existing explicit lease-reporting
option. The automatic lookup runs inside StatFerry and sends no DNS, HTTP or
other external lookup request. A missing or invalid embedded snapshot
disables automatic lookup and leaves manual names and normal telemetry usable.

## Snapshot provenance

- Source: [IPtoASN IPv4 TSV](https://iptoasn.com/data/ip2asn-v4.tsv.gz) by
  Frank Denis. Downloaded on 2026-12-19 UTC. Upstream HTTP Last-Modified was
  2026-11-01 09:38:42 UTC.
- Upstream gzip SHA-256:
  `b881d19d4918552e5dca17ec0ee327d4b3873d629799063b575efb002c6dcd90`.
- Embedded gzip SHA-256:
  `8c893d767fd9064a7aaf3c445aecf77239488b57060cb0b29440ea620b147930`.
- IPtoASN distributes the data under
  [ODC PDDL 1.0](https://opendatacommons.org/licenses/pddl/1-0/).
  Attribution is voluntary under PDDL and is included in the third-party
  notices. The address filter follows the
  [IANA IPv4 Special-Purpose Address Registry](https://www.iana.org/assignments/iana-ipv4-special-registry/),
  including its special-purpose anycast space.

From the repository root, run the following to regenerate this snapshot from
a retained copy of the exact upstream gzip. Python 3.13.5 with zlib 1.3.1
produced the recorded compressed bytes.

~~~sh
python3 tools/update-iptoasn.py ip2asn-v4.tsv.gz b881d19d4918552e5dca17ec0ee327d4b3873d629799063b575efb002c6dcd90
sha256sum internal/iptoasn/ipv4.asn.gz
go test ./internal/iptoasn
~~~

To refresh, download the upstream gzip using the URL above on a development
machine, check its Last-Modified header and SHA-256, and retain those exact
input bytes for reproduction. The public URL is mutable. Pass the reviewed
digest to the same script and update both recorded checksums and dates.
Review the IPv4 special-use list and rerun the fixture tests before committing.
The conversion removes unrouted rows and country codes and stores each
distinct ASN and description pair once. Go embeds the result in both the
source build and the OCI image's executable.

## Validation

On 2026-12-19, the Go 1.27.4 suite on Debian 13 x86_64 exercised WAN
accounting, active routed clients, manual name precedence, snapshot failures
and the automatic lookup. The checkout builds for Linux amd64 and arm64.
BuildKit v0.26.3 built and exported both platforms from the repository
Dockerfile. The measured CLI was exercised with a TLS RouterOS fixture and
a loopback inform receiver, with QEMU 10.0.4 user mode for arm64. The
fixture used a public test address selected from the AS12400 announcement,
changed the lease and active WAN, and checked loss of operator evidence and
continued counter reporting. Controller rendering of the name and logo
remains unverified.
