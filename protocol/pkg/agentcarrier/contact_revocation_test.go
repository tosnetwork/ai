package agentcarrier

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

const retiredRelay = "https://relay-retired.example"

func chainOf(t *testing.T, c Credential) agentpacketrelay.Revocation {
	t.Helper()
	decoded, e := agenttransport.DecodeCredential(c.wire)
	if e != nil {
		t.Fatal(e)
	}
	chains, e := decoded.ChainValues()
	if e != nil || len(chains) < 2 {
		t.Fatal(chains, e)
	}
	until, e := decoded.NotAfter()
	if e != nil {
		t.Fatal(e)
	}
	return agentpacketrelay.Revocation{Chain: chains[1], Until: until}
}

// An owner revocation names every live contact credential issued to the peer,
// the current one and the one its renewal superseded, and posts them in one
// request to every relay of the lane and to a retired relay still in its
// section 9.4 window. A relay that was down is retried; a confirmed relay is
// not told twice; the peer gets no new credential, also after a restart; and
// while the peer is still admitted (the config roster) the record outlives the
// credentials' expiry, so the removal does not lapse (section 6.3).
func TestContactRevocationNamesEveryCredentialAndSticks(t *testing.T) {
	f := newFixture(t)
	f.relays[retiredRelay] = newRelay()
	admitted := true
	admit := func(context.Context, string) error {
		if !admitted {
			return ErrRefused
		}
		return nil
	}
	onRoster := true
	roster := func(string) bool { return onRoster }
	m := credentialManager(t, f, f.alice, admit)
	m.SetRoster(roster, nil)
	if _, ok, e := m.RevokeContact(t.Context(), f.bob.agent, nil); ok || e != nil {
		t.Fatal("revoked a contact that was never issued", ok, e)
	}
	if _, _, e := m.RevokeContact(t.Context(), "agent_short", nil); !errors.Is(e, ErrRefused) {
		t.Fatal("malformed peer accepted", e)
	}
	first, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	f.clock.n.Store(int64(start + uint64(ContactLifetime/time.Second)/2 + 1))
	second, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	older, newer := chainOf(t, first), chainOf(t, second)
	if older.Chain == newer.Chain {
		t.Fatal("renewal kept the chain value")
	}
	retired := []RelayTarget{{URL: retiredRelay, Until: newer.Until + 86400}}
	f.relays[relayTwo].revokeError = ErrUnavailable
	view, ok, e := m.RevokeContact(t.Context(), f.bob.agent, retired)
	if !ok || e == nil || view.Entries != 2 || !slices.Equal(view.Confirmed, []string{relayOne, retiredRelay}) || !slices.Equal(view.Pending, []string{relayTwo}) {
		t.Fatalf("first pass: ok=%v err=%v view=%+v", ok, e, view)
	}
	want := []agentpacketrelay.Revocation{newer, older}
	for _, url := range []string{relayOne, retiredRelay} {
		if r := f.relays[url]; !slices.Equal(r.revocations, want) || r.revokeAgent != f.alice.agent {
			t.Fatalf("%s got %+v for %s", url, r.revocations, r.revokeAgent)
		}
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a revoked peer was issued a new contact credential", e)
	}
	if _, e := m.Owner(t.Context(), relayOne); e != nil {
		t.Fatal("revocation broke the owner credential", e)
	}
	// Reopening the lane's store keeps the revocation and its refusal.
	if e := m.Close(); e != nil {
		t.Fatal(e)
	}
	m, e = OpenCredentialManager(t.Context(), f.config, f.alice.transport, admit)
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() { _ = m.Close() })
	m.SetRoster(roster, nil)
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a reopened lane issued a revoked peer a credential", e)
	}
	f.relays[relayTwo].revokeError = nil
	if e := m.RetryRevocations(t.Context(), nil); e != nil {
		t.Fatal(e)
	}
	if two := f.relays[relayTwo]; !slices.Equal(two.revocations, want) {
		t.Fatalf("relay two got %+v", two.revocations)
	}
	if e := m.RetryRevocations(t.Context(), nil); e != nil || len(f.relays[relayOne].revocations) != 2 || len(f.relays[relayTwo].revocations) != 2 {
		t.Fatal("a confirmed relay was told twice", e)
	}
	// Past every credential's expiry, the roster still names the peer: the
	// record stays and the peer is still refused (decision 59).
	f.clock.n.Store(int64(newer.Until + 1))
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("the removal lapsed while the roster still named the peer", e)
	}
	// Once the roster no longer names the peer, Prune retires the record,
	// even though another admission (an invite) still admits it.
	onRoster = false
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	var record credentialRecord
	if e := m.store.read(routingName("revoked/"+f.bob.agent), &record); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("a revocation of a peer off the roster was retained", e)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal("a peer admitted again later stayed barred", e)
	}
	_ = admitted
}

