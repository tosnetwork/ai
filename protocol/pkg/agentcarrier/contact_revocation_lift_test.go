package agentcarrier

import (
	"context"
	"errors"
	"slices"
	"strings"
	"sync"
	"testing"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
)

// ownerLifts models the owner contact set's lifts (Messenger Transport V2
// section 13.3): peer to the arm its record names.
type ownerLifts struct {
	mu    sync.Mutex
	arms  map[string]string
	err   error
	calls int
}

func newOwnerLifts() *ownerLifts { return &ownerLifts{arms: map[string]string{}} }

func (l *ownerLifts) lift(peer, arm string) (bool, error) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.calls++
	if l.err != nil {
		return false, l.err
	}
	named, ok := l.arms[peer]
	return ok && arm != "" && named == arm, nil
}

func (l *ownerLifts) set(peer, arm string) {
	l.mu.Lock()
	defer l.mu.Unlock()
	l.arms[peer] = arm
}

func standingArm(t *testing.T, m *CredentialManager, peer string) string {
	t.Helper()
	arm, standing, e := m.StandingRevocation(t.Context(), peer)
	if e != nil || !standing || len(arm) != 32 || strings.Trim(arm, "0123456789abcdef") != "" {
		t.Fatalf("standing revocation: arm=%q standing=%v err=%v", arm, standing, e)
	}
	return arm
}

func revokedRecord(t *testing.T, m *CredentialManager, peer string) credentialRecord {
	t.Helper()
	var record credentialRecord
	if e := m.store.read(routingName("revoked/"+peer), &record); e != nil {
		t.Fatal(e)
	}
	clear(record.Seed)
	return record
}

func chainsOf(entries []agentpacketrelay.Revocation) [][32]byte {
	out := make([][32]byte, 0, len(entries))
	for _, e := range entries {
		out = append(out, e.Chain)
	}
	return out
}

// An owner lift that names the record's current arm clears only the issuance
// bar: the record, its targets and its confirmations are unchanged, and a
// relay that missed the revocation still hears it on the next pass. A later
// removal re-arms the record, names the credential issued after the lift and
// the one revoked before it once each, and bars again until a lift names the
// new arm.
func TestAnOwnerLiftClearsOnlyTheIssuanceBarAndARemovalReArmsIt(t *testing.T) {
	f := newFixture(t)
	lifts := newOwnerLifts()
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	m.SetRevocationLift(lifts.lift)
	if _, standing, e := m.StandingRevocation(t.Context(), f.bob.agent); standing || e != nil {
		t.Fatal("a revocation stands before any removal", standing, e)
	}
	if _, _, e := m.StandingRevocation(t.Context(), "agent_short"); !errors.Is(e, ErrRefused) {
		t.Fatal("malformed peer accepted", e)
	}
	first, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	f.relays[relayTwo].revokeError = ErrUnavailable
	if _, ok, _ := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok {
		t.Fatal("not revoked")
	}
	armA := standingArm(t, m, f.bob.agent)
	before := revokedRecord(t, m, f.bob.agent)
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("issued with no lift", e)
	}
	lifts.set(f.bob.agent, strings.Repeat("f", 32))
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a lift naming another arm lifted the bar", e)
	}
	if lifted, e := m.RevocationLifted(t.Context(), f.bob.agent); e != nil || lifted {
		t.Fatal("reported lifted under a lift of another arm", lifted, e)
	}
	lifts.set(f.bob.agent, armA)
	if lifted, e := m.RevocationLifted(t.Context(), f.bob.agent); e != nil || !lifted {
		t.Fatal("a lift naming the current arm is not reported", lifted, e)
	}
	second, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal("a lift naming the current arm did not lift the bar", e)
	}
	after := revokedRecord(t, m, f.bob.agent)
	if after.Arm != before.Arm || !slices.Equal(after.Relays, before.Relays) || !slices.Equal(after.Targets, before.Targets) ||
		!slices.Equal(after.Wire, before.Wire) || !slices.Equal(after.Previous, before.Previous) {
		t.Fatalf("the lift edited the revocation record:\nbefore %+v\nafter  %+v", before, after)
	}
	// The relay that was down still hears the revocation of the first
	// credential, after the lift.
	f.relays[relayTwo].revokeError = nil
	if e := m.RetryRevocations(t.Context(), nil); e != nil {
		t.Fatal(e)
	}
	if got := f.relays[relayTwo].revocations; !slices.Equal(chainsOf(got), [][32]byte{chainOf(t, first).Chain}) {
		t.Fatalf("pending relay after the lift got %+v", got)
	}
	// A removal after the lift re-arms the record and names both credentials.
	if _, ok, e := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok || e != nil {
		t.Fatal("removal after a lift", ok, e)
	}
	armB := standingArm(t, m, f.bob.agent)
	if armB == armA {
		t.Fatal("a removal kept the arm a lift names")
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a stale lift survived a later removal", e)
	}
	want := [][32]byte{chainOf(t, second).Chain, chainOf(t, first).Chain}
	if got := chainsOf(f.relays[relayOne].revocations[1:]); !slices.Equal(got, want) {
		t.Fatalf("the second removal named %x, want %x", got, want)
	}
	lifts.set(f.bob.agent, armB)
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal("a lift of the new arm did not lift it", e)
	}
}

