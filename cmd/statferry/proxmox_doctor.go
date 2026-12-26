package main

import (
	"context"
	"fmt"
	"io"
	"time"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/projection"
	"statferry/internal/proxmox"
)

// The stage 4 doctor reads only inventory. No state creation, controller
// connection or projection occurs, and private observations are not dumped.
func runProxmoxDoctor(ctx context.Context, settings config.Config, out io.Writer) int {
	adapter, err := openProxmox(settings)
	if err != nil {
		fmt.Fprintln(out, "FAIL Proxmox diagnostic initialization unavailable")
		return 1
	}
	defer adapter.Close()
	inventory, err := adapter.Poll(ctx)
	if err != nil {
		fmt.Fprintln(out, "FAIL", err.Error())
		fmt.Fprintln(out, "INFO No complete inventory was established; do not interpret missing guests as absent.")
		return 1
	}
	if err := projection.CheckBridgeIdentity(inventory, settings.Projection.Binding.BridgeMAC); err != nil {
		fmt.Fprintln(out, "FAIL", err.Error())
		return 1
	}
	fmt.Fprintln(out, "PASS Verified HTTPS and read-only Proxmox API inventory")
	if settings.Projection.Binding.BridgeMAC != "" {
		fmt.Fprintln(out, "PASS No configured bridge identity conflict in visible selected NICs")
		fmt.Fprintln(out, "INFO The actual bridge MAC and parent FDB are operator-verified, not proven by this API.")
	}
	if settings.Proxmox.Cluster != "" {
		fmt.Fprintln(out, "PASS Selected cluster and online node confirmed")
	}
	var running, stopped, unknown, nics int
	for _, guest := range inventory.Guests {
		switch guest.State {
		case proxmox.Running:
			running++
		case proxmox.Stopped:
			stopped++
		default:
			unknown++
		}
		nics += len(guest.NICs)
	}
	fmt.Fprintf(out, "PASS Visible selected guests: %d running, %d stopped, %d uncertain; %d configured NICs on allowed bridges\n", running, stopped, unknown, nics)
	fmt.Fprintln(out, "INFO Guest lists are filtered by VM.Audit; total node membership and token write permissions are not proven.")
	if len(inventory.Guests) == 0 {
		fmt.Fprintln(out, "WARN No selected non-template guests visible; an empty result may reflect ACL filtering.")
	}
	if unknown > 0 {
		fmt.Fprintln(out, "WARN Some guest states were uncertain; no active attachment can be inferred.")
	}
	if settings.Proxmox.LXCRuntime != nil {
		matched, addresses := inventory.LXCRuntimeCounts(time.Now(), settings.Polling.Timeout)
		fmt.Fprintf(out, "INFO Optional LXC namespace inventory: %d CT IDs selected; %d eligible configured NICs; %d fresh exact interface matches; %d observed unicast addresses (counts only).\n", len(settings.Proxmox.LXCRuntime.GuestIDs), inventory.LXCEligibleNICs, matched, addresses)
		if matched < inventory.LXCEligibleNICs || matched == 0 {
			fmt.Fprintln(out, "WARN Some optional LXC runtime evidence was unavailable or not confirmed; no absence or attachment inference is made.")
		}
		fmt.Fprintln(out, "INFO Namespace interface matches do not establish bridge attachment, reachability or link state. Observed addresses are not included in inform or saved state.")
	} else {
		fmt.Fprintln(out, "INFO No guest IP, link, or MAC attachment observations were made.")
	}
	fmt.Fprintln(out, "INFO Optional QEMU TAP counters are not reported by doctor. No controller connection, inform, adoption, identity write or source change was attempted.")
	if nics > identity.PVECapacity {
		fmt.Fprintln(out, "WARN Current NIC count exceeds the 47 guest slots; historical reservations can further reduce available capacity.")
	}
	fmt.Fprintln(out, "PASS Read-only Proxmox preflight passed; controller and live attachment acceptance are not proven.")
	return 0
}
