package agentcarrier

import (
	"context"
	"errors"
	"os"
	"testing"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
)

func TestHintExpiryDuringDescriptionWaitsForRepublication(t *testing.T) {
	f := newFixture(t)
	s, _, dirs := schedulerFixture(t, f)
	defer func() {
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	}()
	if _, e := f.lane.Queue(t.Context(), "expired-hint", f.message(f.alice, f.bob), start+30000); e != nil {
		t.Fatal(e)
	}
	if v, e := s.Advance(t.Context(), "expired-hint", Route{}); e != nil || v.Copies != 2 {
		t.Fatal(v, e)
	}
	f.clock.n.Store(int64(start + 2880))
	factory := f.lane.config.Relay
	f.lane.config.Relay = func(u string) (Relay, error) { f.clock.n.Store(int64(start + 21601)); return factory(u) }
	waits := 0
	s.wait = func(ctx context.Context, d time.Duration) error {
		waits++
		if waits == 1 {
			if d != 30*time.Second || len(f.relays[relayOne].deposits) != 1 {
				t.Fatal("expiry did not retain the pending retry", d)
			}
			r, e := s.snapshot(ctx, "expired-hint")
			if e != nil || r.State == "abandoned" || r.Code != "no-route" || len(r.Generations) != 1 {
				t.Fatal("expiry retired the delivery", e)
			}
			f.lane.config.Relay = factory
			route := f.peerRoute()
			h, e := agenttransport.DecodeHintRecord(route.HintRecord)
			if e != nil {
				t.Fatal(e)
			}
			h.Hint.IssuedAt = start + 21601
			h.Hint.ExpiresAt = start + 28000
			h.Hint, e = agenttransport.SignHint(h.Hint, f.bob.transport)
			if e != nil {
				t.Fatal(e)
			}
			route.HintRecord, e = h.Encode()
			if e != nil {
				t.Fatal(e)
			}
			addDirectoryHint(t, dirs[relayTwo], directoryRecord(t, f, route))
		} else if waits == 2 {
			r, e := s.snapshot(ctx, "expired-hint")
			if e != nil || copies(r) != 2 || len(f.relays[relayOne].deposits) != 2 {
				t.Fatal("republished hint did not recover", e)
			}
			if e = f.lane.Complete(ctx, "expired-hint"); e != nil {
				return e
			}
		} else {
			t.Fatal("delivery did not recover")
		}
		f.clock.n.Add(int64(d / time.Second))
		return nil
	}
	v, e := s.RunDelivery(t.Context(), "expired-hint", nil)
	if e != nil || v.State != "complete" || waits != 2 {
		t.Fatal("hint expiry terminated delivery", v, e)
	}
}

type retiredDirectory struct{}

func (retiredDirectory) HintIndex(ctx context.Context, _ string) ([]agentpacketrelay.HintIndexEntry, error) {
	<-ctx.Done()
	return nil, ctx.Err()
}
func (retiredDirectory) HintRecord(context.Context, string, [32]byte) ([]byte, error) {
	return nil, ErrUnavailable
}
func (retiredDirectory) PublishHint(context.Context, []byte) error { return ErrUnavailable }

func TestRetiredRelaysCannotStarveDirectoryQueries(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	// A small injected source budget exercises the same bounded fan-out without
	// spending production seconds in a timeout regression.
	r.sourceTimeout = 5 * time.Millisecond
	factory := r.config.Directory
	r.config.Directory = func(u string) (Directory, error) {
		if u == "https://retired-one.invalid" || u == "https://retired-two.invalid" {
			return retiredDirectory{}, nil
		}
		return factory(u)
	}
	for attempt := 0; attempt < 2; attempt++ {
		if e := r.store.write(routingName(f.bob.agent), peerHints{Agent: f.bob.agent, Cards: map[string][]byte{}, Records: [][]byte{}, LastRelays: []string{"https://retired-one.invalid", "https://retired-two.invalid"}}); e != nil {
			t.Fatal(e)
		}
		if attempt == 1 {
			addDirectoryHint(t, dirs[relayTwo], directoryRecord(t, f, f.peerRoute()))
		}
		ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
		route, e := r.Resolve(ctx, f.bob.agent, Route{})
		cancel()
		if dirs[relayOne].reads != attempt+1 || dirs[relayTwo].reads != attempt+1 {
			t.Fatal("dead relays starved a directory")
		}
		if attempt == 0 && !errors.Is(e, ErrNoRoute) {
			t.Fatal(e)
		}
		if attempt == 1 && (e != nil || len(route.HintRecord) == 0) {
			t.Fatal("directory hint did not recover", e)
		}
	}
}

