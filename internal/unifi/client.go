// Package unifi sends synthetic device inform packets to their bound
// controller and applies the supported session transitions locally.
package unifi

import (
	"bytes"
	"context"
	"errors"
	"io"
	"log/slog"
	"net"
	"net/http"
	"slices"
	"time"

	wire "github.com/jamesbraid/unifi-emu/inform"

	"statferry/internal/config"
	"statferry/internal/identity"
	"statferry/internal/profile"
	"statferry/internal/projection"
	"statferry/internal/telemetry"
)

var (
	errEncode    = errors.New("could not encode inform request")
	errTransport = errors.New("could not contact inform endpoint")
	errHTTP      = errors.New("inform endpoint returned an unexpected HTTP status")
	errSave      = errors.New("could not persist inform session")
)

type Client struct {
	state                      *identity.Store
	http                       *http.Client
	ports                      []config.Port
	virtualWANPort             config.Port
	virtualWANLAN              config.Port
	wanReassignmentOffered     bool
	reserveUplink              bool
	lanPorts                   []config.LANPort
	switchUplinkSlot           int
	wiredClients               bool
	logicalPeer                func(identity.Record) string
	nativePeer                 func(identity.Record) (identity.Record, bool)
	nativeLAN                  *nativeLANProof
	networkAPI                 *NetworkAPI
	apiSession                 *apiSessionLiveness
	observedAccounting         func(time.Time, telemetry.Snapshot) []telemetry.ConntrackTotal
	observedAccountingWait     func(context.Context, time.Duration)
	gatewayAccountingPrepare   func(time.Time, telemetry.Snapshot, []telemetry.ConntrackTotal) ([]telemetry.ConntrackTotal, func(bool))
	lastAcceptedAccountingRows int
	started                    time.Time
	snapshot                   func(time.Time) telemetry.Snapshot
	portSpeedTrace             *portSpeedTrace
	pveSnapshot                func(time.Time) projection.PVESnapshot
	pvePrepare                 func(time.Time) (projection.PVESnapshot, func(bool))
	pveUplink                  *config.PVEUplink
	routerPrepare              func(time.Time) (telemetry.Snapshot, func(bool))
}

func New(state *identity.Store, ports []config.Port) *Client {
	return NewWithTelemetry(state, ports, nil)
}

// NewWithTelemetry takes a snapshot source for adopted informs. Passing nil
// selects the synthetic pilot. An unavailable snapshot from a configured source
// leaves measurements absent.
func NewWithTelemetry(state *identity.Store, ports []config.Port, snapshot func(time.Time) telemetry.Snapshot) *Client {
	client := newClient(state, snapshot)
	client.ports = slices.Clone(ports)
	return client
}

// NewCompanion shares the telemetry source while keeping a separate session.
func NewCompanion(state *identity.Store, settings config.Companion, snapshot func(time.Time) telemetry.Snapshot) *Client {
	client := newClient(state, snapshot)
	client.lanPorts = slices.Clone(settings.Ports)
	client.wiredClients = settings.WiredClients != nil
	return client
}

// NewSwitchOnly starts one Flex identity without any virtual gateway or logical peer.
// The supplied physical layout has already been validated by RouterOS discovery.
func NewSwitchOnly(state *identity.Store, ports []config.LANPort, uplinkSlot int, wiredClients bool, snapshot func(time.Time) telemetry.Snapshot) *Client {
	client := newClient(state, snapshot)
	client.lanPorts = slices.Clone(ports)
	client.switchUplinkSlot = uplinkSlot
	client.wiredClients = wiredClients
	return client
}

// ConfigureCompactRouterOwnership installs the exact-row preparation hook
// only on compact standalone switches with explicitly enabled client reads.
// The hook supplies one already-filtered captured snapshot; legacy clients
// and the existing PVE callback retain their previous behavior.
func (c *Client) ConfigureCompactRouterOwnership(prepare func(time.Time) (telemetry.Snapshot, func(bool))) error {
	if c.state.Current().Model != identity.CompanionModel || !c.wiredClients || prepare == nil || c.pvePrepare != nil {
		return errEncode
	}
	c.routerPrepare = prepare
	return nil
}

