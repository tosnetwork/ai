package admission

import (
	"bytes"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/envelope"
	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
	"github.com/tosnetwork/ai/messenger/pkg/fault"
)

var ownerTestArm = strings.Repeat("c", 32)

// numberedEvent is the sender's n-th distinct text Event.
func numberedEvent(t *testing.T, n int) envelope.Event {
	t.Helper()
	delegation, _ := testDelegation(t)
	return testEvent(t, delegation, func(e *envelope.Event) {
		e.Content = textBody(t, "event "+strings.Repeat("x", n))
	})
}

// Admitting one held Event does not make its sender a contact, so the next
// one is held again; after the owner's contacts.add the sender's later Events
// are admitted without being held; after contacts.remove they are held again;
// and a blocked sender stays refused whatever the contact set says.
func TestAnOwnerContactIsAdmittedAndARemovalHoldsAgain(t *testing.T) {
	gate, journal, _, encoded := testGate(t, allowList(t, AskTheOwner))
	now := time.Unix(int64(baseUnix)+30, 0)
	first := numberedEvent(t, 1)
	if decision, err := gate.Admit(inbound(first, encoded)); err != nil || decision.Outcome != Held {
		t.Fatalf("a stranger was not held: %+v %v", decision, err)
	}
	if _, err := journal.AdmitEvent(first.EventID, now); err != nil {
		t.Fatal(err)
	}
	second := numberedEvent(t, 2)
	if decision, err := gate.Admit(inbound(second, encoded)); err != nil || decision.Outcome != Held {
		t.Fatalf("approvals.admit made the sender a contact: %+v %v", decision, err)
	}
	if _, _, err := journal.AddOwnerContact(senderID, ownerTestArm, now); err != nil {
		t.Fatal(err)
	}
	third := numberedEvent(t, 3)
	if decision, err := gate.Admit(inbound(third, encoded)); err != nil || decision.Outcome != Accepted {
		t.Fatalf("an owner contact was not admitted: %+v %v", decision, err)
	}
	if removed, err := journal.RemoveContact(senderID); err != nil || !removed {
		t.Fatal("remove", removed, err)
	}
	fourth := numberedEvent(t, 4)
	if decision, err := gate.Admit(inbound(fourth, encoded)); err != nil || decision.Outcome != Held {
		t.Fatalf("a removed contact was still admitted: %+v %v", decision, err)
	}

	blockedGate, blockedJournal, _, blockedEncoded := testGate(t, blockList(t, senderID))
	if _, _, err := blockedJournal.AddOwnerContact(senderID, "", now); err != nil {
		t.Fatal(err)
	}
	blocked := numberedEvent(t, 5)
	if decision, err := blockedGate.Admit(inbound(blocked, blockedEncoded)); err != nil || decision.Outcome == Accepted {
		t.Fatalf("an owner contact overrode the block: %+v %v", decision, err)
	}
}

