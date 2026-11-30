package localapi

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/canon"
	"github.com/tosnetwork/ai/messenger/pkg/dispatch"
	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
	"github.com/tosnetwork/ai/messenger/pkg/fault"
)

// laneModel models the chat lane's side of contacts.add and contacts.remove
// as the carrier implements it (Messenger Transport V2 section 6.3): one
// revocation record per peer under an arm drawn fresh at every removal, an
// issuance bar that only an owner lift naming the current arm clears (never
// while the roster names the peer), and the journal's owner contact set as
// the only source of lifts.
type laneModel struct {
	mu          sync.Mutex
	journal     *eventlog.Journal
	agent       string
	live        bool // a live contact credential was issued
	standing    bool
	arm         string
	draws       int
	roster      bool
	standingErr error
	revokeErr   error
	unwired     bool // the lane was opened without the owner lift predicate
}

func (l *laneModel) RevokeContact(_ context.Context, agentID string) (ContactRevocation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.revokeErr != nil {
		return ContactRevocation{}, l.revokeErr
	}
	if agentID != l.agent || !l.live && !l.standing {
		return ContactRevocation{}, nil
	}
	l.draws++
	l.standing, l.live, l.arm = true, false, fmt.Sprintf("%032x", l.draws)
	return ContactRevocation{Revoked: true, Confirmed: []string{"https://relay.example"}, RosterAdmitted: l.roster}, nil
}

func (l *laneModel) StandingRevocation(_ context.Context, agentID string) (StandingRevocation, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.standingErr != nil {
		return StandingRevocation{}, l.standingErr
	}
	if agentID != l.agent || !l.standing {
		return StandingRevocation{RosterAdmitted: l.roster}, nil
	}
	return StandingRevocation{Standing: true, Arm: l.arm, RosterAdmitted: l.roster}, nil
}

// barredLocked is the lane's issuance bar. A lane whose lift predicate was
// never wired (unwired) bars every standing revocation. l.mu is held.
func (l *laneModel) barredLocked() bool {
	if !l.standing {
		return false
	}
	if l.roster || l.unwired {
		return true
	}
	lifted, err := l.journal.OwnerContactLifts(l.agent, l.arm)
	return err != nil || !lifted
}

func (l *laneModel) RevocationLifted(_ context.Context, agentID string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	return agentID == l.agent && l.standing && !l.barredLocked(), nil
}

// issue reports whether a contact credential would be issued now, and issues
// it if so.
func (l *laneModel) issue(t *testing.T) bool {
	t.Helper()
	l.mu.Lock()
	defer l.mu.Unlock()
	if l.barredLocked() {
		return false
	}
	l.live = true
	return true
}

func (l *laneModel) currentArm() string {
	l.mu.Lock()
	defer l.mu.Unlock()
	return l.arm
}

func newContactHarness(t *testing.T) (*harness, *laneModel) {
	t.Helper()
	h := newHarness(t)
	lane := &laneModel{journal: h.journal, agent: senderID, live: true}
	h.server.config.ContactRevoker = lane
	return h, lane
}

