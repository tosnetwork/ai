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
	m := credentialManager(t, f, f.alice, admit)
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
	// Past every credential's expiry, the roster still admits the peer: the
	// record stays and the peer is still refused.
	f.clock.n.Store(int64(newer.Until + 1))
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("the removal lapsed while the peer was still admitted", e)
	}
	// Once nothing admits the peer, Prune retires the record.
	admitted = false
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	var record credentialRecord
	if e := m.store.read(routingName("revoked/"+f.bob.agent), &record); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("a revocation of a peer nothing admits was retained", e)
	}
	admitted = true
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal("a peer admitted again later stayed barred", e)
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
	if !ok || e != nil || !slices.Equal(view.Confirmed, []string{one.url, two.url}) || len(view.Pending) != 0 {
		t.Fatalf("ok=%v err=%v view=%+v", ok, e, view)
	}
}
