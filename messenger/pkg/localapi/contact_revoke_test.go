package localapi

import (
	"context"
	"errors"
	"slices"
	"testing"

	"github.com/tosnetwork/ai/messenger/pkg/fault"
)

type stubRevoker struct {
	calls              []string
	confirmed, pending []string
	ok                 bool
	err                error
}

func (r *stubRevoker) RevokeContact(_ context.Context, agentID string) ([]string, []string, bool, error) {
	r.calls = append(r.calls, agentID)
	return r.confirmed, r.pending, r.ok, r.err
}

// contacts.remove hands the Agent to the relay transport's revocation whether
// or not it was an invited contact, reports the relays that confirmed and
// those still pending, and refuses only when there was nothing to remove or
// revoke, or the revocation could not be journaled.
func TestRemoveContactRevokesTheRelayContactCredential(t *testing.T) {
	h := newHarness(t)
	revoker := &stubRevoker{confirmed: []string{"https://relay-one.example"}, pending: []string{"https://relay-two.example"}, ok: true}
	h.server.config.ContactRevoker = revoker
	response := h.owner(t, Request{Op: OpRemoveContact, ContactAgentID: senderID})
	if !response.OK || !slices.Equal(response.RevokedAtRelays, revoker.confirmed) || !slices.Equal(response.RevocationPending, revoker.pending) {
		t.Fatalf("revocation of a roster or owner-admitted contact: %+v", response)
	}
	if !slices.Equal(revoker.calls, []string{senderID}) {
		t.Fatalf("revoker calls: %v", revoker.calls)
	}
	revoker.ok = false
	if response := h.owner(t, Request{Op: OpRemoveContact, ContactAgentID: senderID}); response.OK || response.Code != fault.CodePayloadMalformed {
		t.Fatalf("nothing to remove or revoke: %+v", response)
	}
	revoker.ok, revoker.err = true, errors.New("journal unavailable")
	if response := h.owner(t, Request{Op: OpRemoveContact, ContactAgentID: senderID}); response.OK || response.Code != fault.CodeInternal {
		t.Fatalf("a failed revocation journal: %+v", response)
	}
}
