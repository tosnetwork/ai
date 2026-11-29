package agentcarrier

import (
	"context"
	"encoding/hex"
	"errors"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// commitEnvelope is shared by relay and direct delivery. The application owns
// durable packet replay/admission; nil Store means its inbox write is durable.
func (l *Lane) commitEnvelope(ctx context.Context, raw []byte, expires uint64, expectedSender string) (agenttransport.ReceiptOutcome, error) {
	if err := l.inbox.lock(ctx); err != nil {
		return 0, err
	}
	defer l.inbox.unlock()
	p, err := packet(raw)
	if err == nil && (p.RecipientAgentID != l.config.AgentID || expectedSender != "" && p.SenderAgentID != expectedSender) {
		err = ErrRefused
	}
	if err == nil {
		err = l.config.VerifyPacket(ctx, p)
	}
	if err == nil {
		now, timeErr := l.now()
		if timeErr != nil {
			return 0, timeErr
		}
		if now >= expires {
			err = ErrRefused
		}
	}
	if errors.Is(err, ErrRefused) {
		return agenttransport.ReceiptRefused, nil
	}
	if err != nil {
		return 0, ErrUnavailable
	}
	if expectedSender != "" && l.direct != nil && !l.direct.receivable(expectedSender) {
		return 0, ErrUnavailable
	}
	// The inbox callback also applies receiver frame/admission bounds before
	// storage. Its explicit refusal is permanent; actual write failures are not.
	err = l.config.Store(ctx, raw)
	if errors.Is(err, ErrRefused) {
		return agenttransport.ReceiptRefused, nil
	}
	if err != nil {
		return 0, ErrUnavailable
	}
	return agenttransport.ReceiptStored, nil
}
func (l *Lane) receiveDirect(ctx context.Context, peer string, raw []byte) (agenttransport.ReceiptOutcome, error) {
	h, err := agentpacketseal.ParseEnvelope(raw)
	now, timeErr := l.now()
	if err != nil || timeErr != nil || h.RecipientAgentID != l.config.AgentID || h.ExpiresAtUnix <= now {
		return 0, ErrRefused
	}
	id := hex.EncodeToString(h.EnvelopeID[:])
	if mem, ok := l.recalled(l.settled, id, now); ok {
		if mem.Outcome == agenttransport.ReceiptRefused {
			return mem.Outcome, nil
		}
		return agenttransport.ReceiptDuplicate, nil
	}
	held, err := l.keysForPoll(ctx)
	if err != nil {
		return 0, err
	}
	key, ok := held[h.RecipientKeyID]
	if !ok {
		return 0, ErrUnavailable
	}
	opened, err := agentpacketseal.Open(key, raw)
	if err != nil {
		return 0, ErrRefused
	}
	outcome, err := l.commitEnvelope(ctx, opened.PacketJSON, h.ExpiresAtUnix, peer)
	if err != nil {
		return 0, err
	}
	l.remember(l.settled, id, opened.AckSecret, h.ExpiresAtUnix, now, outcome)
	return outcome, nil
}
