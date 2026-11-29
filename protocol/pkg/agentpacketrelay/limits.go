package agentpacketrelay

import (
	"errors"
	"fmt"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"net/netip"
	"time"
)

type agentDigest = [agentpacketseal.AgentDigestSize]byte

// entryKey names one stored envelope or tombstone: the recipient mailbox and
// the envelope ID. Keys are per mailbox, so a deposit under one mailbox can
// never occupy, shadow or refuse an ID in another.
type entryKey struct {
	agent agentDigest
	id    [32]byte
}

// Limits are the operator's resource bounds. Every field is required: there
// is no unlimited default, and no value may exceed the protocol ceiling.
type Limits struct {
	// PerRecipientMaxEnvelopes is at most MaxPerRecipientEnvelopes.
	PerRecipientMaxEnvelopes int
	// PerRecipientMaxBytes is at most MaxPerRecipientBytes.
	PerRecipientMaxBytes int64
	// PerClientRecipientMaxEnvelopes is at most
	// MaxPerClientRecipientEnvelopes.
	PerClientRecipientMaxEnvelopes int
	// GlobalMaxEntries bounds stored envelopes plus held tombstones.
	GlobalMaxEntries int
	// GlobalMaxBytes bounds the stored envelope bytes.
	GlobalMaxBytes int64
	// TTL is the retention after receipt, at most MaxTTL.
	TTL time.Duration
}

// DefaultLimits returns the protocol ceilings with the given global bounds.
func DefaultLimits(globalMaxEntries int, globalMaxBytes int64) Limits {
	return Limits{
		PerRecipientMaxEnvelopes: MaxPerRecipientEnvelopes, PerRecipientMaxBytes: MaxPerRecipientBytes,
		PerClientRecipientMaxEnvelopes: MaxPerClientRecipientEnvelopes,
		GlobalMaxEntries:               globalMaxEntries, GlobalMaxBytes: globalMaxBytes, TTL: MaxTTL,
	}
}

// Validate checks every bound.
func (l Limits) Validate() error {
	switch {
	case l.PerRecipientMaxEnvelopes <= 0 || l.PerRecipientMaxEnvelopes > MaxPerRecipientEnvelopes:
		return fmt.Errorf("per-recipient envelope limit must be in 1..%d", MaxPerRecipientEnvelopes)
	case l.PerRecipientMaxBytes < MaxEnvelopeBytes || l.PerRecipientMaxBytes > MaxPerRecipientBytes:
		return fmt.Errorf("per-recipient byte limit must be in %d..%d", MaxEnvelopeBytes, MaxPerRecipientBytes)
	case l.PerClientRecipientMaxEnvelopes <= 0 || l.PerClientRecipientMaxEnvelopes > MaxPerClientRecipientEnvelopes:
		return fmt.Errorf("per-(client, recipient) envelope limit must be in 1..%d", MaxPerClientRecipientEnvelopes)
	case l.GlobalMaxEntries <= 0:
		return errors.New("a global entry limit is required")
	case l.GlobalMaxBytes < MaxEnvelopeBytes:
		return fmt.Errorf("a global byte limit of at least %d is required", MaxEnvelopeBytes)
	case l.TTL < time.Second || l.TTL > MaxTTL || l.TTL%time.Second != 0:
		return fmt.Errorf("TTL must be whole seconds in 1s..%s", MaxTTL)
	}
	return nil
}

// Store outcomes.
var (
	// ErrStoreUnavailable is a persistence failure or a closed store.
	ErrStoreUnavailable = errors.New("agentpacketrelay: store unavailable")
	errStoreCorrupt     = errors.New("agentpacketrelay: store state is corrupt")
)

// depositStatus is the store's answer to a deposit.
type depositStatus int

const (
	depositCreated depositStatus = iota + 1
	depositDuplicate
	depositGone
	depositConflict
	depositQuota
)

// ackStatus is the store's answer to an acknowledgement.
type ackStatus int

const (
	ackDeleted ackStatus = iota + 1
	ackTombstone
	ackNotFound
)

type depositInput struct {
	header   agentpacketseal.Header
	envelope []byte
	client   netip.Addr
	now      uint64
	expires  uint64
}
