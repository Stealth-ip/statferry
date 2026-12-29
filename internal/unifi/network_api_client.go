package unifi

import (
	"context"
	"time"

	"statferry/internal/identity"
	"statferry/internal/telemetry"
)

// ConfigureNetworkLANProof installs an optional independent read-only proof.
// Call before either inform loop begins. No network requests run merely by
// configuring this gate, and no accounting rows are created here.
func (c *Client) ConfigureNetworkLANProof(api *NetworkAPI, interval time.Duration) error {
	if api == nil || c.nativePeer == nil || c.snapshot == nil || c.state.Current().Model != identity.Model || interval < 5*time.Second || interval > time.Minute || c.networkAPI != nil {
		return errNetworkProof
	}
	c.networkAPI = api
	c.apiSession = newAPISessionLiveness(interval)
	return nil
}
func (c *Client) suspendNetworkLAN() {
	if c.networkAPI != nil {
		c.apiSession.suspend()
		c.networkAPI.Withdraw()
	}
}
func (c *Client) acceptNetworkLANAuth(old identity.Record, now time.Time, decoded, frame []byte, useGCM bool) {
	if c.networkAPI == nil {
		return
	}
	gateway := c.state.Current()
	peer, ok := c.nativePeer(gateway)
	if !ok || !c.apiSession.accept(now, old, gateway, peer, decoded, frame, useGCM) {
		c.suspendNetworkLAN()
		return
	}
	// Every accepted configuration/session update withdraws the old API
	// evidence, even when the controller reuses a cfgversion.
	reply, ok := strictObject(string(decoded))
	if !ok || asString(reply["_type"]) != "noop" || old.Session != gateway.Session {
		c.networkAPI.Withdraw()
	}
}

// VerifyNetworkLAN requests bounded independent evidence after a complete,
// fresh source poll. It rechecks current pair, session liveness, and exact
// source generation after network I/O. It never relies on a noop as LAN proof.
func (c *Client) VerifyNetworkLAN(ctx context.Context, sample telemetry.Snapshot) bool {
	if c.networkAPI == nil {
		return false
	}
	gateway := c.state.Current()
	peer, ok := c.nativePeer(gateway)
	now := time.Now()
	if !ok || !c.apiSession.valid(now, gateway, peer) || !freshLAN(sample, now) {
		c.networkAPI.Withdraw()
		return false
	}
	if !c.networkAPI.Verify(ctx, gateway, peer, sample) {
		return false
	}
	return c.NetworkLANVerified(time.Now(), sample)
}

// NetworkLANVerified is an immediate pre-sample/pre-render gate. The caller
// must reset its optional delta baseline whenever this returns false.
func (c *Client) NetworkLANVerified(now time.Time, sample telemetry.Snapshot) bool {
	if c.networkAPI == nil {
		return false
	}
	gateway := c.state.Current()
	peer, ok := c.nativePeer(gateway)
	current := c.snapshot(now)
	if !ok || !c.apiSession.valid(now, gateway, peer) || !freshLAN(sample, now) || !freshLAN(current, now) ||
		current.ObservedAt != sample.ObservedAt || current.LANAssociation != sample.LANAssociation {
		c.networkAPI.Withdraw()
		return false
	}
	return c.networkAPI.Verified(now, gateway, peer, sample)
}

// NetworkLANSessionGeneration identifies an authenticated session epoch for
// the ephemeral delta baseline; it contains no credential or identity data.
func (c *Client) NetworkLANSessionGeneration(now time.Time) uint64 {
	if c.networkAPI == nil {
		return 0
	}
	g := c.state.Current()
	p, ok := c.nativePeer(g)
	if !ok {
		return 0
	}
	return c.apiSession.generation(now, g, p)
}

// ConfigureObservedAccounting installs a fresh-only callback on the bound
// gateway. It never runs on the companion or before adopted authentication.
func (c *Client) ConfigureObservedAccounting(rows func(time.Time, telemetry.Snapshot) []telemetry.ConntrackTotal, wait func(context.Context, time.Duration)) error {
	if c.networkAPI == nil || rows == nil || wait == nil || c.observedAccounting != nil {
		return errNetworkProof
	}
	c.observedAccounting = rows
	c.observedAccountingWait = wait
	return nil
}

// NetworkLANCounterScope is a stable in-memory identity for the currently
// verified pair/config/site/network, not a liveness or authorization token.
func (c *Client) NetworkLANCounterScope() uint64 {
	if c.networkAPI == nil {
		return 0
	}
	return c.networkAPI.ScopeEpoch()
}

// ConfigureGatewayAccountingOwnership is used only by compact sources sharing
// a topology coordinator. It filters just before rendering, after proof and
// fresh counter sampling, and keeps reservations until an exact acknowledged
// table (including an empty withdrawal) has been sent.
func (c *Client) ConfigureGatewayAccountingOwnership(prepare func(time.Time, telemetry.Snapshot, []telemetry.ConntrackTotal) ([]telemetry.ConntrackTotal, func(bool))) error {
	if c.observedAccounting == nil || c.gatewayAccountingPrepare != nil || prepare == nil {
		return errNetworkProof
	}
	c.gatewayAccountingPrepare = prepare
	return nil
}
