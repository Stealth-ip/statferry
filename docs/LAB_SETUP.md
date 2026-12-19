# Isolated CHR and UniFi lab setup

Record the observed versions and readiness results for each lab deployment.

## Lab targets

Use CHR on RouterOS 7 with isolated virtual WAN and LAN segments. Use a
separate self-hosted UniFi OS Server 6 / Network 11 deployment and a Docker
host with access only to the designated API-SSL and inform paths. The
[compatibility matrix](COMPATIBILITY.md) defines the release scope.

Use the [official CHR downloads](https://mikrotik.com/download/chr) and verify
the downloaded artifact before importing it. Follow Ubiquiti's
[self-hosting instructions](https://help.ui.com/hc/en-us/articles/34210126298775-Self-Hosting-UniFi).
Record exact installed versions before running acceptance.

## Configure the designated lab

1. Create private virtual WAN and LAN segments without a production uplink.
   Attach one CHR VirtIO NIC and one traffic endpoint to each. Configure each
   traffic endpoint to route to the other test subnet via CHR. Use a third
   CHR NIC for management and keep the traffic segments isolated from the
   management segment. Use the Proxmox console to verify NIC assignments and
   the CHR interface names before enabling telemetry access.
2. As the CHR lab administrator, provision a dedicated collector account in a
   custom group with only `read` and `api`. Use a certificate issued by the
   lab CA for the exact CHR management address or name the bridge will use.
   Assign it to `api-ssl`, limit TCP 8729 to the bridge's source on that
   network, and leave plain API access disabled. Put the CA certificate and
   collector credentials in the lab's approved secret store. See the
   [RouterOS API documentation](https://manual.mikrotik.com/docs/developer-guides/api/)
   and [security design](SECURITY.md#routeros-access).
3. Install the controller in the dedicated VM and complete local setup.
   Use a test site without an existing gateway. If the local console offers
   site creation, create a site for testing. Otherwise, dedicate its empty
   default site to the lab. Confirm the controller supports independent
   gateways and record the controller and Network versions. Configure the lab inform
   endpoint so it is reachable from the bridge on TCP 8080 and restricted to
   the designated lab path. Keep the site ready for a synthetic UXG-Fiber
   identity and manual adoption. See
   [UniFi adoption](https://help.ui.com/hc/en-us/articles/360012622613-UniFi-Device-Adoption).
4. Verify the WAN and LAN endpoints can exchange traffic in both directions
   through CHR. Check the CHR resource readings and the RX/TX deltas on each
   selected interface with the lab administrator. Set the test traffic rate
   below the observed CHR license cap. Take a named Proxmox reset snapshot of
   the lab CHR VM after setup and before telemetry tests. Record the snapshot
   reference privately.

## Verify readiness

| Check | Expected evidence |
| --- | --- |
| VM and software baseline | Hypervisor and installed versions, CHR license tier and NIC type, verified installation artifacts, and a usable CHR reset snapshot |
| Traffic isolation | Bidirectional routed traffic between the two lab endpoints, matching CHR counter directions, and intended segment boundaries |
| API-SSL access | Verified CA and endpoint identity from the bridge host, successful read with the restricted account, and confirmation of that account's effective policies |
| Controller availability | The dedicated test site appears in the local controller, has no conflicting gateway, and its documented inform destination is reachable from the bridge host |

Record each result with a timestamp in the ignored `lab-evidence/` directory.
Keep credentials and private keys in the approved secret store. Use synthetic
identifiers in any shared summary. Readiness covers the environment. Actual
UXG-Fiber adoption, same-record reconnect, and telemetry checks follow the
[test plan](TESTING.md#isolated-lab-acceptance).