func TestContactImportAgedPassIsRetryable(t *testing.T) {
	for _, stage := range []string{"resolution", "storage-lock"} {
		t.Run(stage, func(t *testing.T) {
			f := newFixture(t)
			r, dirs := resolverFixture(t, f)
			addDirectoryHint(t, dirs[relayTwo], directoryRecord(t, f, f.peerRoute()))
			admit := func(context.Context, string) error { return nil }
			alice := credentialManager(t, f, f.alice, admit)
			bob := credentialManager(t, f, f.bob, admit)
			grant, e := bob.IssueContact(t.Context(), f.alice.agent)
			if e != nil {
				t.Fatal(e)
			}
			wire, seed, e := grant.ExportForSealedPacket()
			if e != nil {
				t.Fatal(e)
			}
			defer clear(seed)
			extract := func(agentpacket.Packet) ([]byte, []byte, error) { return wire, append([]byte(nil), seed...), nil }
			if stage == "resolution" {
				r.store.disk.cut = func(point string) error {
					if point == "renamed" {
						f.clock.n.Store(int64(start + 601))
					}
					return nil
				}
			} else {
				calls := 0
				alice.config.Now = func() time.Time {
					calls++
					if calls == 1 {
						return time.Unix(int64(start), 0)
					}
					return time.Unix(int64(start+601), 0)
				}
			}
			message := f.message(f.bob, f.alice)
			e = alice.ReceiveContact(t.Context(), message, extract, r)
			if !errors.Is(e, ErrUnavailable) || errors.Is(e, ErrRefused) {
				t.Fatal("aged pass became a permanent refusal", e)
			}
			var held credentialRecord
			if e = alice.store.read(routingName("held/"+f.bob.agent), &held); !errors.Is(e, os.ErrNotExist) {
				t.Fatal("aged pass committed a credential", e)
			}
			r.store.disk.cut = nil
			alice.config.Now = f.clock.Now
			f.clock.n.Store(int64(start + 601))
			if e = alice.ReceiveContact(t.Context(), message, extract, r); e != nil {
				t.Fatal("same packet did not recover with a fresh pass", e)
			}
		})
	}
}

func TestOnlyFinalizedDelegationRevocationIsTerminal(t *testing.T) {
	f := newFixture(t)
	route := f.peerRoute()
	f.resolver.withdraw(f.bob)
	if _, e := f.lane.verifiedRoute(t.Context(), f.bob.agent, route); !errors.Is(e, ErrPeerRevoked) {
		t.Fatal("authenticated revocation lost", e)
	}
}

func TestSlowCachedCardCannotSpendDirectoryBudget(t *testing.T) {
	f := newFixture(t)
	r, dirs := resolverFixture(t, f)
	r.sourceTimeout = 5 * time.Millisecond
	route := f.peerRoute()
	if e := r.remember(t.Context(), f.bob.agent, route); e != nil {
		t.Fatal(e)
	}
	addDirectoryHint(t, dirs[relayTwo], directoryRecord(t, f, route))
	original := f.lane.config.VerifyCard
	calls := 0
	f.lane.config.VerifyCard = func(ctx context.Context, raw []byte, now time.Time) (agentpacketseal.RecipientKey, agentpacketseal.KeyCard, error) {
		calls++
		if calls == 1 {
			<-ctx.Done()
			return agentpacketseal.RecipientKey{}, agentpacketseal.KeyCard{}, ErrUnavailable
		}
		return original(ctx, raw, now)
	}
	ctx, cancel := context.WithTimeout(t.Context(), 500*time.Millisecond)
	defer cancel()
	if _, e := r.Resolve(ctx, f.bob.agent, Route{}); e != nil {
		t.Fatal("cache starved discovery", e)
	}
	if dirs[relayOne].reads != 1 || dirs[relayTwo].reads != 1 {
		t.Fatal("cache prevented directory queries")
	}
}

func TestSingleRelayExceptionStaysBoundToApprovedGenesis(t *testing.T) {
	for _, networkID := range []string{"tos:global-id:1", "tos:global-id:123"} {
		t.Run(networkID, func(t *testing.T) {
			f := newFixture(t)
			n := f.verifier.NetworkIdentity()
			v, e := agenttransport.NewVerifier(agenttransport.Config{Network: &nativev1.NetworkDomain{NetworkId: networkID, GenesisRootHash: n[1], GenesisFileHash: n[2]}, Clock: f.clock, ChainPolicy: agenttransport.ChainPolicy{RegistryCodeHashes: []string{nativecore.RegistryV2CodeHash}, Locator: location("0:test")}}, f.resolver)
			if e != nil {
				t.Fatal(e)
			}
			f.lane.config.Verifier = v
			directory := func(string) (Directory, error) { return &fakeDirectory{}, nil }
			if r, e := OpenResolver(f.lane, ResolverConfig{Directories: []string{relayOne, relayTwo}, Directory: directory, TestSingleRelay: true}); !errors.Is(e, ErrConfig) {
				if r != nil {
					if e := r.Close(); e != nil {
						t.Error(e)
					}
				}
				t.Fatal("unapproved single-relay resolver", e)
			}
			m := &CredentialManager{store: &routingStore{identity: f.lane.identity()}, config: f.lane.config}
			if p, e := OpenPublisher(f.lane, m, PublicationConfig{Directories: []string{relayOne, relayTwo}, Directory: directory, TestSingleRelay: true}); !errors.Is(e, ErrConfig) {
				if p != nil {
					if e := p.Close(); e != nil {
						t.Error(e)
					}
				}
				t.Fatal("unapproved single-relay publisher", e)
			}
		})
	}
}
