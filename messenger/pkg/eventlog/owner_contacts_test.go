package eventlog

import (
	"errors"
	"os"
	"strings"
	"testing"
	"time"
)

var (
	armA = strings.Repeat("a", 32)
	armB = strings.Repeat("b", 32)
)

func openOwnerContactJournal(t *testing.T, root string) *Journal {
	t.Helper()
	journal, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	return journal
}

func reopenJournal(t *testing.T, journal *Journal, root string) *Journal {
	t.Helper()
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	return openOwnerContactJournal(t, root)
}

func setContactFailpoint(t *testing.T, at string) error {
	t.Helper()
	crash := errors.New("crash at " + at)
	contactFailpointHook = func(step string) error {
		if step == at {
			return crash
		}
		return nil
	}
	t.Cleanup(func() { contactFailpointHook = nil })
	return crash
}

// contacts.add makes an Agent a known contact and records its lift in the
// same record. A repeat with the same arm changes nothing, keeping both
// times; a new arm replaces only the lift; and the lift answers only for the
// arm it names.
func TestAnOwnerContactIsIdempotentAndCarriesItsLift(t *testing.T) {
	root := t.TempDir() + "/state"
	journal := openOwnerContactJournal(t, root)
	agent := fusedAgent(5)
	first := time.Unix(10_000, 0)
	for _, bad := range []struct{ agent, arm string }{{"agent_short", ""}, {agent, "A" + armA[1:]}, {agent, armA[:31]}} {
		if _, _, err := journal.AddOwnerContact(bad.agent, bad.arm, first); !errors.Is(err, ErrInvalidOwnerContact) {
			t.Fatalf("invalid add %+v: %v", bad, err)
		}
	}
	if _, _, err := journal.AddOwnerContact(agent, "", time.Time{}); !errors.Is(err, ErrInvalidOwnerContact) {
		t.Fatal("an add without a time", err)
	}
	if known, err := journal.IsKnownContact(agent); err != nil || known {
		t.Fatal("known before the add", known, err)
	}
	record, written, err := journal.AddOwnerContact(agent, "", first)
	if err != nil || !written || record.Lift != nil || record.AddedAtUnix != 10_000 {
		t.Fatalf("add without a revocation: %+v %v %v", record, written, err)
	}
	if known, err := journal.IsKnownContact(agent); err != nil || !known {
		t.Fatal("an owner contact is not known", known, err)
	}
	if lifted, err := journal.OwnerContactLifts(agent, armA); err != nil || lifted {
		t.Fatal("a contact without a lift lifted", lifted, err)
	}
	if record, written, err = journal.AddOwnerContact(agent, armA, first.Add(time.Minute)); err != nil || !written ||
		record.Lift == nil || record.Lift.RevocationArm != armA || record.Lift.LiftedAtUnix != 10_060 || record.AddedAtUnix != 10_000 {
		t.Fatalf("add with a lift: %+v %v %v", record, written, err)
	}
	if record, written, err = journal.AddOwnerContact(agent, armA, first.Add(time.Hour)); err != nil || written ||
		record.Lift.LiftedAtUnix != 10_060 || record.AddedAtUnix != 10_000 {
		t.Fatalf("a repeated add rewrote the record: %+v %v %v", record, written, err)
	}
	if _, written, err = journal.AddOwnerContact(agent, "", first.Add(time.Hour)); err != nil || written {
		t.Fatal("an add without an arm dropped or rewrote the lift", written, err)
	}
	journal = reopenJournal(t, journal, root)
	if lifted, err := journal.OwnerContactLifts(agent, armA); err != nil || !lifted {
		t.Fatal("the lift did not survive a reopen", lifted, err)
	}
	if lifted, err := journal.OwnerContactLifts(agent, armB); err != nil || lifted {
		t.Fatal("a lift answered for another arm", lifted, err)
	}
	if lifted, err := journal.OwnerContactLifts(agent, ""); err != nil || lifted {
		t.Fatal("an empty arm was lifted", lifted, err)
	}
	if record, written, err = journal.AddOwnerContact(agent, armB, first.Add(2*time.Hour)); err != nil || !written ||
		record.Lift.RevocationArm != armB || record.AddedAtUnix != 10_000 {
		t.Fatalf("a new arm: %+v %v %v", record, written, err)
	}
	if lifted, _ := journal.OwnerContactLifts(agent, armA); lifted {
		t.Fatal("the replaced lift still lifts")
	}
}

// A full set refuses a new Agent before anything is written: no contact and
// no lift. An Agent already in the set is still updated.
func TestAFullOwnerContactSetWritesNothing(t *testing.T) {
	journal := openOwnerContactJournal(t, t.TempDir()+"/state")
	ownerContactCap = 1
	t.Cleanup(func() { ownerContactCap = MaxOwnerContacts })
	now := time.Unix(10_000, 0)
	kept, refused := fusedAgent(6), fusedAgent(7)
	if _, _, err := journal.AddOwnerContact(kept, "", now); err != nil {
		t.Fatal(err)
	}
	if _, written, err := journal.AddOwnerContact(refused, armA, now); !errors.Is(err, ErrOwnerContactsFull) || written {
		t.Fatal("a full set took a new contact", written, err)
	}
	if known, err := journal.IsKnownContact(refused); err != nil || known {
		t.Fatal("a refused add made a contact", known, err)
	}
	if lifted, err := journal.OwnerContactLifts(refused, armA); err != nil || lifted {
		t.Fatal("a refused add lifted", lifted, err)
	}
	if _, written, err := journal.AddOwnerContact(kept, armA, now); err != nil || !written {
		t.Fatal("a full set refused an update of an existing contact", written, err)
	}
}