// restart closes the journal and opens a new server over its directory, as a
// daemon restart after a crash does; the lane model keeps its own state.
func (h *harness) restart(t *testing.T, lane *laneModel) {
	t.Helper()
	config := h.server.config
	if err := h.journal.Close(); err != nil {
		t.Fatal(err)
	}
	journal, err := eventlog.Open(h.root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	dispatcher, err := dispatch.New(dispatch.Config{
		Journal: journal, Suite: stubSuite{}, Sender: h.sender,
		Bindings: stubBindings{}, Now: func() time.Time { return h.clock },
		Identity: dispatch.Identity{AgentID: senderID, EndpointID: senderMEP, DeviceID: senderDev},
		Network:  testNetwork(),
	})
	if err != nil {
		t.Fatal(err)
	}
	config.Journal, config.Dispatcher = journal, dispatcher
	server, err := NewServer(config)
	if err != nil {
		t.Fatal(err)
	}
	h.journal, h.dispatcher, h.server = journal, dispatcher, server
	lane.mu.Lock()
	lane.journal = journal
	lane.mu.Unlock()
}

func known(t *testing.T, h *harness) bool {
	t.Helper()
	found, err := h.journal.IsKnownContact(senderID)
	if err != nil {
		t.Fatal(err)
	}
	return found
}

func addContact(t *testing.T, h *harness) Response {
	t.Helper()
	return h.owner(t, Request{Op: OpAddContact, ContactAgentID: senderID})
}

func removeContact(t *testing.T, h *harness) Response {
	t.Helper()
	return h.owner(t, Request{Op: OpRemoveContact, ContactAgentID: senderID})
}

// contacts.add makes the Agent a contact and lifts the standing revocation in
// one write; the lane then issues it a credential. contacts.remove takes both
// away and re-arms the revocation, which bars again until another add lifts
// the new arm. A repeated add is a no-op that keeps the lift's time.
func TestContactsAddMakesAContactAndLiftsTheRevocation(t *testing.T) {
	h, lane := newContactHarness(t)
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("remove: %+v", response)
	}
	if lane.issue(t) {
		t.Fatal("a removed contact was issued a credential")
	}
	response := addContact(t, h)
	if !response.OK || !response.RevocationLifted || response.RosterAdmitted || response.AgentID != senderID {
		t.Fatalf("add: %+v", response)
	}
	if !known(t, h) {
		t.Fatal("contacts.add made no contact")
	}
	record, found, err := h.journal.OwnerContactFor(senderID)
	if err != nil || !found || record.Lift == nil || record.Lift.RevocationArm != lane.currentArm() {
		t.Fatalf("owner record: %+v %v %v", record, found, err)
	}
	if !lane.issue(t) {
		t.Fatal("the lift did not clear the issuance bar")
	}
	h.clock = h.clock.Add(time.Minute)
	if response := addContact(t, h); !response.OK || !response.RevocationLifted {
		t.Fatalf("repeated add: %+v", response)
	}
	if again, _, _ := h.journal.OwnerContactFor(senderID); again.Lift.LiftedAtUnix != record.Lift.LiftedAtUnix {
		t.Fatal("a repeated add rewrote the lift")
	}
	liftedArm := lane.currentArm()
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("second remove: %+v", response)
	}
	if lane.currentArm() == liftedArm || known(t, h) || lane.issue(t) {
		t.Fatal("a removal after a lift did not re-arm, unmake the contact and bar")
	}
	if response := addContact(t, h); !response.OK || !response.RevocationLifted || !lane.issue(t) {
		t.Fatalf("an add did not lift the new arm: %+v", response)
	}
}

// Without relay carriage, contacts.add only makes the contact; with no
// revocation standing, it writes no lift.
func TestContactsAddWithoutARevocationWritesNoLift(t *testing.T) {
	h := newHarness(t)
	if response := addContact(t, h); !response.OK || response.RevocationLifted {
		t.Fatalf("add without relay carriage: %+v", response)
	}
	if record, _, _ := h.journal.OwnerContactFor(senderID); record.Lift != nil || !known(t, h) {
		t.Fatalf("record: %+v", record)
	}
	h2, _ := newContactHarness(t)
	if response := addContact(t, h2); !response.OK || response.RevocationLifted {
		t.Fatalf("add with nothing to lift: %+v", response)
	}
}

// A refused add writes nothing: the lane could not report the arm, a crash
// after reading it, or a full contact set. No contact is made and nothing is
// lifted.
func TestARefusedContactsAddWritesNothing(t *testing.T) {
	h, lane := newContactHarness(t)
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("remove: %+v", response)
	}
	lane.standingErr = errors.New("lane unavailable")
	if response := addContact(t, h); response.OK || response.Code != fault.CodeInternal {
		t.Fatalf("add with the lane unavailable: %+v", response)
	}
	lane.standingErr = nil
	crash := errors.New("crash")
	h.server.contactStep = func(step string) error {
		if step == stepAddArmRead {
			return crash
		}
		return nil
	}
	if response := addContact(t, h); response.OK {
		t.Fatalf("add stopped after reading the arm: %+v", response)
	}
	h.restart(t, lane)
	if known(t, h) || lane.issue(t) {
		t.Fatal("a refused add made a contact or lifted")
	}
	// Fill the set with other Agents; the add is refused quota-exceeded.
	dir := filepath.Join(h.root, "owner-contacts")
	for n := 0; n < eventlog.MaxOwnerContacts; n++ {
		agent := fmt.Sprintf("agent_%064x", n+1)
		raw, err := json.Marshal(eventlog.OwnerContact{Schema: "tos.messaging.owner-contact.v1", AgentID: agent, AddedAtUnix: 1})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(filepath.Join(dir, agent[len("agent_"):]+".json"), append(raw, '\n'), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if response := addContact(t, h); response.OK || response.Code != fault.CodeQuotaExceeded {
		t.Fatalf("add to a full set: %+v", response)
	}
	if known(t, h) || lane.issue(t) {
		t.Fatal("a quota-refused add made a contact or lifted")
	}
}

// A crash between contacts.remove's journal step and the lane's revocation
// leaves the Agent no contact and the lane barred, also after a restart: the
// owner record that held the lift is gone. The rerun re-arms the lane.
func TestARemovalCrashBeforeTheLaneStaysBarred(t *testing.T) {
	h, lane := newContactHarness(t)
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("remove: %+v", response)
	}
	if response := addContact(t, h); !response.OK || !lane.issue(t) {
		t.Fatalf("add: %+v", response)
	}
	liftedArm := lane.currentArm()
	crash := errors.New("crash")
	h.server.contactStep = func(step string) error {
		if step == stepRemoveJournal {
			return crash
		}
		return nil
	}
	if response := removeContact(t, h); response.OK {
		t.Fatalf("the failpoint did not stop the removal: %+v", response)
	}
	h.restart(t, lane)
	if lane.currentArm() != liftedArm {
		t.Fatal("the lane step ran before the crash point")
	}
	if known(t, h) || lane.issue(t) {
		t.Fatal("a crash before the lane step left a contact or a lift")
	}
	if response := removeContact(t, h); !response.OK || lane.currentArm() == liftedArm {
		t.Fatalf("rerun: %+v", response)
	}
}

