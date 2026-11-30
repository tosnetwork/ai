package admission

import (
	"errors"
	"slices"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
)

// A fresh invite claim that makes the sender a new contact tells the
// transport, with the claim time, before the contact is added: a failure
// leaves the contact absent and the Event uncommitted, and the sender's retry
// repeats both. Later Events from the invited contact never tell it again, so
// the contact's own traffic cannot undo an owner's later removal.
func TestFreshInviteClaimAloneNotifiesTheContactAdmission(t *testing.T) {
	policy := allowList(t, InviteOrAskOwner)
	gate, journal, delegation, encoded := testGate(t, policy)
	token := issueInvite(t, journal, policy, 0x61)
	var told []string
	var at []time.Time
	fail := true
	gate.config.ContactAdmitted = func(agentID string, claimedAt time.Time) error {
		told, at = append(told, agentID), append(at, claimedAt)
		if fail {
			return errors.New("lane busy")
		}
		return nil
	}
	request := inbound(testEvent(t, delegation, nil), encoded)
	request.AdmissionToken = token
	if _, err := gate.Admit(request); err == nil {
		t.Fatal("a failed lift was ignored")
	}
	if invited, err := journal.IsInvitedContact(senderID); err != nil || invited {
		t.Fatalf("the contact was added despite the failed lift: %v %v", invited, err)
	}
	if _, committed, err := journal.Lookup(request.Event.EventID); err != nil || committed {
		t.Fatalf("the Event was committed despite the failed lift: %v %v", committed, err)
	}
	fail = false
	if decision, err := gate.Admit(request); err != nil || decision.Outcome != Accepted {
		t.Fatalf("retry: %+v %v", decision, err)
	}
	if !slices.Equal(told, []string{senderID, senderID}) || at[1].Unix() != int64(request.ReceivedAtUnix) {
		t.Fatalf("notified %v at %v", told, at)
	}
	// A later Event from the now-invited contact is admitted without a word
	// to the transport.
	later := inbound(testEvent(t, delegation, nil), encoded)
	later.ReceivedAtUnix = request.ReceivedAtUnix + 5
	if decision, err := gate.Admit(later); err != nil || (decision.Outcome != Accepted && decision.Outcome != Duplicate) {
		t.Fatalf("later Event: %+v %v", decision.Outcome, err)
	}
	if len(told) != 2 {
		t.Fatalf("a later Event from the invited contact notified again: %v", told)
	}
}

// A replayed claim of an invite whose contact the owner removed (a tombstone)
// never tells the transport: the owner's removal is not undone.
func TestTombstonedInviteReplayNeverNotifies(t *testing.T) {
	policy := allowList(t, InviteOrAskOwner)
	gate, journal, delegation, encoded := testGate(t, policy)
	token := issueInvite(t, journal, policy, 0x62)
	request := inbound(testEvent(t, delegation, nil), encoded)
	request.AdmissionToken = token
	if decision, err := gate.Admit(request); err != nil || decision.Outcome != Accepted {
		t.Fatalf("claim: %+v %v", decision, err)
	}
	if removed, err := journal.RemoveInvitedContact(senderID); err != nil || !removed {
		t.Fatalf("remove: %v %v", removed, err)
	}
	var told []string
	gate.config.ContactAdmitted = func(agentID string, _ time.Time) error {
		told = append(told, agentID)
		return nil
	}
	for _, at := range []uint64{baseUnix + 61, baseUnix + 700} {
		resend := request
		resend.ReceivedAtUnix = at
		if _, err := gate.Admit(resend); err != nil {
			t.Fatalf("replay at %d: %v", at, err)
		}
	}
	if len(told) != 0 {
		t.Fatalf("a tombstoned invite's replay notified: %v", told)
	}
	if addable, err := journal.InvitedContactAddable(senderID, token); err != nil || addable {
		t.Fatalf("a tombstoned invite reports addable: %v %v", addable, err)
	}
	_ = eventlog.ErrInvitedContactRemoved
}
