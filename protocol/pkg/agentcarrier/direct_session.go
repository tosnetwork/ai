package agentcarrier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/adnlpath"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

func (d *Direct) exchangeHello(ctx context.Context, peer string, channel adnlpath.Channel, binding adnlpath.Binding, expected []byte, deadline time.Time) (agenttransport.Hello, time.Time, time.Time, error) {
	var zero agenttransport.Hello
	_, ownFresh, err := d.c.Verifier.VerifyDelegationUntil(ctx, d.c.Delegation, agenttransport.Direct)
	if err != nil {
		return zero, time.Time{}, time.Time{}, err
	}
	nonce, err := d.nonce()
	if err != nil {
		return zero, time.Time{}, time.Time{}, err
	}
	now := d.c.Clock.Now()
	if ctx.Err() != nil || !now.Before(deadline) || !now.Before(ownFresh) || now.Unix() <= 0 || !d.c.AdmittedContact(peer) {
		return zero, time.Time{}, time.Time{}, ErrUnavailable
	}
	hello, err := d.c.Signer.SignDirectHello(ctx, agenttransport.Hello{Role: agenttransport.HelloInitiator, Delegation: d.own, LocalADNL: [32]byte(binding.Local), PeerADNL: [32]byte(binding.Peer), InitiatorNonce: nonce, IssuedAt: uint64(now.Unix())})
	if err != nil {
		return zero, time.Time{}, time.Time{}, err
	}
	wire, err := hello.Encode()
	if err != nil {
		return zero, time.Time{}, time.Time{}, err
	}
	if ctx.Err() != nil || !d.c.Clock.Now().Before(deadline) {
		return zero, time.Time{}, time.Time{}, ErrUnavailable
	}
	// The hello query reports authenticated public keys. No pre-hello ping is
	// possible: the responder has not chosen this peer until it answers.
	answer, err := d.c.Driver.Query(ctx, channel, wire, DirectProbeTimeout, agenttransport.HelloSize)
	if err != nil {
		return zero, time.Time{}, time.Time{}, err
	}
	if answer.Binding != binding {
		return zero, time.Time{}, time.Time{}, ErrRefused
	}
	remote, err := d.c.Verifier.VerifyHello(ctx, answer.Body, agenttransport.HelloExpectation{Role: agenttransport.HelloResponder, LocalADNL: [32]byte(binding.Local), PeerADNL: [32]byte(binding.Peer), ExpectedAgent: peer, InitiatorNonce: nonce, AdmittedContact: d.c.AdmittedContact})
	if err != nil {
		return zero, time.Time{}, time.Time{}, err
	}
	encoded, err := remote.Delegation.Encode()
	if err != nil || !bytes.Equal(encoded, expected) {
		return zero, time.Time{}, time.Time{}, ErrRefused
	}
	_, fresh, err := d.c.Verifier.VerifyDelegationUntil(ctx, encoded, agenttransport.Direct)
	if err != nil {
		return zero, time.Time{}, time.Time{}, err
	}
	now = d.c.Clock.Now()
	if ctx.Err() != nil || !now.Before(deadline) || !now.Before(fresh) || !now.Before(ownFresh) || now.Unix() <= 0 || uint64(now.Unix()) >= remote.Delegation.NotAfter || !d.c.AdmittedContact(peer) {
		return zero, time.Time{}, time.Time{}, ErrUnavailable
	}
	return remote, fresh, ownFresh, nil
}