// Re-admitting a removed Agent (a fresh invite or an owner admission) does
// not reach relay carriage until its revoked credentials have expired: inside
// the horizon IssueContact is refused; after it, a peer off the roster that is
// admitted again gets a credential; a peer still on the roster is refused
// until it leaves the roster. A repeated removal is posted to every relay
// again, and the revocation keeps reaching a relay that missed it.
func TestReadmissionWaitsForTheRevocationHorizon(t *testing.T) {
	f := newFixture(t)
	admitted, onRoster := true, false
	m := credentialManager(t, f, f.alice, func(context.Context, string) error {
		if !admitted {
			return ErrRefused
		}
		return nil
	})
	m.SetRoster(func(string) bool { return onRoster }, nil)
	issued, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	f.relays[relayTwo].revokeError = ErrUnavailable
	if _, ok, _ := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok {
		t.Fatal("not revoked")
	}
	// The owner removes the contact; later it is admitted again (the
	// admission callback says yes once more), inside the horizon.
	f.clock.n.Add(3600)
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a re-admitted Agent got a credential inside the revocation horizon", e)
	}
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("prune inside the horizon ended the revocation", e)
	}
	// A repeated removal is told to every relay again; the relay that was
	// down hears it once it is back.
	if _, ok, _ := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok {
		t.Fatal("a repeated removal of a revoked Agent reported nothing to revoke")
	}
	if n := len(f.relays[relayOne].revocations); n != 2 {
		t.Fatalf("relay one heard the repeated removal %d times in all", n)
	}
	f.relays[relayTwo].revokeError = nil
	if e := m.RetryRevocations(t.Context(), nil); e != nil {
		t.Fatal(e)
	}
	if two := f.relays[relayTwo]; len(two.revocations) != 1 || two.revocations[0] != chainOf(t, issued) {
		t.Fatalf("relay two got %+v", two.revocations)
	}
	// Past the horizon, a peer still on the roster stays refused ...
	onRoster = true
	f.clock.n.Store(int64(chainOf(t, issued).Until + 1))
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a roster peer got a credential before leaving the roster", e)
	}
	// ... and one taken off the roster and admitted again gets one.
	onRoster = false
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal("a re-admitted peer past the horizon is still refused", e)
	}
}

// Folding the same live issued credential into a standing revocation again,
// as when a revocation was interrupted after journaling but before removing
// the issued record, names each chain value once: the record's Previous has no
// duplicate and no copy of its own credential, and the request carries
// distinct entries, so duplicates never count toward the bounds.
func TestRevocationFoldNamesEachChainOnce(t *testing.T) {
	f := newFixture(t)
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	first, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	f.clock.n.Store(int64(start + uint64(ContactLifetime/time.Second)/2 + 1))
	second, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	older, newer := chainOf(t, first), chainOf(t, second)
	issuedName := routingName("issued/" + f.bob.agent)
	var issued credentialRecord
	if e := m.store.read(issuedName, &issued); e != nil {
		t.Fatal(e)
	}
	if _, ok, e := m.RevokeContact(t.Context(), f.bob.agent, nil); !ok || e != nil {
		t.Fatal("not revoked", ok, e)
	}
	want := []agentpacketrelay.Revocation{newer, older}
	for round := 0; round < 2; round++ {
		if e := m.store.write(issuedName, issued); e != nil {
			t.Fatal(e)
		}
		f.relays[relayOne].revocations = nil
		view, ok, e := m.RevokeContact(t.Context(), f.bob.agent, nil)
		if !ok || e != nil || view.Entries != 2 {
			t.Fatalf("round %d: ok=%v err=%v view=%+v", round, ok, e, view)
		}
		var record credentialRecord
		if e := m.store.read(routingName("revoked/"+f.bob.agent), &record); e != nil {
			t.Fatal(e)
		}
		if !slices.Equal(record.Previous, []supersededCredential{{Chain: older.Chain, Until: older.Until}}) {
			t.Fatalf("round %d: Previous=%+v", round, record.Previous)
		}
		if got := f.relays[relayOne].revocations; !slices.Equal(got, want) {
			t.Fatalf("round %d: request carried %+v", round, got)
		}
	}
	// A record already holding duplicates still yields distinct entries.
	var record credentialRecord
	name := routingName("revoked/" + f.bob.agent)
	if e := m.store.read(name, &record); e != nil {
		t.Fatal(e)
	}
	record.Previous = append(record.Previous, supersededCredential{Chain: newer.Chain, Until: newer.Until}, record.Previous[0])
	entries, e := revocationEntries(record, uint64(f.clock.n.Load()))
	if e != nil || !slices.Equal(entries, want) {
		t.Fatalf("entries=%+v err=%v", entries, e)
	}
}

