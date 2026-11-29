// Package transport runs the in-process V2 chat lane.
package transport

import (
	"bytes"
	"errors"
	"github.com/tosnetwork/ai/messenger/internal/ids"
	"github.com/tosnetwork/ai/messenger/pkg/relayframe"
)

const (
	MaxRelayTTLSeconds     uint64 = 86400
	MaxPeerEnvelopes              = 24
	MaxPeerRoomEnvelopes          = 16
	MaxRoomCards                  = relayframe.MaxRosterEntries
	MaxRoomLifetimeSeconds uint64 = 30 * 24 * 60 * 60
	RoomEndSlackSeconds    uint64 = 3600
)

// Result is the answer class of one operation.
type Result string

const (
	// ResultCarried: a relay durably accepted the envelope (carry).
	// RelayTTLSeconds is then the smallest max_ttl_seconds that the relays of
	// the recipient's card advertise: how long the envelope is held at most.
	ResultCarried Result = "carried"
	// ResultRetry: nothing durable happened; try the same request again. A
	// builtin leaves the inbound envelope unacknowledged at the relay.
	ResultRetry Result = "retry"
	// ResultRefused: permanently refused with Code; an inbound envelope is
	// relay-acknowledged.
	ResultRefused Result = "refused"
	// ResultAck: the daemon has a durable result for a copy; AckFrame is the
	// kind-2 frame to send back and AckOutcome its outcome (deliver).
	ResultAck Result = "ack"
	// ResultAdmitted: an evidence frame from an admitted peer was committed;
	// the builtin may store the frame's card (deliver).
	ResultAdmitted Result = "admitted"
	// ResultIgnored: an evidence frame from a stranger, or an ack with
	// nothing left to settle. Nothing was written (deliver, delivery-ack).
	ResultIgnored Result = "ignored"
	// ResultApplied: a delivery ack settled or rescheduled a copy
	// (delivery-ack), or the room's card admissions changed (room-cards;
	// RefusedAgentIDs names the cards that did not verify and were skipped).
	ResultApplied Result = "applied"
	// ResultWithdrawn: the envelope under the key is withdrawn, or its
	// withdrawal is journaled and retried by the builtin (withdraw).
	ResultWithdrawn Result = "withdrawn"
)

// Code is a fixed refusal. Nothing a frame contains is repeated in it.
type Code string

const (
	CodeInvalidRequest        Code = "invalid-request"
	CodeFrameMalformed        Code = "frame-malformed"
	CodeRelayEvidenceTooLarge Code = "relay-evidence-too-large"
	CodeKindNotCarried        Code = "kind-not-carried"
	CodeSenderMismatch        Code = "sender-mismatch"
	CodeEvidenceRefused       Code = "evidence-refused"
	CodeNotAccepted           Code = "not-accepted"
	CodeNotAdmitted           Code = "not-admitted"
	CodeNoPeerCard            Code = "no-peer-card"
	CodePeerCap               Code = "peer-cap"
	CodePacketTooLarge        Code = "packet-too-large"
	// CodeOperationNotServedHere: the side does not serve the operation at
	// all; permanent, never retried (see NotServed).
	CodeOperationNotServedHere Code = "operation-not-served"
)

// Outcome is an in-process result. It has no wire encoding or schema.
type Outcome struct {
	Result          Result
	Code            Code
	AckFrameData    []byte
	AckOutcome      string
	RelayTTLSeconds uint64
	RefusedAgentIDs []string
}

// RoomCard is an authenticated room roster's card, checked again before use.
type RoomCard struct {
	AgentID string
	Card    []byte
}

func (r Outcome) AckFrame() ([]byte, error) {
	if len(r.AckFrameData) == 0 || len(r.AckFrameData) > relayframe.MaxFrameBytes {
		return nil, errors.New("invalid acknowledgement frame")
	}
	return bytes.Clone(r.AckFrameData), nil
}
func Retry() Outcome             { return Outcome{Result: ResultRetry} }
func Refusal(c Code) Outcome     { return Outcome{Result: ResultRefused, Code: c} }
func Carried(ttl uint64) Outcome { return Outcome{Result: ResultCarried, RelayTTLSeconds: ttl} }
func Withdrawn() Outcome         { return Outcome{Result: ResultWithdrawn} }

var ErrRelayTTL = errors.New("relay TTL is outside 1s..24h")

func ValidateRelayTTL(n uint64) error {
	if n == 0 || n > MaxRelayTTLSeconds {
		return ErrRelayTTL
	}
	return nil
}

// ValidateDelivery checks the daemon's internal delivery result for tests and
// callers that hand it to the inbound lane. No bytes are decoded as an API.
func ValidateDelivery(r Outcome) error {
	switch r.Result {
	case ResultAck:
		if _, e := r.AckFrame(); e != nil {
			return e
		}
		switch r.AckOutcome {
		case relayframe.OutcomeAccepted, relayframe.OutcomeDuplicate, relayframe.OutcomeHeld, relayframe.OutcomeRejected:
		default:
			return errors.New("invalid acknowledgement outcome")
		}
	case ResultAdmitted, ResultIgnored, ResultRetry, ResultRefused:
	default:
		return errors.New("invalid delivery result")
	}
	return nil
}
func ValidateRoomCards(room string, end uint64, cards []RoomCard) error {
	if !ids.Room.MatchString(room) || end == 0 || len(cards) == 0 || len(cards) > MaxRoomCards {
		return errors.New("invalid room card admission")
	}
	seen := map[string]bool{}
	for _, c := range cards {
		if !ids.Agent.MatchString(c.AgentID) || seen[c.AgentID] || len(c.Card) == 0 || len(c.Card) > relayframe.MaxCardBytes {
			return errors.New("invalid room card")
		}
		seen[c.AgentID] = true
	}
	return nil
}
func ValidateRoomForgets(room string, agents []string) error {
	if !ids.Room.MatchString(room) || len(agents) == 0 || len(agents) > MaxRoomCards {
		return errors.New("invalid room card forget")
	}
	seen := map[string]bool{}
	for _, id := range agents {
		if !ids.Agent.MatchString(id) || seen[id] {
			return errors.New("invalid room card forget")
		}
		seen[id] = true
	}
	return nil
}