func (d *Direct) probe(ctx context.Context, peer string, raw []byte, entry agenttransport.DirectEntry, token uint64) {
	d.mu.Lock()
	deadline := d.c.Clock.Now().Add(DirectProbeTimeout)
	if p := d.peers[peer]; p != nil && !p.probeUntil.IsZero() {
		deadline = p.probeUntil
	}
	d.mu.Unlock()
	var channel adnlpath.Channel
	success := false
	defer func() {
		if success {
			return
		}
		d.mu.Lock()
		if p := d.peers[peer]; p != nil && p.serial == token && p.state == DirectProbing {
			d.failLocked(p, true)
		}
		d.mu.Unlock()
		if channel != (adnlpath.Channel{}) {
			if err := d.closeChannel(channel); err != nil {
				d.signal()
			}
		}
	}()
	hint, err := d.c.Verifier.VerifyHint(ctx, raw, d.c.HintPolicy)
	if err != nil || hint.Record.Hint.Delegation.AgentID() != peer || len(hint.Record.Hint.Direct) == 0 || hint.Record.Hint.Direct[0] != entry {
		return
	}
	if ctx.Err() != nil || !d.c.Clock.Now().Before(deadline) {
		return
	}
	channel, err = d.c.Driver.Dial(ctx, adnlpath.Address{Peer: adnlpath.Key(entry.ADNLID), IPv4: entry.IPv4, Port: entry.Port})
	if err != nil || ctx.Err() != nil || !d.c.Clock.Now().Before(deadline) {
		return
	}
	expected, err := hint.Record.Hint.Delegation.Encode()
	if err != nil {
		return
	}
	binding := adnlpath.Binding{Local: d.info.Local, Peer: adnlpath.Key(entry.ADNLID)}
	remote, fresh, ownFresh, err := d.exchangeHello(ctx, peer, channel, binding, expected, deadline)
	if err != nil {
		return
	}
	now := d.c.Clock.Now()
	if !now.Before(hint.FreshUntil) || now.Unix() <= 0 || uint64(now.Unix()) >= hint.Record.Hint.ExpiresAt {
		return
	}
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.peers[peer]
	if d.closed || p == nil || p.serial != token || p.state != DirectProbing {
		return
	}
	p.state, p.channel, p.binding, p.initiator = DirectActive, channel, binding, d.info.Local
	p.delegation, p.fresh, p.until = expected, minTime(fresh, hint.FreshUntil), min(remote.Delegation.NotAfter, hint.Record.Hint.ExpiresAt)
	p.lastData, p.lastPing, p.verified = now, now, now
	p.failures, p.deliverFailures, p.misses, p.reset = 0, 0, 0, false
	p.cancel = nil
	d.ownFresh = ownFresh
	success = true
	d.signal()
}
func minTime(a, b time.Time) time.Time {
	if a.Before(b) {
		return a
	}
	return b
}

