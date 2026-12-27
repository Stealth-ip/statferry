package proxmox

import (
	"context"
	"encoding/json"
	"fmt"
	"net/netip"
	"slices"
	"strconv"
	"strings"
	"time"
)

type GuestKind string

const (
	QEMU GuestKind = "qemu"
	LXC  GuestKind = "lxc"
)

type RunState uint8

const (
	Unknown RunState = iota
	Running
	Stopped
)

// NICKey deliberately excludes MAC and node. Moving a guest or changing
// its MAC must not invent a different logical NIC.
type NICKey struct {
	SourceID string
	Kind     GuestKind
	VMID     int
	Index    int
}

// NIC describes configuration and optional scoped telemetry, not a link or MAC attachment observation.
type NIC struct {
	Key                  NICKey
	Bridge               string
	MAC                  string
	VLAN                 int // zero means no explicitly configured tag
	NativeVLAN           int // optional operator-confirmed bridge native VLAN, never measured
	Trunks               []VLANRange
	AdministrativelyDown bool
	ConfiguredIPv4       netip.Addr // static LXC netN address, not a runtime observation
	ConfigFingerprint    [32]byte   // in-memory network configuration identity only
	TAP                  *TAPSample
	lxcRuntime           *LXCRuntimeSample
}

type VLANRange struct{ First, Last int }

type Guest struct {
	Kind  GuestKind
	VMID  int
	State RunState
	NICs  []NIC
}
type Inventory struct {
	SourceID   string
	Node       string
	ObservedAt time.Time
	Guests     []Guest
	// NodeUptimeSeconds is optional telemetry from the selected node status.
	NodeUptimeSeconds                         *uint64
	NodeAggregate                             *NodeAggregate
	ManagementIPv4                            ManagementIPv4
	NodeStatusStartedAt, NodeStatusObservedAt time.Time
	// API lists are filtered by caller VM.Audit privileges. Even a successful
	// poll cannot establish all guests on the node unless ACLs are known.
	VisibleOnly     bool
	LXCEligibleNICs int // optional runtime observation candidates, never proof of attachment
}

// Optional data must not fail the inventory poll or turn unknown into zero.
func parseNodeUptime(raw json.RawMessage) *uint64 {
	var uptime *uint64
	if json.Unmarshal(raw, &uptime) != nil || uptime == nil || *uptime > (1<<53)-1 {
		return nil
	}
	return uptime
}

type apiBool bool

func (b *apiBool) UnmarshalJSON(data []byte) error {
	switch string(data) {
	case "1", "true":
		*b = true
	case "0", "false":
		*b = false
	default:
		return ErrResponse
	}
	return nil
}

type guestStatus struct {
	VMID      int     `json:"vmid"`
	Status    string  `json:"status"`
	QMPStatus string  `json:"qmpstatus"`
	Template  apiBool `json:"template"`
	Lock      string  `json:"lock"`
}

