package agentcarrier

import (
	"bytes"
	"context"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/adnlpath"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// Deliver returns handled only after a valid, current peer receipt. Any other
// result requires the caller to deposit the same durable bytes at relays.
func (d *Direct) Deliver(ctx context.Context, peer string, rawHint, envelope []byte) (bool, agenttransport.ReceiptOutcome, error) {
	if !d.c.Enabled {
		return false, 0, nil
	}
	h, err := agentpacketseal.ParseEnvelope(envelope)
	if err != nil || h.RecipientAgentID != peer || len(envelope) > adnlpath.MaxEnvelope {
		return false, 0, ErrRefused
	}
	d.mu.Lock()
	p := d.peers[peer]
	now := d.c.Clock.Now()
	if p == nil || p.state != DirectActive {
		d.mu.Unlock()
		d.Consider(peer, rawHint, true)
		return false, 0, nil
	}
	if !d.localValid(p, peer, now) || h.ExpiresAtUnix <= uint64(max(now.Unix(), 0)) {
		close := d.failLocked(p, false)
		d.mu.Unlock()
		d.retireChannel(close)
		return false, 0, ErrUnavailable
	}
	token, ch, binding := p.serial, p.channel, p.binding
	delegation := bytes.Clone(p.delegation)
	d.mu.Unlock()
	budget := directBudget(len(envelope))
	call, cancel := d.budget(ctx, budget)
	defer cancel()
	deadline := now.Add(budget)
	// A fresh hint must still name this exact binding; a removed direct entry
	// or key rotation cannot be hidden by a cached channel.
	hint, err := d.c.Verifier.VerifyHint(call, rawHint, d.c.HintPolicy)
	validEntry := false
	if err == nil && hint.Record.Hint.Delegation.AgentID() == peer {
		for _, entry := range hint.Record.Hint.Direct {
			validEntry = validEntry || (entry.Kind == 1 && adnlpath.Key(entry.ADNLID) == binding.Peer)
		}
	}
	if err != nil || !validEntry {
		d.mu.Lock()
		p = d.peers[peer]
		var close adnlpath.Channel
		if p != nil && p.serial == token {
			close = d.failLocked(p, false)
		}
		d.mu.Unlock()
		d.retireChannel(close)
		return false, 0, ErrNoRoute
	}
	now = d.c.Clock.Now()
	d.mu.Lock()
	p = d.peers[peer]
	usable := p != nil && p.serial == token && p.state == DirectActive && d.localValid(p, peer, now)
	d.mu.Unlock()
	if !usable || call.Err() != nil || !now.Before(deadline) || !now.Before(hint.FreshUntil) || uint64(max(now.Unix(), 0)) >= hint.Record.Hint.ExpiresAt {
		return false, 0, ErrUnavailable
	}
	wire := append([]byte(adnlpath.DeliverDomain), envelope...)
	answer, err := d.c.Driver.Send(call, ch, wire, budget, adnlpath.MaxAnswer)
	var receipt agenttransport.Receipt
	if err == nil && answer.Binding == binding {
		receipt, err = d.c.Verifier.VerifyReceipt(call, answer.Body, delegation, hint.Record.Hint.Delegation.AgentDigest, h.EnvelopeID)
	} else if err == nil {
		err = ErrRefused
	}
	now = d.c.Clock.Now()
	d.mu.Lock()
	p = d.peers[peer]
	if p == nil || p.serial != token || p.state != DirectActive {
		d.mu.Unlock()
		return false, 0, ErrUnavailable
	}
	if err == nil && (call.Err() != nil || !now.Before(deadline) || !now.Before(hint.FreshUntil) || uint64(max(now.Unix(), 0)) >= hint.Record.Hint.ExpiresAt || !d.localValid(p, peer, now)) {
		err = ErrUnavailable
	}
	if err != nil {
		p.deliverFailures++
		var close adnlpath.Channel
		if p.deliverFailures >= 2 {
			close = d.failLocked(p, true)
		}
		d.mu.Unlock()
		d.retireChannel(close)
		return false, 0, ErrUnavailable
	}
	p.deliverFailures = 0
	p.lastData = now
	d.mu.Unlock()
	d.signal()
	return true, receipt.Outcome, nil
}

func (d *Direct) handle(parent context.Context, in adnlpath.Incoming) {
	budget := DirectProbeTimeout
	if in.Transport == "rldp2" {
		budget = directBudget(max(0, len(in.Body)-len(adnlpath.DeliverDomain)))
	}
	if budget > 13*time.Second {
		budget = 13 * time.Second
	}
	ctx, cancel := d.budget(parent, budget)
	deadline := d.c.Clock.Now().Add(budget)
	defer cancel()
	var response []byte
	var err error
	if in.Transport == "adnl" {
		response, err = d.acceptHello(ctx, in)
		if err == nil {
			defer d.finishHello(ctx, in, response, deadline, false)
		}
	} else if in.Transport == "rldp2" {
		response, err = d.acceptDelivery(ctx, in)
	} else {
		err = ErrRefused
	}
	if err == nil {
		d.mu.Lock()
		valid := false
		for peer, p := range d.peers {
			if (p.state == DirectActive || in.Transport == "adnl" && p.answerPending && p.channel == in.Channel) && p.binding == in.Binding && d.localValid(p, peer, d.c.Clock.Now()) {
				valid = true
				break
			}
		}
		d.mu.Unlock()
		if !valid || ctx.Err() != nil || !d.c.Clock.Now().Before(deadline) {
			err = ErrUnavailable
		}
	}
	if err == nil {
		if answerErr := d.c.Driver.Answer(ctx, in.ID, response); answerErr == nil {
			if in.Transport == "adnl" {
				d.finishHello(ctx, in, response, deadline, true)
			}
			return
		}
	}
	// Discard is an IPC acknowledgement, not a network response. Strangers
	// and transient failures receive no signed or unsigned network answer.
	discard, cancelDiscard := d.budget(parent, DirectProbeTimeout)
	defer cancelDiscard()
	if discardErr := d.c.Driver.Discard(discard, in.ID); discardErr != nil {
		d.signal()
	}
}
func (d *Direct) acceptDelivery(ctx context.Context, in adnlpath.Incoming) ([]byte, error) {
	if !d.c.Enabled || in.Binding.Local != d.info.Local || len(in.Body) > adnlpath.MaxEnvelope+len(adnlpath.DeliverDomain) || !bytes.HasPrefix(in.Body, []byte(adnlpath.DeliverDomain)) {
		return nil, ErrRefused
	}
	d.mu.Lock()
	var peer string
	var p *directPeer
	for candidate, s := range d.peers {
		// Incoming handles are separate from dial handles for the same native
		// peer pair. Admission is bound to authenticated keys, not that handle.
		if s.state == DirectActive && s.binding == in.Binding {
			peer, p = candidate, s
			break
		}
	}
	now := d.c.Clock.Now()
	if p == nil || !d.localValid(p, peer, now) || p.inFlight >= 4 || d.inFlight >= 16 {
		d.mu.Unlock()
		return nil, ErrRefused
	}
	kept := p.requests[:0]
	for _, at := range p.requests {
		if now.Before(at) || now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	p.requests = kept
	if len(p.requests) >= 60 {
		d.mu.Unlock()
		return nil, ErrCapacity
	}
	p.requests = append(p.requests, now)
	p.inFlight++
	d.inFlight++
	token := p.serial
	d.mu.Unlock()
	defer func() { d.mu.Lock(); p.inFlight--; d.inFlight--; d.mu.Unlock() }()
	envelope := bytes.Clone(in.Body[len(adnlpath.DeliverDomain):])
	h, err := agentpacketseal.ParseEnvelope(envelope)
	if err != nil || h.RecipientAgentID != d.c.AgentID {
		return nil, ErrRefused
	}
	outcome, err := d.c.ReceiveEnvelope(ctx, peer, envelope)
	if err != nil {
		return nil, err
	}
	now = d.c.Clock.Now()
	d.mu.Lock()
	usable := p.serial == token && p.state == DirectActive && d.localValid(p, peer, now)
	d.mu.Unlock()
	if !usable || ctx.Err() != nil || now.Unix() <= 0 {
		return nil, ErrUnavailable
	}
	receipt, err := d.c.Signer.SignDirectReceipt(ctx, agenttransport.Receipt{RecipientAgent: d.own.AgentDigest, EnvelopeID: h.EnvelopeID, Outcome: outcome, ReceivedAt: uint64(now.Unix())})
	if err != nil {
		return nil, err
	}
	d.mu.Lock()
	usable = p.serial == token && p.state == DirectActive && d.localValid(p, peer, d.c.Clock.Now())
	if usable && ctx.Err() == nil {
		p.lastData = d.c.Clock.Now()
	}
	d.mu.Unlock()
	if !usable || ctx.Err() != nil {
		return nil, ErrUnavailable
	}
	return receipt.Encode()
}