func (d *Direct) acceptHello(ctx context.Context, in adnlpath.Incoming) ([]byte, error) {
	if !d.c.Enabled || !d.info.IPv4Egress || in.Transport != "adnl" || in.Binding.Local != d.info.Local || in.Binding.Peer == d.info.Local || len(in.Body) != agenttransport.HelloSize {
		return nil, ErrRefused
	}
	decoded, err := agenttransport.DecodeHello(in.Body)
	if err != nil || !d.c.AdmittedContact(decoded.Delegation.AgentID()) {
		return nil, ErrRefused
	}
	peer := decoded.Delegation.AgentID()
	h, err := d.c.Verifier.VerifyHello(ctx, in.Body, agenttransport.HelloExpectation{Role: agenttransport.HelloInitiator, LocalADNL: [32]byte(in.Binding.Local), PeerADNL: [32]byte(in.Binding.Peer), ExpectedAgent: peer, AdmittedContact: d.c.AdmittedContact})
	if err != nil {
		return nil, ErrRefused
	}
	raw, err := h.Delegation.Encode()
	if err != nil {
		return nil, ErrRefused
	}
	_, fresh, err := d.c.Verifier.VerifyDelegationUntil(ctx, raw, agenttransport.Direct)
	if err != nil {
		return nil, ErrRefused
	}
	_, ownFresh, err := d.c.Verifier.VerifyDelegationUntil(ctx, d.c.Delegation, agenttransport.Direct)
	if err != nil {
		return nil, ErrRefused
	}
	nonce, err := d.nonce()
	if err != nil {
		return nil, err
	}
	now := d.c.Clock.Now()
	if now.Unix() <= 0 {
		return nil, ErrConfig
	}
	response, err := d.c.Signer.SignDirectHello(ctx, agenttransport.Hello{Role: agenttransport.HelloResponder, Delegation: d.own, LocalADNL: [32]byte(d.info.Local), PeerADNL: [32]byte(in.Binding.Peer), InitiatorNonce: h.InitiatorNonce, ResponderNonce: nonce, IssuedAt: uint64(now.Unix())})
	if err != nil {
		return nil, ErrRefused
	}
	wire, err := response.Encode()
	if err != nil {
		return nil, err
	}
	now = d.c.Clock.Now()
	if ctx.Err() != nil || !now.Before(fresh) || !now.Before(ownFresh) || uint64(now.Unix()) >= h.Delegation.NotAfter || !d.c.AdmittedContact(peer) {
		return nil, ErrRefused
	}
	d.mu.Lock()
	p := d.peers[peer]
	if d.closed {
		d.mu.Unlock()
		return nil, ErrUnavailable
	}
	if p == nil {
		if len(d.peers) >= MaxDirectPeers || d.activeCount() >= MaxDirectSessions {
			d.mu.Unlock()
			return nil, ErrCapacity
		}
		p = &directPeer{state: DirectRelay}
		d.peers[peer] = p
	}
	// During crossed probes, only the smaller initiator survives. An unrelated
	// active session is replaced only by the same or smaller initiator.
	if (p.state == DirectProbing && !p.answerPending && bytes.Compare(d.info.Local[:], in.Binding.Peer[:]) < 0) || ((p.state == DirectActive || p.answerPending) && bytes.Compare(p.initiator[:], in.Binding.Peer[:]) < 0) {
		d.mu.Unlock()
		return nil, ErrRefused
	}
	if p.state != DirectActive && p.state != DirectProbing && d.activeCount() >= MaxDirectSessions {
		d.mu.Unlock()
		return nil, ErrCapacity
	}
	old := p.channel
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.serial++
	p.state, p.channel, p.binding, p.initiator = DirectProbing, in.Channel, in.Binding, in.Binding.Peer
	p.answerPending = true
	p.answerHash = sha256.Sum256(wire)
	p.delegation, p.fresh, p.until = raw, fresh, h.Delegation.NotAfter
	p.lastData, p.lastPing, p.verified = now, now, now
	p.failures, p.misses, p.deliverFailures, p.reset = 0, 0, 0, false
	d.ownFresh = ownFresh
	d.mu.Unlock()
	if old != (adnlpath.Channel{}) && old != in.Channel {
		if err := d.closeChannel(old); err != nil {
			d.signal()
		}
	}
	d.signal()
	return wire, nil
}

// Admission is committed only after the sidecar accepted the hello answer.
// A failed or stale answer cannot leave a usable incoming direct session.
func (d *Direct) finishHello(ctx context.Context, in adnlpath.Incoming, wire []byte, deadline time.Time, answered bool) bool {
	hash := sha256.Sum256(wire)
	d.mu.Lock()
	for peer, p := range d.peers {
		if p.answerPending && p.channel == in.Channel && p.binding == in.Binding && p.answerHash == hash {
			if answered && ctx.Err() == nil && d.c.Clock.Now().Before(deadline) && d.localValid(p, peer, d.c.Clock.Now()) {
				p.state = DirectActive
				p.answerPending = false
				p.answerHash = [32]byte{}
				d.mu.Unlock()
				d.signal()
				return true
			}
			ch := d.failLocked(p, false)
			d.mu.Unlock()
			d.retireChannel(ch)
			return false
		}
	}
	d.mu.Unlock()
	return false
}