// A crash during contacts.add, driven through the gate: a crash before the
// rename leaves the temporary file holding the complete new record, which a
// reopened journal never reads as a contact, so the gate still holds; once
// the record is committed, a reopened journal admits.
func TestAContactAddCrashIsJudgedAsTheOldOrTheNewState(t *testing.T) {
	root := filepath.Join(t.TempDir(), "state")
	journal, err := eventlog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	gate, _, _, encoded := newTestGateOn(t, allowList(t, AskTheOwner), nil, journal)
	first := numberedEvent(t, 1)
	if decision, err := gate.Admit(inbound(first, encoded)); err != nil || decision.Outcome != Held {
		t.Fatalf("a stranger was not held: %+v %v", decision, err)
	}
	// The crash residue: replace's fsynced temporary file, never renamed.
	record, err := json.Marshal(eventlog.OwnerContact{Schema: "tos.messaging.owner-contact.v1", AgentID: senderID,
		AddedAtUnix: baseUnix + 30, Lift: &eventlog.ContactLift{RevocationArm: ownerTestArm, LiftedAtUnix: baseUnix + 30}})
	if err != nil {
		t.Fatal(err)
	}
	residue := filepath.Join(root, "owner-contacts", ".transition-crash")
	if err := os.WriteFile(residue, append(record, '\n'), 0o600); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = eventlog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	gate, _, _, _ = newTestGateOn(t, allowList(t, AskTheOwner), nil, journal)
	second := numberedEvent(t, 2)
	if decision, err := gate.Admit(inbound(second, encoded)); err != nil || decision.Outcome != Held {
		t.Fatalf("crash residue admitted the sender: %+v %v", decision, err)
	}
	if lifted, err := journal.OwnerContactLifts(senderID, ownerTestArm); err != nil || lifted {
		t.Fatal("crash residue lifted", lifted, err)
	}
	// The same record committed by the owner's add survives a reopen.
	if _, _, err := journal.AddOwnerContact(senderID, ownerTestArm, time.Unix(int64(baseUnix)+30, 0)); err != nil {
		t.Fatal(err)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err = eventlog.Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	gate, _, _, _ = newTestGateOn(t, allowList(t, AskTheOwner), nil, journal)
	third := numberedEvent(t, 3)
	if decision, err := gate.Admit(inbound(third, encoded)); err != nil || decision.Outcome != Accepted {
		t.Fatalf("a committed add was lost across a reopen: %+v %v", decision, err)
	}
}

// Peer traffic never writes the owner contact set, so it never lifts: not an
// invite claim, not a contact's later Events, not a replayed claim after the
// owner removed the contact. Only the owner's add writes a lift, and the
// owner's removal takes it away for good.
func TestPeerTrafficNeverWritesAnOwnerContact(t *testing.T) {
	gate, journal, delegation, encoded := testGate(t, allowList(t, InviteOrAskOwner))
	local := testLocalDelegation(t, allowList(t, InviteOrAskOwner))
	var entropy [32]byte
	copy(entropy[:], bytes.Repeat([]byte{0x93}, len(entropy)))
	token, _, err := journal.CreateAdmissionInvite(entropy, local.EndpointID, senderID,
		time.Unix(int64(baseUnix)+600, 0), time.Unix(int64(baseUnix)+30, 0))
	if err != nil {
		t.Fatal(err)
	}
	noOwnerRecord := func(when string) {
		t.Helper()
		if _, owned, err := journal.OwnerContactFor(senderID); err != nil || owned {
			t.Fatalf("%s wrote an owner contact: %v %v", when, owned, err)
		}
		if lifted, err := journal.OwnerContactLifts(senderID, ownerTestArm); err != nil || lifted {
			t.Fatalf("%s lifted: %v %v", when, lifted, err)
		}
	}
	claim := inbound(testEvent(t, delegation, nil), encoded)
	claim.AdmissionToken = token
	if decision, err := gate.Admit(claim); err != nil || decision.Outcome != Accepted {
		t.Fatalf("claim: %+v %v", decision, err)
	}
	noOwnerRecord("an invite claim")
	for n := 1; n <= 3; n++ {
		later := numberedEvent(t, n)
		if decision, err := gate.Admit(inbound(later, encoded)); err != nil || decision.Outcome != Accepted {
			t.Fatalf("a contact's event: %+v %v", decision, err)
		}
	}
	noOwnerRecord("a contact's events")
	now := time.Unix(int64(baseUnix)+30, 0)
	if _, _, err := journal.AddOwnerContact(senderID, ownerTestArm, now); err != nil {
		t.Fatal(err)
	}
	if removed, err := journal.RemoveContact(senderID); err != nil || !removed {
		t.Fatal("remove", removed, err)
	}
	if decision, err := gate.Admit(claim); err != nil || decision.Outcome != Duplicate {
		t.Fatalf("replayed claim: %+v %v", decision, err)
	}
	after := numberedEvent(t, 9)
	if decision, err := gate.Admit(inbound(after, encoded)); err != nil || decision.Outcome != Held ||
		decision.Code != fault.CodeApprovalRequired {
		t.Fatalf("a removed contact's event: %+v %v", decision, err)
	}
	noOwnerRecord("traffic after the removal")
}