// contacts.add and contacts.remove never interleave: a removal submitted
// while an add has read the arm waits for the add, and then removes what it
// wrote, so the owner's later decision wins and no stale lift is left.
func TestContactsAddAndRemoveNeverInterleave(t *testing.T) {
	h, lane := newContactHarness(t)
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("remove: %+v", response)
	}
	issued := h.callAs(t, PrincipalOwner, Request{Op: OpChallenge})
	removal := Request{Op: OpRemoveContact, ContactAgentID: senderID, Challenge: issued.Challenge}
	signature, err := SignDecision(removal, issued.Challenge, testOwnerKey())
	if err != nil {
		t.Fatal(err)
	}
	removal.OwnerSignature = signature
	framed, err := EncodeRequest(removal)
	if err != nil {
		t.Fatal(err)
	}
	body, err := ReadFrame(bytes.NewReader(framed))
	if err != nil {
		t.Fatal(err)
	}
	done := make(chan Response, 1)
	interleaved := false
	h.server.contactStep = func(step string) error {
		if step != stepAddArmRead {
			return nil
		}
		go func() { done <- h.server.Handle(context.Background(), PrincipalOwner, body) }()
		select {
		case <-done:
			interleaved = true
		case <-time.After(200 * time.Millisecond):
		}
		return nil
	}
	if response := addContact(t, h); !response.OK {
		t.Fatalf("add: %+v", response)
	}
	// The hook stays installed: the waiting removal still reads it, and it
	// acts only at the add's arm read.
	if interleaved {
		t.Fatal("a removal ran between the add's arm read and its write")
	}
	if response := <-done; !response.OK {
		t.Fatalf("the waiting removal: %+v", response)
	}
	if known(t, h) || lane.issue(t) {
		t.Fatal("the later removal left a contact or a lift")
	}
}

// signedBody returns the framed body of one signed owner decision, to submit
// from another goroutine without the test helpers.
func signedBody(t *testing.T, h *harness, request Request) []byte {
	t.Helper()
	issued := h.callAs(t, PrincipalOwner, Request{Op: OpChallenge})
	request.Challenge = issued.Challenge
	signature, err := SignDecision(request, issued.Challenge, testOwnerKey())
	if err != nil {
		t.Fatal(err)
	}
	request.OwnerSignature = signature
	framed, err := EncodeRequest(request)
	if err != nil {
		t.Fatal(err)
	}
	body, err := ReadFrame(bytes.NewReader(framed))
	if err != nil {
		t.Fatal(err)
	}
	return body
}

// The mirror of the interleaving test: an add submitted while a removal has
// removed the journal entries but not yet re-armed the lane waits for the
// whole removal, so it lifts the new arm and the later add wins. Holding the
// lock only around the journal step would let the add lift the old arm,
// which the re-arm then voids.
func TestContactsAddWaitsForTheWholeRemoval(t *testing.T) {
	h, lane := newContactHarness(t)
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("remove: %+v", response)
	}
	if response := addContact(t, h); !response.OK || !lane.issue(t) {
		t.Fatalf("add: %+v", response)
	}
	body := signedBody(t, h, Request{Op: OpAddContact, ContactAgentID: senderID})
	done := make(chan Response, 1)
	interleaved := false
	var once sync.Once
	h.server.contactStep = func(step string) error {
		if step != stepRemoveJournal {
			return nil
		}
		once.Do(func() {
			go func() { done <- h.server.Handle(context.Background(), PrincipalOwner, body) }()
			select {
			case <-done:
				interleaved = true
			case <-time.After(200 * time.Millisecond):
			}
		})
		return nil
	}
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("remove: %+v", response)
	}
	if interleaved {
		t.Fatal("an add ran between the removal's journal step and its re-arm")
	}
	added := <-done
	if !added.OK || !added.RevocationLifted {
		t.Fatalf("the waiting add: %+v", added)
	}
	if !known(t, h) || !lane.issue(t) {
		t.Fatal("the later add did not lift the removal's new arm")
	}
}