func (a *Adapter) Poll(parent context.Context) (Inventory, error) {
	ctx, cancel := context.WithTimeout(parent, a.timeout)
	defer cancel()
	var version struct {
		Version string `json:"version"`
	}
	if err := a.get(ctx, "/version", false, &version); err != nil {
		return Inventory{}, err
	}
	major, _, _ := strings.Cut(version.Version, ".")
	if major != "9" {
		return Inventory{}, ErrVersion
	}
	nodePath := "/nodes/" + a.settings.Node
	if a.settings.Cluster != "" {
		var members []struct {
			Type    string
			Name    string
			Online  apiBool
			Quorate apiBool
		}
		if err := a.get(ctx, "/cluster/status", false, &members); err != nil {
			return Inventory{}, err
		}
		clusters, nodes := 0, 0
		for _, member := range members {
			if member.Type == "cluster" {
				if member.Name != a.settings.Cluster || !bool(member.Quorate) {
					return Inventory{}, ErrScope
				}
				clusters++
			}
			if member.Type == "node" && member.Name == a.settings.Node {
				if !bool(member.Online) {
					return Inventory{}, ErrScope
				}
				nodes++
			}
		}
		if clusters != 1 || nodes != 1 {
			return Inventory{}, ErrScope
		}
	}
	var nodeStatus struct {
		PVEVersion string          `json:"pveversion"`
		Uptime     json.RawMessage `json:"uptime"`
	}
	nodeStatusStarted := time.Now()
	if err := a.get(ctx, nodePath+"/status", false, &nodeStatus); err != nil {
		return Inventory{}, err
	}
	nodeStatusObserved := time.Now()
	if !strings.HasPrefix(nodeStatus.PVEVersion, "pve-manager/9.") {
		return Inventory{}, ErrVersion
	}
	var guests []Guest
	var runtimePlans []lxcRuntimePlan
	var tapPlans []tapRevalidation
	seen := map[int]bool{}
	selected := 0
	nicCount := 0
	for _, kind := range []GuestKind{QEMU, LXC} {
		base := nodePath + "/" + string(kind)
		var list []guestStatus
		if err := a.get(ctx, base, false, &list); err != nil {
			return Inventory{}, err
		}
		if len(list) > maxGuests {
			return Inventory{}, ErrIncomplete
		}
		for _, row := range list {
			if row.VMID < 100 || row.VMID > 999999999 || seen[row.VMID] {
				return Inventory{}, ErrIncomplete
			}
			seen[row.VMID] = true
			if len(a.settings.GuestIDs) > 0 && !slices.Contains(a.settings.GuestIDs, row.VMID) {
				continue
			}
			selected++
			if selected > maxGuests {
				return Inventory{}, ErrIncomplete
			}
			if bool(row.Template) {
				continue
			}
			guestPath := base + "/" + strconv.Itoa(row.VMID)
			var status guestStatus
			var rawStatus, raw json.RawMessage
			// Obtain QEMU current config before the status sample. Optional TAP
			// evidence receives a bounded config recheck afterward.
			if kind == QEMU {
				if err := a.get(ctx, guestPath+"/config", true, &raw); err != nil {
					return Inventory{}, err
				}
			}
			statusStarted := time.Now()
			if err := a.get(ctx, guestPath+"/status/current", false, &rawStatus); err != nil {
				return Inventory{}, err
			}
			statusObserved := time.Now()
			if json.Unmarshal(rawStatus, &status) != nil {
				return Inventory{}, ErrResponse
			}
			if status.VMID != row.VMID {
				return Inventory{}, ErrIncomplete
			}
			if kind != QEMU {
				if err := a.get(ctx, guestPath+"/config", true, &raw); err != nil {
					return Inventory{}, err
				}
			}
			nics, template, locked, err := parseConfig(raw, a.sourceID, kind, row.VMID, a.settings.Bridges)
			if err != nil {
				return Inventory{}, err
			}
			if template || bool(status.Template) {
				continue
			}
			state := Unknown
			if !locked && row.Lock == "" && status.Lock == "" && row.Status == status.Status {
				switch status.Status {
				case "running":
					if kind == LXC || status.QMPStatus == "running" {
						state = Running
					}
				case "stopped":
					state = Stopped
				}
			}
			if kind == QEMU && state == Running {
				attachTAPSamples(rawStatus, nics, row.VMID, statusStarted, statusObserved)
				if slices.ContainsFunc(nics, func(n NIC) bool { return n.TAP != nil }) {
					tapPlans = append(tapPlans, tapRevalidation{guestIndex: len(guests), path: guestPath})
				}
			}
			nicCount += len(nics)
			if nicCount > 4096 {
				return Inventory{}, ErrIncomplete
			}
			if kind == LXC && state == Running && a.settings.LXCRuntime != nil &&
				slices.Contains(a.settings.LXCRuntime.GuestIDs, row.VMID) {
				if claims := eligibleLXCClaims(raw, nics); len(claims) > 0 {
					if pid, valid := lxcStatusPID(rawStatus); valid {
						runtimePlans = append(runtimePlans, lxcRuntimePlan{guestIndex: len(guests), path: guestPath, claims: claims, initialPID: pid, startedAt: statusStarted})
					}
				}
			}
			guests = append(guests, Guest{Kind: kind, VMID: row.VMID, State: state, NICs: nics})
		}
	}
	for _, id := range a.settings.GuestIDs {
		if !seen[id] {
			return Inventory{}, ErrIncomplete
		}
	}
	if err := ctx.Err(); err != nil {
		return Inventory{}, err
	}
	// Read optional namespace inventory only after all required reads have
	// succeeded. A denied or exhausted optional request must not invalidate
	// the required inventory or revive an old runtime sample.
	a.revalidateTAPConfigs(ctx, guests, tapPlans)
	runtimeEligible := a.observeLXCRuntime(ctx, guests, runtimePlans)
	management := a.managementIPv4(ctx, nodePath)
	// A positive revalidation can replace a previously observed config
	// with a newer uncertain NIC set. Retain the whole-inventory bound.
	nicCount = 0
	for i := range guests {
		nics := guests[i].NICs
		nicCount += len(nics)
		// Apply the configured scope to the final revalidated NIC set.
		if a.settings.NativeVLAN > 0 && len(a.settings.Bridges) == 1 {
			for j := range nics {
				if nics[j].Bridge == a.settings.Bridges[0] && nics[j].VLAN == 0 && len(nics[j].Trunks) == 0 {
					nics[j].NativeVLAN = a.settings.NativeVLAN
				}
			}
		}
	}
	if nicCount > 4096 {
		return Inventory{}, ErrIncomplete
	}
	if err := parent.Err(); err != nil {
		return Inventory{}, err
	}
	slices.SortFunc(guests, func(a, b Guest) int { return a.VMID - b.VMID })
	return Inventory{SourceID: a.sourceID, Node: a.settings.Node, ObservedAt: time.Now(), Guests: guests, NodeUptimeSeconds: parseNodeUptime(nodeStatus.Uptime), ManagementIPv4: management, NodeStatusStartedAt: nodeStatusStarted, NodeStatusObservedAt: nodeStatusObserved, VisibleOnly: true, LXCEligibleNICs: runtimeEligible}, nil
}

func (k NICKey) String() string {
	return fmt.Sprintf("%s/%s/%d/net%d", k.SourceID, k.Kind, k.VMID, k.Index)
}