// The superseded bound counts distinct chains: a fold whose lists overlap so
// that their sum exceeds maxSuperseded, while the distinct chains are exactly
// maxSuperseded, succeeds; one more distinct chain is refused with
// ErrCapacity rather than dropped.
func TestRevocationFoldBoundCountsDistinctChains(t *testing.T) {
	f := newFixture(t)
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal(e)
	}
	var record credentialRecord
	if e := m.store.read(routingName("issued/"+f.bob.agent), &record); e != nil {
		t.Fatal(e)
	}
	own, e := contactChain(record)
	if e != nil {
		t.Fatal(e)
	}
	chain := func(i int) supersededCredential {
		return supersededCredential{Chain: [32]byte{0xee, byte(i)}, Until: record.Until}
	}
	record.Previous = nil
	for i := 0; i < maxSuperseded; i++ {
		record.Previous = append(record.Previous, chain(i))
	}
	// kept repeats every chain record names, and the record's own chain.
	kept := append(slices.Clone(record.Previous), own)
	folded, e := foldSuperseded(record, kept)
	if e != nil || len(folded) != maxSuperseded {
		t.Fatalf("duplicates at the bound: %d entries, err=%v", len(folded), e)
	}
	if _, e := foldSuperseded(record, append(kept, chain(maxSuperseded))); !errors.Is(e, ErrCapacity) {
		t.Fatalf("one distinct chain past the bound: %v", e)
	}
}

// A renewal that would push a live credential out of the bounded list is
// refused and reported; the current credential stays in use.
func TestRenewalIsRefusedAtTheSupersededBound(t *testing.T) {
	f := newFixture(t)
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	var notices []string
	m.SetRoster(nil, func(text string) { notices = append(notices, text) })
	first, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	name := routingName("issued/" + f.bob.agent)
	var record credentialRecord
	if e := m.store.read(name, &record); e != nil {
		t.Fatal(e)
	}
	for i := 0; i < maxSuperseded; i++ {
		record.Previous = append(record.Previous, supersededCredential{Chain: [32]byte{byte(i + 1)}, Until: record.Until})
	}
	if e := m.store.write(name, record); e != nil {
		t.Fatal(e)
	}
	f.clock.n.Store(int64(start + uint64(ContactLifetime/time.Second)/2 + 1))
	again, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil || string(again.wire) != string(first.wire) || len(notices) != 1 {
		t.Fatalf("renewal at the bound: err=%v same=%v notices=%v", e, string(again.wire) == string(first.wire), notices)
	}
}

// Against two real V2 relays, the lane's owner credential posts the revocation
// and both relays accept it (204).
func TestContactRevocationIsAcceptedByRealV2Relays(t *testing.T) {
	f := newFixture(t)
	one := &restartRelay{f: f, root: filepath.Join(f.config.StateDir, "service-one")}
	two := &restartRelay{f: f, root: filepath.Join(f.config.StateDir, "service-two")}
	one.start(t)
	two.start(t)
	defer one.stop(t)
	defer two.stop(t)
	clients := map[string]*agentpacketrelay.V2Client{one.url: one.client, two.url: two.client}
	c := f.config
	c.StateDir = t.TempDir()
	if e := os.Chmod(c.StateDir, 0700); e != nil {
		t.Fatal(e)
	}
	c.Relays = []string{one.url, two.url}
	c.Relay = func(url string) (Relay, error) {
		client, ok := clients[url]
		if !ok {
			return nil, ErrUnavailable
		}
		return client, nil
	}
	m, e := OpenCredentialManager(t.Context(), c, f.alice.transport, func(context.Context, string) error { return nil })
	if e != nil {
		t.Fatal(e)
	}
	defer func() {
		if e := m.Close(); e != nil {
			t.Error(e)
		}
	}()
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal(e)
	}
	f.clock.n.Add(1)
	view, ok, e := m.RevokeContact(t.Context(), f.bob.agent, nil)
	want := []string{one.url, two.url}
	slices.Sort(want)
	if !ok || e != nil || !slices.Equal(slices.Sorted(slices.Values(view.Confirmed)), want) || len(view.Pending) != 0 {
		t.Fatalf("ok=%v err=%v view=%+v", ok, e, view)
	}
}