// A peer the config roster names stays sticky-revoked even with an owner lift
// naming the current arm (decision Q16); once the roster no longer names it,
// the recorded lift takes effect without another owner operation.
func TestTheRosterHoldsALiftBack(t *testing.T) {
	f := newFixture(t)
	lifts := newOwnerLifts()
	onRoster := true
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	m.SetRoster(func(string) bool { return onRoster }, nil)
	m.SetRevocationLift(lifts.lift)
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal(e)
	}
	if _, ok, _ := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok {
		t.Fatal("not revoked")
	}
	lifts.set(f.bob.agent, standingArm(t, m, f.bob.agent))
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a roster peer was lifted", e)
	}
	if lifted, e := m.RevocationLifted(t.Context(), f.bob.agent); e != nil || lifted {
		t.Fatal("a roster peer was reported lifted", lifted, e)
	}
	onRoster = false
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal("the recorded lift did not apply once the roster dropped the peer", e)
	}
}

// An error reading the owner contact set refuses the issue; it never counts
// as lifted. A record without an arm cannot be lifted, and a lane without a
// lift predicate lifts nothing.
func TestALiftThatCannotBeReadOrNamedNeverLifts(t *testing.T) {
	f := newFixture(t)
	lifts := newOwnerLifts()
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	m.SetRevocationLift(lifts.lift)
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal(e)
	}
	if _, ok, _ := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok {
		t.Fatal("not revoked")
	}
	arm := standingArm(t, m, f.bob.agent)
	lifts.set(f.bob.agent, arm)
	lifts.err = errors.New("contact set unreadable")
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrUnavailable) || lifts.calls == 0 {
		t.Fatal("an unreadable lift was not consulted, or counted as lifted", e, lifts.calls)
	}
	lifts.err = nil
	m.SetRevocationLift(nil)
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a lane without a lift predicate lifted", e)
	}
	m.SetRevocationLift(lifts.lift)
	record := revokedRecord(t, m, f.bob.agent)
	record.Arm = ""
	if e := m.store.write(routingName("revoked/"+f.bob.agent), record); e != nil {
		t.Fatal(e)
	}
	if got, standing, e := m.StandingRevocation(t.Context(), f.bob.agent); got != "" || !standing || e != nil {
		t.Fatal("an unarmed record", got, standing, e)
	}
	// Even a predicate that would lift any arm cannot lift an unarmed record.
	m.SetRevocationLift(func(string, string) (bool, error) { return true, nil })
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("an unarmed record was lifted", e)
	}
}

// A crash between a removal's two writes (the re-armed revocation record, then
// the issued record's removal) leaves the peer barred under the new arm, also
// after the lane reopens; the rerun names each credential once.
func TestARemovalCrashBetweenItsWritesStaysBarred(t *testing.T) {
	f := newFixture(t)
	lifts := newOwnerLifts()
	admit := func(context.Context, string) error { return nil }
	m := credentialManager(t, f, f.alice, admit)
	m.SetRevocationLift(lifts.lift)
	first, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	if _, ok, _ := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok {
		t.Fatal("not revoked")
	}
	armA := standingArm(t, m, f.bob.agent)
	lifts.set(f.bob.agent, armA)
	second, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	crash := errors.New("crash")
	revocationJournaled = func() error { return crash }
	t.Cleanup(func() { revocationJournaled = nil })
	if _, _, e := m.RevokeContact(t.Context(), f.bob.agent, nil); !errors.Is(e, crash) {
		t.Fatal("the failpoint did not stop the removal", e)
	}
	revocationJournaled = nil
	if e := m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = OpenCredentialManager(t.Context(), f.config, f.alice.transport, admit)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = m.Close() })
	m.SetRevocationLift(lifts.lift)
	if arm := standingArm(t, m, f.bob.agent); arm == armA {
		t.Fatal("the crashed removal left the lifted arm in place")
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a crash between the removal's writes left the peer lifted", e)
	}
	before := len(f.relays[relayOne].revocations)
	if _, ok, e := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok || e != nil {
		t.Fatal("rerun", ok, e)
	}
	want := [][32]byte{chainOf(t, second).Chain, chainOf(t, first).Chain}
	if got := chainsOf(f.relays[relayOne].revocations[before:]); !slices.Equal(got, want) {
		t.Fatalf("the rerun named %x, want each credential once: %x", got, want)
	}
	var issued credentialRecord
	if e := m.store.read(routingName("issued/"+f.bob.agent), &issued); e == nil {
		t.Fatal("the rerun left the issued record")
	}
}