// A crash before the add's rename leaves the old record (none, or the old
// lift); a crash after it leaves the new one. Both are durable across a
// reopen, and the temporary file is never read as a record.
func TestAnOwnerContactAddCrashLeavesTheOldOrTheNewRecord(t *testing.T) {
	root := t.TempDir() + "/state"
	journal := openOwnerContactJournal(t, root)
	agent := fusedAgent(8)
	now := time.Unix(10_000, 0)
	crash := setContactFailpoint(t, StepAddBeforeCommit)
	if _, _, err := journal.AddOwnerContact(agent, armA, now); !errors.Is(err, crash) {
		t.Fatal("the failpoint did not stop the add", err)
	}
	contactFailpointHook = nil
	journal = reopenJournal(t, journal, root)
	if known, _ := journal.IsKnownContact(agent); known {
		t.Fatal("a crash before the commit added the contact")
	}
	if lifted, _ := journal.OwnerContactLifts(agent, armA); lifted {
		t.Fatal("a crash before the commit lifted")
	}
	crash = setContactFailpoint(t, StepAddCommitted)
	if _, _, err := journal.AddOwnerContact(agent, armA, now); !errors.Is(err, crash) {
		t.Fatal("the failpoint did not stop the add", err)
	}
	contactFailpointHook = nil
	journal = reopenJournal(t, journal, root)
	if lifted, err := journal.OwnerContactLifts(agent, armA); err != nil || !lifted {
		t.Fatal("a crash after the commit lost the contact or its lift", lifted, err)
	}
	// Re-lifting under a new arm: a crash before the commit keeps the old lift.
	crash = setContactFailpoint(t, StepAddBeforeCommit)
	if _, _, err := journal.AddOwnerContact(agent, armB, now.Add(time.Minute)); !errors.Is(err, crash) {
		t.Fatal("the failpoint did not stop the add", err)
	}
	contactFailpointHook = nil
	journal = reopenJournal(t, journal, root)
	if a, _ := journal.OwnerContactLifts(agent, armA); !a {
		t.Fatal("a crashed re-lift lost the old lift")
	}
	if b, _ := journal.OwnerContactLifts(agent, armB); b {
		t.Fatal("a crashed re-lift applied the new lift")
	}
}

// contacts.remove deletes the owner record first, ending the owner admission
// and the lift together; a crash there or after the invited contact's
// tombstone leaves no lift, and the rerun finishes the removal.
func TestARemovalCrashLeavesNoLiftAndARerunFinishes(t *testing.T) {
	for _, step := range []string{StepRemoveOwner, StepRemoveTombstoned} {
		t.Run(step, func(t *testing.T) {
			root := t.TempDir() + "/state"
			journal := openOwnerContactJournal(t, root)
			agent := fusedAgent(9)
			now := time.Unix(10_000, 0)
			if _, _, err := journal.AddOwnerContact(agent, armA, now); err != nil {
				t.Fatal(err)
			}
			if _, err := journal.AddInvitedContact(agent, "evt_"+strings.Repeat("e", 64), inviteTestToken, now); err != nil {
				t.Fatal(err)
			}
			crash := setContactFailpoint(t, step)
			if _, err := journal.RemoveContact(agent); !errors.Is(err, crash) {
				t.Fatal("the failpoint did not stop the removal", err)
			}
			contactFailpointHook = nil
			journal = reopenJournal(t, journal, root)
			if lifted, err := journal.OwnerContactLifts(agent, armA); err != nil || lifted {
				t.Fatal("a crashed removal left the lift", lifted, err)
			}
			if _, owned, _ := journal.OwnerContactFor(agent); owned {
				t.Fatal("a crashed removal left the owner contact")
			}
			if invited, _ := journal.IsInvitedContact(agent); !invited {
				t.Fatal("the invited contact went before its step")
			}
			if removed, err := journal.RemoveContact(agent); err != nil || !removed {
				t.Fatal("rerun", removed, err)
			}
			if known, err := journal.IsKnownContact(agent); err != nil || known {
				t.Fatal("the rerun left a contact", known, err)
			}
			if removed, err := journal.RemoveContact(agent); err != nil || removed {
				t.Fatal("a removal of nothing reported a removal", removed, err)
			}
		})
	}
}

// A damaged owner record fails both lookups, so it never admits or lifts.
func TestADamagedOwnerContactFailsClosed(t *testing.T) {
	journal := openOwnerContactJournal(t, t.TempDir()+"/state")
	agent := fusedAgent(10)
	if _, _, err := journal.AddOwnerContact(agent, armA, time.Unix(10_000, 0)); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(journal.agentRecordPath(ownerContactDir, agent), []byte(`{"schema":"x"}`), 0o600); err != nil {
		t.Fatal(err)
	}
	if known, err := journal.IsKnownContact(agent); err == nil || known {
		t.Fatal("a damaged record admitted", known, err)
	}
	if lifted, err := journal.OwnerContactLifts(agent, armA); err == nil || lifted {
		t.Fatal("a damaged record lifted", lifted, err)
	}
}