// Tick performs due maintenance. It never holds the session mutex across I/O.
func (d *Direct) Tick(ctx context.Context) error {
	if !d.c.Enabled {
		return nil
	}
	d.mu.Lock()
	peers := make([]string, 0, len(d.peers))
	for peer, p := range d.peers {
		if p.state == DirectCooldown && !d.c.Clock.Now().Before(p.cooldown) {
			p.state = DirectRelay
		}
		if p.state == DirectActive {
			peers = append(peers, peer)
		}
	}
	d.mu.Unlock()
	// One stalled peer must not consume every other session's keepalive slot.
	// The active-session cap bounds this fanout to 64 workers.
	results := make(chan error, len(peers))
	for _, peer := range peers {
		go func() { results <- d.tickPeer(ctx, peer) }()
	}
	var result error
	for range peers {
		result = errors.Join(result, <-results)
	}
	return result
}
func (d *Direct) tickPeer(ctx context.Context, peer string) error {
	d.mu.Lock()
	p := d.peers[peer]
	now := d.c.Clock.Now()
	if p != nil && p.state == DirectCooldown && !now.Before(p.cooldown) {
		p.state = DirectRelay
	}
	if p == nil || p.state != DirectActive || p.busy || d.closed {
		d.mu.Unlock()
		return nil
	}
	if !d.localValid(p, peer, now) || now.Sub(p.lastData) >= DirectIdle {
		ch := d.failLocked(p, false)
		d.mu.Unlock()
		return d.closeChannel(ch)
	}
	refresh := now.Sub(p.verified) >= DirectRefresh
	ping := now.Sub(p.lastPing) >= DirectKeepalive
	if !refresh && !ping {
		d.mu.Unlock()
		return nil
	}
	p.busy = true
	started := now
	token, ch, binding := p.serial, p.channel, p.binding
	delegation := bytes.Clone(p.delegation)
	d.mu.Unlock()
	call, cancel := d.budget(ctx, DirectProbeTimeout)
	defer cancel()
	var err error
	var fresh, ownFresh time.Time
	if refresh {
		_, fresh, err = d.c.Verifier.VerifyDelegationUntil(call, delegation, agenttransport.Direct)
		if err == nil {
			_, ownFresh, err = d.c.Verifier.VerifyDelegationUntil(call, d.c.Delegation, agenttransport.Direct)
		}
		if err != nil {
			d.mu.Lock()
			p = d.peers[peer]
			if p != nil && p.serial == token {
				p.revoked = p.hint
				close := d.failLocked(p, false)
				d.mu.Unlock()
				return errors.Join(ErrPeerRevoked, d.closeChannel(close))
			}
			d.mu.Unlock()
			return ErrUnavailable
		}
	}
	if ping {
		var seen adnlpath.Binding
		seen, err = d.c.Driver.Ping(call, ch, DirectProbeTimeout)
		if seen != binding && err == nil {
			err = ErrRefused
		}
	}
	d.mu.Lock()
	p = d.peers[peer]
	if p == nil || p.serial != token || p.state != DirectActive {
		d.mu.Unlock()
		return nil
	}
	p.busy = false
	now = d.c.Clock.Now()
	if call.Err() != nil {
		err = ErrUnavailable
	}
	if refresh && err == nil {
		p.fresh = fresh
		p.verified = now
		d.ownFresh = ownFresh
	}
	if !d.localValid(p, peer, now) {
		close := d.failLocked(p, false)
		d.mu.Unlock()
		return d.closeChannel(close)
	}
	if ping {
		p.lastPing = started
		if err == nil {
			p.misses, p.reset = 0, false
		} else {
			p.misses++
		}
	}
	if p.misses < 2 {
		d.mu.Unlock()
		return err
	}
	if p.reset {
		close := d.failLocked(p, true)
		d.mu.Unlock()
		return errors.Join(err, d.closeChannel(close))
	}
	p.reset = true
	p.misses = 0
	if p.initiator != d.info.Local {
		d.mu.Unlock()
		return err
	}
	p.busy = true
	d.mu.Unlock()
	resetCtx, stop := d.budget(ctx, DirectProbeTimeout)
	defer stop()
	resetDeadline := d.c.Clock.Now().Add(DirectProbeTimeout)
	seen, resetErr := d.c.Driver.Reset(resetCtx, ch, DirectProbeTimeout)
	var reFresh, reOwnFresh time.Time
	if resetErr == nil && seen == binding {
		_, reFresh, reOwnFresh, resetErr = d.exchangeHello(resetCtx, peer, ch, binding, delegation, resetDeadline)
	}
	d.mu.Lock()
	p = d.peers[peer]
	if p != nil && p.serial == token {
		p.busy = false
		if resetErr != nil || seen != binding || resetCtx.Err() != nil || !d.localValid(p, peer, d.c.Clock.Now()) {
			close := d.failLocked(p, true)
			d.mu.Unlock()
			return errors.Join(ErrUnavailable, d.closeChannel(close))
		}
		p.fresh = reFresh
		p.verified = d.c.Clock.Now()
		p.lastPing = d.c.Clock.Now()
		d.ownFresh = reOwnFresh
	}
	d.mu.Unlock()
	return nil
}
