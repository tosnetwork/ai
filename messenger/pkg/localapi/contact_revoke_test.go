package localapi

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/tosnetwork/ai/messenger/pkg/fault"
)

type stubRevoker struct {
	calls  []string
	result ContactRevocation
	err    error
}

func (r *stubRevoker) RevokeContact(_ context.Context, agentID string) (ContactRevocation, error) {
	r.calls = append(r.calls, agentID)
	return r.result, r.err
}

func (r *stubRevoker) StandingRevocation(context.Context, string) (StandingRevocation, error) {
	return StandingRevocation{}, nil
}

func (r *stubRevoker) RevocationLifted(context.Context, string) (bool, error) { return false, nil }

// contacts.remove hands the Agent to the relay transport's revocation whether
// or not it was an invited contact, reports the relays that confirmed and
// those still pending and whether the config roster still admits the Agent,
// and refuses only when there was nothing to remove or revoke, or the
// revocation could not be journaled.
func TestRemoveContactRevokesTheRelayContactCredential(t *testing.T) {
	h := newHarness(t)
	revoker := &stubRevoker{result: ContactRevocation{Revoked: true, Confirmed: []string{"https://relay-one.example"},
		Pending: []string{"https://relay-two.example"}, RosterAdmitted: true}}
	h.server.config.ContactRevoker = revoker
	response := h.owner(t, Request{Op: OpRemoveContact, ContactAgentID: senderID})
	if !response.OK || !slices.Equal(response.RevokedAtRelays, revoker.result.Confirmed) ||
		!slices.Equal(response.RevocationPending, revoker.result.Pending) || !response.RosterAdmitted {
		t.Fatalf("revocation of a roster or owner-admitted contact: %+v", response)
	}
	if !slices.Equal(revoker.calls, []string{senderID}) {
		t.Fatalf("revoker calls: %v", revoker.calls)
	}
	revoker.result = ContactRevocation{}
	if response := h.owner(t, Request{Op: OpRemoveContact, ContactAgentID: senderID}); response.OK || response.Code != fault.CodePayloadMalformed {
		t.Fatalf("nothing to remove or revoke: %+v", response)
	}
	revoker.result, revoker.err = ContactRevocation{Revoked: true}, errors.New("journal unavailable")
	if response := h.owner(t, Request{Op: OpRemoveContact, ContactAgentID: senderID}); response.OK || response.Code != fault.CodeInternal {
		t.Fatalf("a failed revocation journal: %+v", response)
	}
}
