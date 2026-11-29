package agentcarrier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"os"
	"path/filepath"
	"reflect"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

type fakeDirectory struct {
	published     [][]byte
	beforePublish func([]byte)
	records       map[[32]byte][]byte
	reads         int
	failure       error
}

func (d *fakeDirectory) HintIndex(context.Context, string) ([]agentpacketrelay.HintIndexEntry, error) {
	d.reads++
	if d.failure != nil {
		return nil, d.failure
	}
	out := []agentpacketrelay.HintIndexEntry{}
	for digest, raw := range d.records {
		h, e := agenttransport.DecodeHintRecord(raw)
		if e != nil {
			return nil, e
		}
		out = append(out, agentpacketrelay.HintIndexEntry{Digest: digest, IssuedAt: h.Hint.IssuedAt, Length: uint32(len(raw))})
	}
	return out, nil
}
func (d *fakeDirectory) HintRecord(_ context.Context, _ string, h [32]byte) ([]byte, error) {
	raw, ok := d.records[h]
	if !ok {
		return nil, ErrNoRoute
	}
	return bytes.Clone(raw), nil
}
func (d *fakeDirectory) PublishHint(_ context.Context, raw []byte) error {
	if d.beforePublish != nil {
		d.beforePublish(raw)
	}
	d.published = append(d.published, bytes.Clone(raw))
	return d.failure
}
func directoryRecord(t *testing.T, f *fixture, route Route) []byte {
	t.Helper()
	h, e := agenttransport.DecodeHintRecord(route.HintRecord)
	if e != nil {
		t.Fatal(e)
	}
	raw, e := f.verifier.BuildHintRecord(t.Context(), h.Hint, []agenttransport.HintObject{{Kind: agenttransport.RailCard, Bytes: route.CardPacket}}, f.bob.transport, agenttransport.PublishOptions{})
	if e != nil {
		t.Fatal(e)
	}
	return raw
}
func resolverFixture(t *testing.T, f *fixture) (*Resolver, map[string]*fakeDirectory) {
	t.Helper()
	dirs := map[string]*fakeDirectory{relayOne: {records: map[[32]byte][]byte{}}, relayTwo: {records: map[[32]byte][]byte{}}}
	r, e := OpenResolver(f.lane, ResolverConfig{Directories: []string{relayOne, relayTwo}, Directory: func(u string) (Directory, error) {
		d, ok := dirs[u]
		if !ok {
			return nil, ErrUnavailable
		}
		return d, nil
	}})
	if e != nil {
		t.Fatal(e)
	}
	t.Cleanup(func() {
		if e := r.Close(); e != nil {
			t.Error(e)
		}
	})
	return r, dirs
}
func addDirectoryHint(t *testing.T, d *fakeDirectory, raw []byte) {
	t.Helper()
	h, e := agenttransport.DecodeHintRecord(raw)
	if e != nil {
		t.Fatal(e)
	}
	wire, e := h.Hint.Delegation.Encode()
	if e != nil {
		t.Fatal(e)
	}
	d.records[sha256.Sum256(wire)] = raw
}