// ConfigureLogicalUplink binds reciprocal hints to the configured pair of
// adopted states. Call before either client runs.
func ConfigureLogicalUplink(gateway, companion *Client, link config.LogicalUplink) {
	gateway.logicalPeer = func(record identity.Record) string {
		return logicalPeerMAC(record, companion.state.Current(), link.GatewayMAC, link.CompanionMAC)
	}
	gateway.nativePeer = func(record identity.Record) (identity.Record, bool) {
		p := companion.state.Current()
		return p, logicalPeerMAC(record, p, link.GatewayMAC, link.CompanionMAC) != ""
	}
	companion.logicalPeer = func(record identity.Record) string {
		return logicalPeerMAC(record, gateway.state.Current(), link.CompanionMAC, link.GatewayMAC)
	}
}

// ConfigureNativeLANProof enables only the in-memory verification gate for a
// paired measured gateway. No accounting reads or publication are wired here.
func (c *Client) ConfigureNativeLANProof(interval time.Duration) {
	if c.nativePeer != nil && c.snapshot != nil && c.state.Current().Model == identity.Model && interval >= 5*time.Second && interval <= time.Minute {
		c.nativeLAN = newNativeLANProof(interval)
	}
}

// NativeLANVerified is a fail-closed gate for future accounting integration.
// It is not a persisted configuration or a source authorization decision.
func (c *Client) NativeLANVerified(now time.Time, snapshot telemetry.Snapshot) bool {
	if c.nativeLAN == nil || c.nativePeer == nil {
		return false
	}
	gateway := c.state.Current()
	peer, ok := c.nativePeer(gateway)
	if !ok {
		c.nativeLAN.clear()
		return false
	}
	return c.nativeLAN.valid(now, gateway, peer, snapshot)
}

func (c *Client) acceptNativeLAN(old identity.Record, now time.Time, snapshot telemetry.Snapshot, decoded, frame []byte, useGCM bool) {
	if c.nativeLAN == nil || c.nativePeer == nil {
		return
	}
	gateway := c.state.Current()
	peer, ok := c.nativePeer(gateway)
	if !ok {
		c.nativeLAN.clear()
		return
	}
	current := c.snapshot(now)
	if freshLAN(snapshot, now) && freshLAN(current, now) && snapshot.LANAssociation != current.LANAssociation {
		c.nativeLAN.clear()
		return
	}
	c.nativeLAN.accept(now, old, gateway, peer, current, decoded, frame, useGCM)
}

func logicalPeerMAC(local, peer identity.Record, localMAC, peerMAC string) string {
	if local.Session.Adopted && peer.Session.Adopted && local.MAC == localMAC &&
		peer.MAC == peerMAC && local.MAC != peer.MAC && local.InformURL == peer.InformURL {
		return peer.MAC
	}
	return ""
}

func newClient(state *identity.Store, snapshot func(time.Time) telemetry.Snapshot) *Client {
	return &Client{
		state: state, started: time.Now(), snapshot: snapshot,
		http: &http.Client{
			Timeout: 5 * time.Second,
			Transport: &http.Transport{
				MaxResponseHeaderBytes: 32 << 10,
				DisableCompression:     true,
				IdleConnTimeout:        30 * time.Second,
			},
			CheckRedirect: func(*http.Request, []*http.Request) error { return http.ErrUseLastResponse },
		},
	}
}