// revocation_lifted is the lane's answer, read after the write: a lane whose
// lift predicate was never wired keeps the revocation standing, and the add
// says so although its record carries the lift.
func TestContactsAddReportsTheLanesBarNotItsOwnWrite(t *testing.T) {
	h, lane := newContactHarness(t)
	lane.unwired = true
	if response := removeContact(t, h); !response.OK {
		t.Fatalf("remove: %+v", response)
	}
	response := addContact(t, h)
	if !response.OK || response.RevocationLifted {
		t.Fatalf("an unwired lane was reported lifted: %+v", response)
	}
	if lifted, err := h.journal.OwnerContactLifts(senderID, lane.currentArm()); err != nil || !lifted || lane.issue(t) {
		t.Fatal("the record or the lane is not what the answer says", lifted, err)
	}
}

// A roster Agent stays sticky-revoked after contacts.add (decision Q16): the
// add records the contact and the lift but reports it not lifted; once the
// roster no longer names the Agent the recorded lift applies.
func TestContactsAddKeepsARosterAgentRevoked(t *testing.T) {
	h, lane := newContactHarness(t)
	lane.roster = true
	if response := removeContact(t, h); !response.OK || !response.RosterAdmitted {
		t.Fatalf("remove: %+v", response)
	}
	response := addContact(t, h)
	if !response.OK || response.RevocationLifted || !response.RosterAdmitted {
		t.Fatalf("add of a roster Agent: %+v", response)
	}
	if lifted, err := h.journal.OwnerContactLifts(senderID, lane.currentArm()); err != nil || !lifted || lane.issue(t) {
		t.Fatal("the roster Agent was lifted, or the lift was not recorded", lifted, err)
	}
	lane.mu.Lock()
	lane.roster = false
	lane.mu.Unlock()
	if !lane.issue(t) {
		t.Fatal("the recorded lift did not apply after the roster dropped the Agent")
	}
}

// The decision is bound to its op and Agent, the runtime may not make it, and
// a v15 client cannot express it. The preimage is the one section 13.3 fixes.
func TestContactsAddIsAnOwnerDecisionBoundToItsAgent(t *testing.T) {
	h, _ := newContactHarness(t)
	issued := h.callAs(t, PrincipalOwner, Request{Op: OpChallenge})
	removal := Request{Op: OpRemoveContact, ContactAgentID: senderID}
	signature, err := SignDecision(removal, issued.Challenge, testOwnerKey())
	if err != nil {
		t.Fatal(err)
	}
	forged := Request{Op: OpAddContact, ContactAgentID: senderID, Challenge: issued.Challenge, OwnerSignature: signature}
	if response := h.callAs(t, PrincipalOwner, forged); response.OK || response.Code != fault.CodeNotAuthentic {
		t.Fatalf("a removal signature was taken for an add: %+v", response)
	}
	other := "agent_" + strings.Repeat("9", 64)
	addition := Request{Op: OpAddContact, ContactAgentID: other}
	signature, err = SignDecision(addition, issued.Challenge, testOwnerKey())
	if err != nil {
		t.Fatal(err)
	}
	moved := Request{Op: OpAddContact, ContactAgentID: senderID, Challenge: issued.Challenge, OwnerSignature: signature}
	if response := h.callAs(t, PrincipalOwner, moved); response.OK || response.Code != fault.CodeNotAuthentic {
		t.Fatalf("a signature for another Agent was taken: %+v", response)
	}
	if response := h.runtimeAttempt(t, Request{Op: OpAddContact, ContactAgentID: senderID}); response.OK ||
		response.Code != fault.CodeClassNotDelegated {
		t.Fatalf("the runtime made a contact: %+v", response)
	}
	raw, err := json.Marshal(Request{Schema: RequestSchemaV15, Op: OpAddContact, ContactAgentID: senderID,
		Challenge: strings.Repeat("a", 64), OwnerSignature: strings.Repeat("b", 128)})
	if err != nil {
		t.Fatal(err)
	}
	if _, err := DecodeRequest(raw); err == nil {
		t.Fatal("a v15 request carried contacts.add")
	}
	if known(t, h) {
		t.Fatal("a refused decision made a contact")
	}
	challenge := strings.Repeat("c", 64)
	preimage, err := DecisionBytes(Request{Op: OpAddContact, ContactAgentID: senderID}, challenge)
	if err != nil {
		t.Fatal(err)
	}
	want := bytes.NewBufferString("tos.messaging.owner-decision.v2\x00")
	for _, text := range []string{"tos.messaging.local-request.v16", "contacts.add", challenge, "", "", "", "", ""} {
		canon.Text(want, text)
	}
	canon.Uint64(want, 0)
	canon.Text(want, senderID)
	if !bytes.Equal(preimage, want.Bytes()) {
		t.Fatalf("preimage differs from section 13.3:\n got %x\nwant %x", preimage, want.Bytes())
	}
}