func TestResolutionUsesVerifiedCacheThenContactThenBothDirectories(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	contact := f.peerRoute()
	raw := directoryRecord(t, f, contact)
	addDirectoryHint(t, dirs[relayTwo], raw)
	route, e := r.Resolve(t.Context(), f.bob.agent, Route{})
	if e != nil || !bytes.Equal(route.HintRecord, raw) || dirs[relayOne].reads != 1 || dirs[relayTwo].reads != 1 {
		t.Fatal(e, dirs[relayOne].reads, dirs[relayTwo].reads)
	}
	dirs[relayOne].failure = ErrUnavailable
	dirs[relayTwo].failure = ErrUnavailable
	route, e = r.Resolve(t.Context(), f.bob.agent, Route{})
	if e != nil || !bytes.Equal(route.HintRecord, raw) || dirs[relayTwo].reads != 1 {
		t.Fatal("verified cache missed", e)
	}
	f.clock.n.Store(int64(start + 21600))
	if _, e = r.Resolve(t.Context(), f.bob.agent, Route{CardPacket: contact.CardPacket}); !errors.Is(e, ErrNoRoute) {
		t.Fatal("expired route or card supplied routing", e)
	}
}
func TestContactCardAloneNeverSuppliesARoute(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	contact := f.peerRoute()
	if _, e := r.Resolve(t.Context(), f.bob.agent, Route{CardPacket: contact.CardPacket}); !errors.Is(e, ErrNoRoute) {
		t.Fatal(e)
	}
	if dirs[relayOne].reads != 1 || dirs[relayTwo].reads != 1 {
		t.Fatal("both directory lookups are required")
	}
	route, e := r.Resolve(t.Context(), f.bob.agent, contact)
	if e != nil || !bytes.Equal(route.HintRecord, contact.HintRecord) || dirs[relayTwo].reads != 1 {
		t.Fatal("valid contact hint lost priority", e)
	}
}
func TestResolutionRefusesUnsignedAndWrongAgentHints(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	contact := f.peerRoute()
	raw := directoryRecord(t, f, contact)
	record, e := agenttransport.DecodeHintRecord(raw)
	if e != nil {
		t.Fatal(e)
	}
	record.Hint.Signature[0] ^= 1
	bad, e := record.Encode()
	if e != nil {
		t.Fatal(e)
	}
	addDirectoryHint(t, dirs[relayOne], bad)
	if _, e = r.Resolve(t.Context(), f.bob.agent, Route{HintRecord: bad, CardPacket: contact.CardPacket}); !errors.Is(e, ErrNoRoute) {
		t.Fatal(e)
	}
	addDirectoryHint(t, dirs[relayTwo], raw)
	if _, e = r.Resolve(t.Context(), f.alice.agent, contact); !errors.Is(e, ErrNoRoute) {
		t.Fatal("another Agent's hint supplied a route", e)
	}
}
func TestRoutingInventoryRefusesMissingUsedRecordAndMixedIdentity(t *testing.T) {
	f := newFixture(t)
	root := filepath.Join(f.config.StateDir, "routing-test")
	s, e := openRoutingStore(root, f.lane.identity())
	if e != nil {
		t.Fatal(e)
	}
	name := routingName("one")
	if e = s.write(name, map[string]string{"one": "two"}); e != nil {
		t.Fatal(e)
	}
	if e = s.disk.remove(name); e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	if opened, e := openRoutingStore(root, f.lane.identity()); e == nil {
		if closeErr := opened.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		t.Fatal("missing indexed record accepted")
	}
	other := filepath.Join(f.config.StateDir, "other")
	s, e = openRoutingStore(other, f.lane.identity())
	if e != nil {
		t.Fatal(e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	id := f.lane.identity()
	id.Kind = Chat
	if opened, e := openRoutingStore(other, id); e == nil {
		if closeErr := opened.Close(); closeErr != nil {
			t.Fatal(closeErr)
		}
		t.Fatal("mixed lane accepted")
	}
	info, e := os.Stat(filepath.Join(other, "identity"))
	if e != nil || info.Mode().Perm() != 0600 {
		t.Fatal(info, e)
	}
}

func TestResolverRequiresTwoDirectoriesAndProductionRelays(t *testing.T) {
	f := newFixture(t)
	_, e := OpenResolver(f.lane, ResolverConfig{Directories: []string{relayOne}, Directory: func(string) (Directory, error) { return &fakeDirectory{}, nil }})
	if !errors.Is(e, ErrConfig) {
		t.Fatal("single directory accepted", e)
	}
	r, _ := resolverFixture(t, f)
	contact := f.peerRoute()
	h, e := agenttransport.DecodeHintRecord(contact.HintRecord)
	if e != nil {
		t.Fatal(e)
	}
	h.Hint.Relays = []string{relayOne}
	h.Hint, e = agenttransport.SignHint(h.Hint, f.bob.transport)
	if e != nil {
		t.Fatal(e)
	}
	contact.HintRecord, e = h.Encode()
	if e != nil {
		t.Fatal(e)
	}
	if _, e = r.Resolve(t.Context(), f.bob.agent, contact); !errors.Is(e, ErrNoRoute) {
		t.Fatal("single-relay hint accepted without test mode", e)
	}
	r.config.TestSingleRelay = true
	if _, e = r.Resolve(t.Context(), f.bob.agent, contact); e != nil {
		t.Fatal("explicit pinned test configuration refused", e)
	}
}
func TestResolutionCarriesFreshnessThroughCardVerification(t *testing.T) {
	f := newFixture(t)
	r, _ := resolverFixture(t, f)
	contact := f.peerRoute()
	// Keep the first candidate as the selected, newer card. A later failed
	// candidate must not let that earlier pass escape after its deadline.
	if _, e := r.Resolve(t.Context(), f.bob.agent, contact); e != nil {
		t.Fatal(e)
	}
	packet, e := agentpacket.DecodeJSON(contact.CardPacket)
	if e != nil {
		t.Fatal(e)
	}
	older, e := agentpacketseal.DecodeKeyCard(packet.Payload)
	if e != nil {
		t.Fatal(e)
	}
	older.NotBeforeUnix--
	candidate := f.cardPacket(f.bob, older)
	f.clock.n.Store(int64(start + 599))
	f.resolver.mu.Lock()
	f.resolver.failure = agenttransport.ErrUnavailable
	f.resolver.mu.Unlock()
	reads := 0
	f.lane.config.VerifyCard = func(ctx context.Context, raw []byte, now time.Time) (agentpacketseal.RecipientKey, agentpacketseal.KeyCard, error) {
		reads++
		if reads == 2 {
			f.clock.n.Store(int64(start + 601))
		}
		return f.verifyCard(ctx, raw, now)
	}
	if _, e := r.Resolve(t.Context(), f.bob.agent, Route{CardPacket: candidate}); !errors.Is(e, ErrNoRoute) {
		t.Fatal("stale earlier candidate escaped a later read", e)
	}
	if reads != 2 {
		t.Fatal("both candidates were not reached", reads)
	}
}

func TestPrivateContactHintKeepsItsVerifiedCardAcrossResolution(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	contact := f.peerRoute()
	first, e := r.Resolve(t.Context(), f.bob.agent, contact)
	if e != nil {
		t.Fatal(e)
	}
	dirs[relayOne].failure = ErrUnavailable
	dirs[relayTwo].failure = ErrUnavailable
	cached, e := r.Resolve(t.Context(), f.bob.agent, Route{})
	if e != nil || !bytes.Equal(first.CardPacket, cached.CardPacket) {
		t.Fatal("private contact card disappeared from verified cache", e)
	}
}

func TestSameDelegationHintTiesUseTheFrozenHintOrdering(t *testing.T) {
	f := newFixture(t)
	d, e := agenttransport.DecodeDelegation(f.bob.wire)
	if e != nil {
		t.Fatal(e)
	}
	var base []byte
	var first agenttransport.Hint
	for i := uint64(0); i < 128; i++ {
		h, e := agenttransport.SignHint(agenttransport.Hint{Delegation: d, IssuedAt: start, ExpiresAt: start + 21600 - i, Relays: []string{relayOne, relayTwo}}, f.bob.transport)
		if e != nil {
			t.Fatal(e)
		}
		raw, e := (agenttransport.HintRecord{Hint: h, Objects: []agenttransport.HintObject{}}).Encode()
		if e != nil {
			t.Fatal(e)
		}
		if i == 0 {
			base = raw
			first = h
			continue
		}
		order, e := agenttransport.CompareHints(h, first)
		if e != nil {
			t.Fatal(e)
		}
		a, b := sha256.Sum256(raw), sha256.Sum256(base)
		rawGreater := bytes.Compare(a[:], b[:]) > 0
		if rawGreater != (order > 0) {
			if hintNewer(raw, base) != (order > 0) {
				t.Fatal("record hash overrode the canonical hint order")
			}
			return
		}
	}
	t.Fatal("tie fixture did not distinguish hint bytes from record bytes")
}

// Lookup verifies a route as Resolve does and writes nothing: a peer only
// looked at gets no cache entry, and an entry already cached keeps its
// records and its place in the eviction order, so looking at peers evicts no
// route.
func TestLookupLeavesTheRouteCacheUnchanged(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	raw := directoryRecord(t, f, f.peerRoute())
	addDirectoryHint(t, dirs[relayTwo], raw)
	snapshot := func() map[string]peerHints {
		t.Helper()
		if e := r.store.lock(t.Context()); e != nil {
			t.Fatal(e)
		}
		defer r.store.unlock()
		index, e := r.store.index()
		if e != nil {
			t.Fatal(e)
		}
		entries := map[string]peerHints{}
		for _, name := range index.Names {
			var entry peerHints
			if e := r.store.read(name, &entry); e != nil {
				t.Fatal(e)
			}
			entries[name] = entry
		}
		return entries
	}
	route, e := r.Lookup(t.Context(), f.bob.agent, Route{})
	if e != nil || !bytes.Equal(route.HintRecord, raw) {
		t.Fatalf("lookup: %v", e)
	}
	if cached := snapshot(); len(cached) != 0 {
		t.Fatalf("a lookup cached %d routes", len(cached))
	}
	if _, e := r.Resolve(t.Context(), f.bob.agent, Route{}); e != nil {
		t.Fatal(e)
	}
	before := snapshot()
	if len(before) != 1 {
		t.Fatalf("a resolution cached %d routes", len(before))
	}
	f.clock.n.Add(60)
	if _, e := r.Lookup(t.Context(), f.bob.agent, Route{CardPacket: f.peerRoute().CardPacket}); e != nil {
		t.Fatalf("lookup of a cached peer: %v", e)
	}
	after := snapshot()
	for name, entry := range before {
		if after[name].Touched != entry.Touched || len(after[name].Records) != len(entry.Records) ||
			!bytes.Equal(after[name].Records[0], entry.Records[0]) {
			t.Fatalf("a lookup changed the cached route %s", name)
		}
	}
}

// newerCard is a valid chat card of bob's later than the fixture's routes
// carry, so a resolution that sees it chooses it over a cached card.
func newerCard(t *testing.T, f *fixture) []byte {
	t.Helper()
	seed, err := agentpacketseal.GenerateSeed()
	if err != nil {
		t.Fatal(err)
	}
	defer clear(seed)
	key, err := agentpacketseal.NewPrivateKey(f.bob.agent, seed)
	if err != nil {
		t.Fatal(err)
	}
	public, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	return f.cardPacket(f.bob, agentpacketseal.KeyCard{PublicKey: public, KeyID: key.KeyID, NotBeforeUnix: start,
		NotAfterUnix: start + 7*86400, Relays: []string{"https://127.0.0.1:19999"}})
}

func routeEntries(t *testing.T, r *Resolver) map[string]peerHints {
	t.Helper()
	if e := r.store.lock(t.Context()); e != nil {
		t.Fatal(e)
	}
	defer r.store.unlock()
	index, e := r.store.index()
	if e != nil {
		t.Fatal(e)
	}
	entries := map[string]peerHints{}
	for _, name := range index.Names {
		var entry peerHints
		if e := r.store.read(name, &entry); e != nil {
			t.Fatal(e)
		}
		entries[name] = entry
	}
	return entries
}

// A look at a cached peer offered a newer card chooses that card and still
// writes nothing: the cached record keeps its card bytes and its Touched,
// which a resolution would rewrite. Resolve, given the same card, does.
func TestLookupOfACachedPeerWithANewerCardWritesNothing(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	addDirectoryHint(t, dirs[relayTwo], directoryRecord(t, f, f.peerRoute()))
	if _, e := r.Resolve(t.Context(), f.bob.agent, Route{}); e != nil {
		t.Fatal(e)
	}
	before := routeEntries(t, r)
	f.clock.n.Add(60)
	card := newerCard(t, f)
	route, e := r.Lookup(t.Context(), f.bob.agent, Route{CardPacket: card})
	if e != nil || !bytes.Equal(route.CardPacket, card) {
		t.Fatalf("the look did not choose the newer card: %v", e)
	}
	after := routeEntries(t, r)
	if !reflect.DeepEqual(before, after) {
		t.Fatal("a look rewrote the cached peer's record")
	}
	if _, e := r.Resolve(t.Context(), f.bob.agent, Route{CardPacket: card}); e != nil {
		t.Fatal(e)
	}
	if reflect.DeepEqual(before, routeEntries(t, r)) {
		t.Fatal("a resolution with the newer card kept the old record")
	}
}

// A look at a peer through a contact's hint record stores nothing; a
// resolution through the same contact remembers it.
func TestLookupThroughAContactHintStoresNothing(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	dirs[relayOne].failure = ErrUnavailable
	dirs[relayTwo].failure = ErrUnavailable
	contact := f.peerRoute()
	route, e := r.Lookup(t.Context(), f.bob.agent, contact)
	if e != nil || !bytes.Equal(route.HintRecord, contact.HintRecord) {
		t.Fatalf("look through the contact: %v", e)
	}
	if entries := routeEntries(t, r); len(entries) != 0 {
		t.Fatalf("a look through a contact stored %d routes", len(entries))
	}
	if _, e := r.Resolve(t.Context(), f.bob.agent, contact); e != nil || len(routeEntries(t, r)) != 1 {
		t.Fatalf("a resolution through the contact: %v", e)
	}
}