// Run waits informInterval between successful exchanges until cancellation or
// a local persistence failure. It backs off repeated controller failures without logging replies,
// URLs, keys, or device identity.
func (c *Client) Run(ctx context.Context, logger *slog.Logger, informInterval time.Duration) error {
	defer c.http.CloseIdleConnections()
	interval := informInterval
	failed := false
	var lastAccountingLog time.Time
	for ctx.Err() == nil {
		err := c.exchange(ctx, time.Now())
		if errors.Is(err, errSave) || errors.Is(err, errEncode) {
			return err
		}
		if ctx.Err() != nil {
			break
		}
		if err != nil {
			if !failed {
				logger.Warn("inform exchange failed", "reason", err.Error())
			}
			interval = min(2*interval, time.Minute)
		} else {
			if c.lastAcceptedAccountingRows > 0 && time.Since(lastAccountingLog) >= time.Minute {
				logger.Info("observed accounting inform accepted", "accounting_rows", c.lastAcceptedAccountingRows)
				lastAccountingLog = time.Now()
			}
			if failed {
				logger.Info("inform exchange resumed")
			}
			interval = informInterval
		}
		failed = err != nil
		timer := time.NewTimer(interval)
		select {
		case <-ctx.Done():
			timer.Stop()
		case <-timer.C:
		}
		// Optional gateway accounting may complete just after the normal
		// inform timer (especially equal source/inform periods). Wait once,
		// bounded, without increasing request cadence or extending freshness.
		if ctx.Err() == nil && !failed && c.observedAccountingWait != nil && c.NetworkLANSessionGeneration(time.Now()) != 0 {
			c.observedAccountingWait(ctx, min(informInterval/2, 3*time.Second))
		}
	}
	return nil
}

