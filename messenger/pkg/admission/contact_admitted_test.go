package admission

import (
	"errors"
	"slices"
	"testing"
)

// A claimed invite that makes the sender a known contact tells the transport,
// so a standing revocation of that Agent's contact credential is lifted; a
// failure leaves the Event uncommitted for the sender's retry, which repeats
// the contact-add step and the notification.
func TestInviteClaimNotifiesTheFreshContactAdmission(t *testing.T) {
	policy := allowList(t, InviteOrAskOwner)
	gate, journal, delegation, encoded := testGate(t, policy)
	token := issueInvite(t, journal, policy, 0x61)
	var told []string
	fail := true
	gate.config.ContactAdmitted = func(agentID string) error {
		told = append(told, agentID)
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
	if _, committed, err := journal.Lookup(request.Event.EventID); err != nil || committed {
		t.Fatalf("the Event was committed despite the failed lift: %v %v", committed, err)
	}
	fail = false
	if decision, err := gate.Admit(request); err != nil || decision.Outcome != Accepted {
		t.Fatalf("retry: %+v %v", decision, err)
	}
	if !slices.Equal(told, []string{senderID, senderID}) {
		t.Fatalf("notified %v", told)
	}
}
