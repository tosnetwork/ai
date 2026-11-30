package localapi

import (
	"context"
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/envelope"
	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
	"github.com/tosnetwork/ai/messenger/pkg/fault"
)

type stubRevoker struct {
	calls   []string
	lifts   []string
	liftAt  []time.Time
	result  ContactRevocation
	err     error
	liftErr error
}

func (r *stubRevoker) RevokeContact(_ context.Context, agentID string) (ContactRevocation, error) {
	r.calls = append(r.calls, agentID)
	return r.result, r.err
}

func (r *stubRevoker) LiftRevocation(_ context.Context, agentID string, admittedAt time.Time) error {
	r.lifts = append(r.lifts, agentID)
	r.liftAt = append(r.liftAt, admittedAt)
	return r.liftErr
}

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

// An owner's approvals.admit is a fresh admission of the sender: it lifts a
// standing revocation of that Agent's contact credential.
func TestOwnerAdmitLiftsTheSendersRevocation(t *testing.T) {
	h := newHarness(t)
	revoker := &stubRevoker{}
	h.server.config.ContactRevoker = revoker
	event := h.event(t, "from a removed contact")
	payload, err := envelope.EncodeEventJSON(event)
	if err != nil {
		t.Fatal(err)
	}
	if _, _, err := h.journal.Accept(eventlog.Entry{
		EventID: event.EventID, SenderEndpointID: event.SenderEndpointID,
		ConversationID: event.ConversationID, Payload: payload,
		Admission: eventlog.AdmissionPending, ReceivedAtUnix: uint64(h.clock.Unix()),
	}); err != nil {
		t.Fatal(err)
	}
	// A failed lift leaves the Event waiting, so the owner's retry repeats it.
	revoker.liftErr = errors.New("lane busy")
	if admitted := h.owner(t, Request{Op: OpAdmit, EventID: event.EventID}); admitted.OK {
		t.Fatalf("admitted despite a failed lift: %+v", admitted)
	}
	if waiting := h.owner(t, Request{Op: OpAwaitingAdmission}); len(waiting.Events) != 1 {
		t.Fatalf("the Event stopped waiting after a failed lift: %+v", waiting)
	}
	revoker.liftErr = nil
	if admitted := h.owner(t, Request{Op: OpAdmit, EventID: event.EventID}); !admitted.OK {
		t.Fatalf("admit: %+v", admitted)
	}
	if !slices.Equal(revoker.lifts, []string{event.SenderAgentID, event.SenderAgentID}) || !revoker.liftAt[1].Equal(h.clock) {
		t.Fatalf("lifts: %v at %v, want %s at the decision time", revoker.lifts, revoker.liftAt, event.SenderAgentID)
	}
	// Admitting an Event that no longer waits lifts nothing.
	if admitted := h.owner(t, Request{Op: OpAdmit, EventID: event.EventID}); admitted.OK || len(revoker.lifts) != 2 {
		t.Fatalf("a second admission: %+v, lifts %v", admitted, revoker.lifts)
	}
}
