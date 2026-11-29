package daemon

import (
	"errors"

	"github.com/tosnetwork/ai/messenger/internal/ids"
	"github.com/tosnetwork/ai/messenger/pkg/relayframe"
	"github.com/tosnetwork/ai/messenger/pkg/transport"
)

// validateDeliveryOutcome checks the typed result in fixture carriers.
// No external-carrier wire decoder is retained by these test assertions.
func validateDeliveryOutcome(r transport.Outcome) error {
	switch r.Result {
	case transport.ResultAck:
		if _, e := r.AckFrame(); e != nil {
			return e
		}
		switch r.AckOutcome {
		case relayframe.OutcomeAccepted, relayframe.OutcomeDuplicate, relayframe.OutcomeHeld, relayframe.OutcomeRejected:
		default:
			return errors.New("invalid acknowledgement outcome")
		}
	case transport.ResultAdmitted, transport.ResultIgnored, transport.ResultRetry, transport.ResultRefused:
	default:
		return errors.New("invalid delivery result")
	}
	return nil
}
func validateRoomCardOutcome(room string, end uint64, cards []transport.RoomCard) error {
	if !ids.Room.MatchString(room) || end == 0 || len(cards) == 0 || len(cards) > transport.MaxRoomCards {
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
func validateRoomForgetOutcome(room string, agents []string) error {
	if !ids.Room.MatchString(room) || len(agents) == 0 || len(agents) > transport.MaxRoomCards {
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
