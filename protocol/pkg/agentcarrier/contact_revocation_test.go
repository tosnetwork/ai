package agentcarrier

import (
	"context"
	"errors"
	"os"
	"path/filepath"
	"slices"
	"testing"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// An owner revocation posts the contact credential's chain value after block
// 0 to every relay of the lane, is journaled before the first relay is told,
// retries a relay that was unavailable, and leaves no way to issue the peer a
// new contact credential until the revoked one has expired (section 6.3).
func TestContactRevocationReachesEveryRelayAndSticks(t *testing.T) {
	f := newFixture(t)
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	if _, ok, e := m.RevokeContact(t.Context(), f.bob.agent); ok || e != nil {
		t.Fatal("revoked a contact that was never issued", ok, e)
	}
	if _, _, e := m.RevokeContact(t.Context(), "agent_short"); !errors.Is(e, ErrRefused) {
		t.Fatal("malformed peer accepted", e)
	}
	issued, e := m.IssueContact(t.Context(), f.bob.agent)
	if e != nil {
		t.Fatal(e)
	}
	decoded, e := agenttransport.DecodeCredential(issued.wire)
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
	f.relays[relayTwo].revokeError = ErrUnavailable
	view, ok, e := m.RevokeContact(t.Context(), f.bob.agent)
	if !ok || e == nil || !slices.Equal(view.Confirmed, []string{relayOne}) || !slices.Equal(view.Pending, []string{relayTwo}) {
		t.Fatalf("first pass: ok=%v err=%v view=%+v", ok, e, view)
	}
	want := agentpacketrelay.Revocation{Chain: chains[1], Until: until}
	if one := f.relays[relayOne]; len(one.revocations) != 1 || one.revocations[0] != want || one.revokeAgent != f.alice.agent {
		t.Fatalf("relay one got %+v for %s", one.revocations, one.revokeAgent)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); !errors.Is(e, ErrRefused) {
		t.Fatal("a revoked peer was issued a new contact credential", e)
	}
	if _, e := m.Owner(t.Context(), relayOne); e != nil {
		t.Fatal("revocation broke the owner credential", e)
	}
	again, ok, e := m.RevokeContact(t.Context(), f.bob.agent)
	if !ok || e == nil || !slices.Equal(again.Confirmed, []string{relayOne}) {
		t.Fatalf("repeat while relay two is down: ok=%v err=%v view=%+v", ok, e, again)
	}
	f.relays[relayTwo].revokeError = nil
	if e := m.RetryRevocations(t.Context()); e != nil {
		t.Fatal(e)
	}
	if two := f.relays[relayTwo]; len(two.revocations) != 1 || two.revocations[0] != want {
		t.Fatalf("relay two got %+v", two.revocations)
	}
	if len(f.relays[relayOne].revocations) != 1 {
		t.Fatal("a confirmed relay was told twice", len(f.relays[relayOne].revocations))
	}
	if e := m.RetryRevocations(t.Context()); e != nil || len(f.relays[relayTwo].revocations) != 1 {
		t.Fatal("a fully confirmed revocation was posted again", e)
	}
	f.clock.n.Store(int64(until))
	if e := m.Prune(t.Context()); e != nil {
		t.Fatal(e)
	}
	var record credentialRecord
	if e := m.store.read(routingName("revoked/"+f.bob.agent), &record); !errors.Is(e, os.ErrNotExist) {
		t.Fatal("expired revocation retained", e)
	}
	if _, e := m.IssueContact(t.Context(), f.bob.agent); e != nil {
		t.Fatal("a peer stayed barred after its revoked credential expired", e)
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
	view, ok, e := m.RevokeContact(t.Context(), f.bob.agent)
	if !ok || e != nil || !slices.Equal(view.Confirmed, []string{one.url, two.url}) || len(view.Pending) != 0 {
		t.Fatalf("ok=%v err=%v view=%+v", ok, e, view)
	}
}
