// Package agentpacketrelay provides the authenticated V2 encrypted-envelope relay.
// It neither decrypts envelopes nor authorizes the carried business action.
package agentpacketrelay

import (
	"encoding/hex"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"time"
)

// Error codes. Each HTTP status the relay answers with an error body has
// exactly one code.
const (
	CodeInvalidRequest     = "invalid_request"
	CodeForbidden          = "forbidden"
	CodeNotFound           = "not_found"
	CodeMethodNotAllowed   = "method_not_allowed"
	CodeRequestTimeout     = "request_timeout"
	CodeConflict           = "conflict"
	CodeGone               = "gone"
	CodeTooLarge           = "too_large"
	CodeExpiryOutOfBounds  = "expiry_out_of_bounds"
	CodeRateLimited        = "rate_limited"
	CodeQuotaExhausted     = "quota_exhausted"
	CodeUnavailable        = "unavailable"
	ContentTypeEnvelope    = "application/octet-stream"
	ContentTypeJSON        = "application/json"
	statusInsufficientSave = 507
)

// codeForStatus is the fixed error code of every error status.
var codeForStatus = map[int]string{
	400:                    CodeInvalidRequest,
	403:                    CodeForbidden,
	404:                    CodeNotFound,
	405:                    CodeMethodNotAllowed,
	408:                    CodeRequestTimeout,
	409:                    CodeConflict,
	410:                    CodeGone,
	413:                    CodeTooLarge,
	422:                    CodeExpiryOutOfBounds,
	429:                    CodeRateLimited,
	statusInsufficientSave: CodeQuotaExhausted,
	503:                    CodeUnavailable,
}

// Envelope and quota bounds that no operator setting can raise.
const (
	// MaxEnvelopeBytes bounds one deposited envelope.
	MaxEnvelopeBytes = agentpacketseal.MaxEnvelopeBytes
	// MaxTTL is the longest an envelope is retained after receipt.
	MaxTTL = 24 * time.Hour
	// ExpirySkew is the clock tolerance on a deposited expires_at_unix
	// beyond MaxTTL.
	ExpirySkew = 5 * time.Minute
	// MaxPerRecipientEnvelopes is the per-recipient count quota ceiling and
	// the largest mailbox listing.
	MaxPerRecipientEnvelopes = 256
	// MaxPerRecipientBytes is the per-recipient byte quota ceiling.
	MaxPerRecipientBytes = 16 << 20
	// MaxPerClientRecipientEnvelopes is the per (client address, recipient)
	// count quota ceiling.
	MaxPerClientRecipientEnvelopes = 64
	// MaxResponseBytes bounds every response body except a downloaded
	// envelope.
	MaxResponseBytes = 64 << 10
	// MinEnvelopeBytes is the smallest envelope ParseEnvelope accepts: the
	// header, the encapsulated key, an 80-byte wrapper around a one-byte
	// packet, and the tag.
	MinEnvelopeBytes = agentpacketseal.EnvelopeHeaderSize + agentpacketseal.EncapsulatedKeySize +
		agentpacketseal.PlaintextHeaderSize + 1 + agentpacketseal.TagSize
)

// parseEnvelopeIDText parses the strict 64-lowercase-hex form of a non-zero
// envelope ID.
func parseEnvelopeIDText(value string) ([32]byte, bool) {
	var id [32]byte
	if len(value) != 64 {
		return id, false
	}
	for index := 0; index < len(value); index++ {
		c := value[index]
		if (c < '0' || c > '9') && (c < 'a' || c > 'f') {
			return id, false
		}
	}
	if _, err := hex.Decode(id[:], []byte(value)); err != nil || id == ([32]byte{}) {
		return [32]byte{}, false
	}
	return id, true
}

// parseAgentText parses the strict agent_<64 lowercase hex> form of a
// non-zero Agent ID.
func parseAgentText(value string) ([agentpacketseal.AgentDigestSize]byte, bool) {
	digest, err := agentpacketseal.AgentDigest(value)
	if err != nil || digest == ([agentpacketseal.AgentDigestSize]byte{}) {
		return [agentpacketseal.AgentDigestSize]byte{}, false
	}
	return digest, true
}
