package transport

import (
	"bytes"
	"path/filepath"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
	"github.com/tosnetwork/ai/protocol/pkg/agentcarrier"
)

// The lane and the owner contact set together, over two real V2 relays, in
// the order contacts.remove and contacts.add run them (Messenger Transport
// V2 section 13.3): a removal revokes at both relays and bars the peer; an
// add naming the standing arm lifts the bar in its one journal write; a
// second removal re-arms and bars again; the roster holds a lift back.
func TestOwnerContactsLiftAndReArmTheLanesRevocation(t *testing.T) {
	w := newWorld(t, "alice", "bob")
	w.admit("alice", "bob")
	journal, err := eventlog.Open(filepath.Join(privateDir(t), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	onRoster := false
	w.lift = map[string]agentcarrier.RevocationLift{"alice": journal.OwnerContactLifts}
	w.roster = map[string]func(string) bool{"alice": func(string) bool { return onRoster }}
	alice := w.open("alice", &inbound{response: answer("accepted", ackFrame(t))})
	bob := w.people["bob"].agent
	now := time.Unix(int64(start), 0)
	credential := func() ([]byte, bool) {
		t.Helper()
		wire, _, ok, err := alice.ContactCredential(t.Context(), bob)
		if err != nil {
			t.Fatal(err)
		}
		return wire, ok
	}
	remove := func() {
		t.Helper()
		if _, err := journal.RemoveContact(bob); err != nil {
			t.Fatal(err)
		}
		confirmed, pending, ok, err := alice.RevokeContact(t.Context(), bob)
		if err != nil || !ok || len(confirmed) != len(w.relays) || len(pending) != 0 {
			t.Fatalf("revoke: confirmed=%v pending=%v ok=%v err=%v", confirmed, pending, ok, err)
		}
	}
	add := func() string {
		t.Helper()
		arm, standing, err := alice.StandingRevocation(t.Context(), bob)
		if err != nil || !standing {
			t.Fatal("no standing revocation to lift", standing, err)
		}
		if _, _, err := journal.AddOwnerContact(bob, arm, now); err != nil {
			t.Fatal(err)
		}
		return arm
	}
	first, ok := credential()
	if !ok {
		t.Fatal("an admitted peer was issued no credential")
	}
	remove()
	if _, ok := credential(); ok {
		t.Fatal("a removed peer was issued a credential")
	}
	isLifted := func() bool {
		t.Helper()
		lifted, err := alice.RevocationLifted(t.Context(), bob)
		if err != nil {
			t.Fatal(err)
		}
		return lifted
	}
	if isLifted() {
		t.Fatal("a fresh revocation reported lifted")
	}
	lifted := add()
	if !isLifted() {
		t.Fatal("the lane does not report the owner's lift")
	}
	second, ok := credential()
	if !ok || bytes.Equal(first, second) {
		t.Fatal("the owner's add did not lift the bar for a new credential")
	}
	remove()
	if arm, _, _ := alice.StandingRevocation(t.Context(), bob); arm == lifted {
		t.Fatal("the second removal kept the lifted arm")
	}
	if _, ok := credential(); ok {
		t.Fatal("the second removal did not bar again")
	}
	onRoster = true
	add()
	if _, ok := credential(); ok || isLifted() {
		t.Fatal("a roster peer was lifted")
	}
	onRoster = false
	if _, ok := credential(); !ok {
		t.Fatal("the recorded lift did not apply off the roster")
	}
}

// A lane opened without the owner lift predicate never reports a lift, even
// with a lift naming its current arm in the owner contact set: what
// contacts.add answers then says the revocation still stands.
func TestALaneWithoutTheLiftPredicateReportsNoLift(t *testing.T) {
	w := newWorld(t, "alice", "bob")
	w.admit("alice", "bob")
	journal, err := eventlog.Open(filepath.Join(privateDir(t), "journal"))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	alice := w.open("alice", &inbound{response: answer("accepted", ackFrame(t))})
	bob := w.people["bob"].agent
	if _, _, ok, err := alice.ContactCredential(t.Context(), bob); err != nil || !ok {
		t.Fatal("no credential", ok, err)
	}
	if _, _, ok, err := alice.RevokeContact(t.Context(), bob); err != nil || !ok {
		t.Fatal("revoke", ok, err)
	}
	arm, standing, err := alice.StandingRevocation(t.Context(), bob)
	if err != nil || !standing {
		t.Fatal("standing", standing, err)
	}
	if _, _, err := journal.AddOwnerContact(bob, arm, time.Unix(int64(start), 0)); err != nil {
		t.Fatal(err)
	}
	if lifted, err := alice.RevocationLifted(t.Context(), bob); err != nil || lifted {
		t.Fatal("an unwired lane reported a lift", lifted, err)
	}
	if _, _, ok, _ := alice.ContactCredential(t.Context(), bob); ok {
		t.Fatal("an unwired lane issued a credential")
	}
}