func (c *Client) exchange(ctx context.Context, now time.Time) error {
	var ownershipFinish func(bool)
	accepted := false
	accountingCount := 0
	useGCM := false
	c.lastAcceptedAccountingRows = 0
	defer func() {
		// Count attached rows only after a verified, accepted GCM response.
		// This is inform acceptance, not a claim of native graph ingestion.
		if accepted && useGCM && accountingCount > 0 && c.NetworkLANSessionGeneration(time.Now()) != 0 {
			c.lastAcceptedAccountingRows = accountingCount
		}
		if ownershipFinish != nil {
			ownershipFinish(accepted)
		}
		if c.nativeLAN != nil && !accepted {
			c.nativeLAN.suspend()
		}
		if c.networkAPI != nil && !accepted {
			c.suspendNetworkLAN()
		}
	}()
	record := c.state.Current()
	key := wire.DefaultKey
	if record.Session.Adopted {
		key = record.Session.Key
	}
	mac, err := net.ParseMAC(record.MAC)
	if err != nil || len(mac) != 6 {
		return errEncode
	}
	snapshot := c.snapshot
	var measured telemetry.Snapshot
	trace := record.Session.Adopted && snapshot != nil && c.portSpeedTrace.active(now)
	if trace || (c.virtualWANPort.Slot != 0 || c.nativeLAN != nil || c.observedAccounting != nil) && record.Session.Adopted {
		measured = snapshot(now)
		snapshot = func(time.Time) telemetry.Snapshot { return measured }
	}
	if c.nativeLAN != nil {
		c.NativeLANVerified(now, measured)
	}
	var peerMAC string
	if c.logicalPeer != nil {
		peerMAC = c.logicalPeer(record)
	}
	var payload []byte
	canReassign := c.canReassignWAN(record, measured)
	wanSlot := c.virtualWANPort.Slot
	storedSlot := record.Session.VirtualWANSlot
	if record.Model == identity.CompanionModel {
		if record.Session.Adopted && c.routerPrepare != nil {
			measured, ownershipFinish = c.routerPrepare(now)
			snapshot = func(time.Time) telemetry.Snapshot { return measured }
		}
		if c.switchUplinkSlot != 0 {
			payload, err = buildSwitchOnlyPayload(record, key, c.lanPorts, c.wiredClients, c.switchUplinkSlot, c.started, now, snapshot)
		} else {
			payload, err = buildCompanionPayload(record, key, c.lanPorts, c.wiredClients, c.started, now, snapshot, peerMAC)
		}
	} else if record.Model == identity.Model {
		ports := c.ports
		virtualWAN := wanSlot != 0 && (canReassign || storedSlot != 0)
		if virtualWAN {
			if storedSlot != 0 {
				wanSlot = storedSlot
			}
			ports = c.virtualWANLayout(wanSlot)
		}
		var rows []telemetry.ConntrackTotal
		if record.Session.Adopted && c.observedAccounting != nil && peerMAC != "" {
			rows = c.observedAccounting(time.Now(), measured)
			if len(rows) > 0 && !c.NetworkLANVerified(time.Now(), measured) {
				rows = nil
			}
		}
		var table bool
		if record.Session.Adopted && peerMAC != "" && c.gatewayAccountingPrepare != nil {
			rows, ownershipFinish = c.gatewayAccountingPrepare(time.Now(), measured, rows)
		}
		payload, accountingCount, table, err = buildGatewayPayloadWithAccountingCount(record, key, ports, c.started, now, snapshot, peerMAC, virtualWAN, canReassign, rows)
		// Only an explicitly rendered table plus an authenticated GCM response
		// can release a possible previous gateway ownership reservation.
		if ownershipFinish != nil {
			finish := ownershipFinish
			ownershipFinish = func(ok bool) { finish(ok && table && useGCM) }
		}
	} else if record.Model == profile.Switch48G2 && c.pveSnapshot != nil {
		var snap projection.PVESnapshot
		if c.pvePrepare != nil && record.Session.Adopted {
			snap, ownershipFinish = c.pvePrepare(now)
		} else {
			snap = c.pveSnapshot(now)
		}
		payload, err = buildPVEPayload(record, key, now, snap, c.pveUplink)
	} else {
		// Registered metadata alone does not enable a live renderer.
		return errEncode
	}
	if err != nil {
		return errEncode
	}
	request := wire.Packet{MAC: [6]byte(mac), Payload: payload}
	var encoded []byte
	useGCM = record.Session.Mode == identity.GCM
	if useGCM {
		encoded, err = request.EncodeGCM(key)
	} else {
		encoded, err = request.Encode(key)
	}
	if err != nil {
		return errEncode
	}
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, record.InformURL, bytes.NewReader(encoded))
	if err != nil {
		return errTransport
	}
	req.Header.Set("Content-Type", "application/x-binary")
	if trace {
		c.tracePortSpeeds(now, measured, payload, record.Model == identity.CompanionModel)
	}
	c.wanReassignmentOffered = c.wanReassignmentOffered || canReassign
	resp, err := c.http.Do(req)
	if err != nil {
		return errTransport
	}
	defer resp.Body.Close()
	switch resp.StatusCode {
	case http.StatusNotFound:
		// Existing transport behavior remains: 404 is never ownership ACK.
		return nil
	case http.StatusNoContent:
		// A no-content status does not prove the controller processed the
		// omission; preserve the reservation until a verified reply.
		return nil
	case http.StatusOK:
	default:
		return errHTTP
	}
	body, err := io.ReadAll(io.LimitReader(resp.Body, maxFrameBytes+1))
	if err != nil || len(body) > maxFrameBytes {
		return errFrame
	}
	if len(body) == 0 {
		return nil
	}
	decoded, err := decodeResponse(body, request.MAC, key, useGCM)
	if err != nil {
		if c.nativeLAN != nil {
			c.nativeLAN.clear()
		}
		return err
	}
	var validSlot func(int) bool
	// A controller that has seen the capability may still send an assignment
	// after a missed poll. Keep validating its responses during that gap.
	if wanSlot != 0 && (c.wanReassignmentOffered || storedSlot != 0) {
		validSlot = func(slot int) bool {
			return slot == wanSlot || canReassign && c.validVirtualWANSlot(slot)
		}
	}
	next, err := nextSessionWithWAN(record, decoded, wanSlot, validSlot)
	if err != nil {
		if c.nativeLAN != nil {
			c.nativeLAN.clear()
		}
		return err
	}
	if next == record.Session {
		c.acceptNativeLAN(record, time.Now(), measured, decoded, body, useGCM)
		c.acceptNetworkLANAuth(record, time.Now(), decoded, body, useGCM)
		accepted = true
		return nil
	}
	if err := c.state.SaveSession(next); err != nil {
		if c.nativeLAN != nil {
			c.nativeLAN.clear()
		}
		return errSave
	}
	c.acceptNativeLAN(record, time.Now(), measured, decoded, body, useGCM)
	c.acceptNetworkLANAuth(record, time.Now(), decoded, body, useGCM)
	accepted = true
	return nil
}
