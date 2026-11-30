package agentcarrier

import (
	"bytes"
	"context"
	"errors"
	"math"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
)

func directSettled(r delivery) bool {
	return len(r.Generations) > 0 && r.Generations[len(r.Generations)-1].DirectOutcome != 0
}

// tryDirect uses the outbox's persisted seal. Ambiguity never creates a new
// envelope; the caller immediately runs normal relay carriage with those bytes.
func (l *Lane) tryDirect(ctx context.Context, id string, route Route) error {
	if l.direct == nil {
		return nil
	}
	if err := l.out.lock(ctx); err != nil {
		return err
	}
	defer l.out.unlock()
	r, err := l.readDelivery(deliveryName(id))
	if err != nil {
		return err
	}
	if r.State == "complete" || r.State == "abandoned" || directSettled(r) {
		return nil
	}
	p, err := packet(r.Packet)
	if err != nil {
		return ErrStorage
	}
	if l.direct.Snapshot(p.RecipientAgentID).State != DirectActive {
		l.direct.Consider(p.RecipientAgentID, route.HintRecord, true)
		return nil
	}
	resolved, err := l.verifiedRoute(ctx, p.RecipientAgentID, route)
	if err != nil {
		return err
	}
	now, err := l.now()
	if err != nil {
		return err
	}
	if now >= r.Deadline {
		return ErrExpired
	}
	route.CardPacket = resolved.Card
	if len(r.Generations) == 0 {
		if err = l.seal(&r, route, resolved.Key, now); err != nil {
			return err
		}
	}
	g := &r.Generations[len(r.Generations)-1]
	h, err := agentpacketseal.ParseEnvelope(g.Envelope)
	if err != nil {
		return ErrStorage
	}
	key, card, err := l.verifyCard(ctx, g.Card)
	if err != nil || key.AgentID != p.RecipientAgentID || key.KeyID != h.RecipientKeyID || agentpacketseal.CheckKeyCardTime(card, l.config.Now()) != nil || h.ExpiresAtUnix <= now || g.Stopped {
		return nil
	}
	if g.DirectAttempts == math.MaxUint32 {
		return ErrCapacity
	}
	g.DirectAttempts++
	g.Hint = bytes.Clone(route.HintRecord)
	if err = l.disk.write(deliveryName(id), r); err != nil {
		return err
	}
	// The last potentially blocking application/card checks precede the direct
	// manager's own local freshness and contact checks immediately before send.
	if err = resolved.validAt(l.config.Now()); err != nil {
		return err
	}
	if _, _, err = l.verifyCard(ctx, g.Card); err != nil {
		return err
	}
	if l.config.VerifyDeliveryCard != nil {
		if err = l.config.VerifyDeliveryCard(ctx, p, g.Card); err != nil {
			return err
		}
	}
	if err = resolved.validAt(l.config.Now()); err != nil {
		return err
	}
	handled, outcome, sendErr := l.direct.Deliver(ctx, p.RecipientAgentID, route.HintRecord, g.Envelope)
	if !handled {
		if ctx.Err() != nil {
			return ctx.Err()
		}
		return nil
	}
	if sendErr != nil {
		return errors.Join(ErrUnavailable, sendErr)
	}
	g.DirectOutcome = outcome
	r.State = "carried"
	r.Code = ""
	return l.disk.write(deliveryName(id), r)
}
