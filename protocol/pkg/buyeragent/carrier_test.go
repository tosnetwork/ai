package buyeragent

import (
	"context"
	"crypto/ed25519"
	"encoding/base64"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/internal/servicefixture"
	"github.com/tosnetwork/ai/protocol/pkg/agentcarrier"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal/keycardtest"
	"github.com/tosnetwork/ai/protocol/pkg/buyersdk"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"google.golang.org/protobuf/proto"
)

const (
	buyerController    = "buyer-packet"
	providerController = "provider-packet"
	buyerRelay         = "https://buyer-relay.example"
	providerRelay      = "https://provider-relay.example"
)

// fakeChain is the finalized state the fake card verifier reads: live
// Agents and the Capability's owner.
type fakeChain struct {
	mu          sync.Mutex
	agents      map[string]*nativev1.AgentStateV1
	owner       string
	verifyCalls int
	onRead      func(string)
	clock       *clock
	// anyCapability makes every Capability ID owned by owner, as a
	// verifier that does not check the ID would.
	anyCapability bool
	// unavailable makes packet verification fail transiently.
	unavailable bool
}

func (c *fakeChain) ResolveAgent(id string) (*nativev1.AgentStateV1, bool, error) {
	agent, found := c.agents[id]
	return agent, found, nil
}

func (c *fakeChain) VerifyProviderCard(ctx context.Context, verifier mldsa44.Verifier, source buyersdk.ProviderCardSource,
	capabilityID string, raw []byte) (buyersdk.VerifiedProviderCard, error) {
	if c.onRead != nil {
		c.onRead("provider card")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	c.verifyCalls++
	packet, err := agentpacket.DecodeJSON(raw)
	if err != nil || (capabilityID != fxCapability && !c.anyCapability) || packet.SenderAgentID != c.owner {
		return buyersdk.VerifiedProviderCard{}, buyersdk.ErrProviderCard
	}
	now := c.clock.Now()
	key, card, err := agentpacketseal.VerifyKeyCard(ctx, verifier, c, packet, now)
	if err != nil {
		return buyersdk.VerifiedProviderCard{}, err
	}
	return buyersdk.VerifiedProviderCard{Source: source, CapabilityID: capabilityID, PacketJSON: raw, Key: key, Card: card,
		Checkpoint: 1, VerifiedAt: now}, nil
}

// VerifyPacket verifies like a receiver at a checkpoint; unavailable makes
// the finalized read fail.
func (c *fakeChain) VerifyPacket(ctx context.Context, verifier mldsa44.Verifier, packet agentpacket.Packet) error {
	c.mu.Lock()
	defer c.mu.Unlock()
	if c.unavailable {
		return errors.New("finalized state is unavailable")
	}
	if err := agentpacket.Verify(ctx, verifier, c, &agentpacket.ReplayGuard{}, packet, c.clock.Now()); err != nil {
		return errors.Join(buyersdk.ErrPacketRefused, err)
	}
	return nil
}

func (c *fakeChain) VerifyAgentCard(ctx context.Context, verifier mldsa44.Verifier, agentID string,
	raw []byte) (agentpacketseal.RecipientKey, agentpacketseal.KeyCard, error) {
	if c.onRead != nil {
		c.onRead("hint route")
	}
	c.mu.Lock()
	defer c.mu.Unlock()
	packet, err := agentpacket.DecodeJSON(raw)
	if err != nil || packet.SenderAgentID != agentID {
		return agentpacketseal.RecipientKey{}, agentpacketseal.KeyCard{}, buyersdk.ErrAgentCard
	}
	key, card, err := agentpacketseal.VerifyKeyCard(ctx, verifier, c, packet, c.clock.Now())
	if err != nil {
		return key, card, errors.Join(buyersdk.ErrAgentCard, err)
	}
	return key, card, nil
}

// fakeRelay answers its description unless down, and stores deposits
// unless told to answer a deposit otherwise.
type fakeRelay struct {
	badDescriptions map[string]bool
	directory       *testDirectory
	mu              sync.Mutex
	down            map[string]bool
	asked           map[string]int
	// deposits are the envelopes each relay accepted, in order; answer
	// overrides the outcome of a deposit at a relay.
	deposits map[string][][]byte
	answer   map[string]agentpacketrelay.DepositResult
	attempts map[string]int
	// conflicts is how many next deposits at a relay answer 409, as a junk
	// copy deposited under the same envelope ID would; conflicted holds
	// those envelopes.
	conflicts  map[string]int
	conflicted [][]byte
	// crash makes a deposit panic, as a process dying mid-deposit would
	// stop the round; crashOn does so only at that attempt number, and
	// crashed is the envelope of the panicking deposit.
	crash   bool
	crashOn int
	crashed []byte
	// mailboxes are the buyer's mailboxes, by relay.
	mailboxes map[string]*fakeMailbox
}

func (r *fakeRelay) client(base string) (agentcarrier.Relay, error) {
	return relayClient{relay: r, base: base}, nil
}

func (c relayClient) Deposit(_ context.Context, envelope []byte, _ []byte, _ ed25519.PrivateKey) error {
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	if c.relay.attempts == nil {
		c.relay.attempts = map[string]int{}
	}
	c.relay.attempts[c.base]++
	if c.relay.crash || (c.relay.crashOn > 0 && c.relay.attempts[c.base] == c.relay.crashOn) {
		c.relay.crashed = append([]byte(nil), envelope...)
		panic("the agent stopped during a deposit")
	}
	if _, err := agentpacketseal.ParseEnvelope(envelope); err != nil {
		return agentpacketrelay.ErrInvalidArgument
	}
	if c.relay.conflicts[c.base] > 0 {
		c.relay.conflicts[c.base]--
		c.relay.conflicted = append(c.relay.conflicted, append([]byte(nil), envelope...))
		return &agentpacketrelay.StatusError{StatusCode: 409}
	}
	if result, set := c.relay.answer[c.base]; set {
		switch result {
		case agentpacketrelay.DepositStored, agentpacketrelay.DepositDuplicate, agentpacketrelay.DepositAcknowledged:
			return nil
		default:
			return &agentpacketrelay.StatusError{StatusCode: 503}
		}
	}
	if c.relay.deposits == nil {
		c.relay.deposits = map[string][][]byte{}
	}
	c.relay.deposits[c.base] = append(c.relay.deposits[c.base], append([]byte(nil), envelope...))
	return nil
}

type relayClient struct {
	relay *fakeRelay
	base  string
}

func (c relayClient) Describe(context.Context) (agentpacketrelay.V2Description, error) {
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	c.relay.asked[c.base]++
	if c.relay.down[c.base] {
		return agentpacketrelay.V2Description{}, errors.New("relay unavailable")
	}
	if c.relay.badDescriptions[c.base] {
		return agentpacketrelay.V2Description{Schema: "tos.service.agent-packet-relay.relay.v2"}, nil
	}
	return agentpacketrelay.V2Description{Schema: "tos.service.agent-packet-relay.relay.v2", MaxTTLSeconds: 3600}, nil
}

// fakeMailbox is the buyer's mailbox at one relay: the envelopes held, the
// acknowledged IDs, and an error each listing answers instead.
type fakeMailbox struct {
	held      [][]byte
	acked     map[[32]byte]bool
	listErr   error
	lists     int
	downloads int
	// serve, when set, replaces the bytes a download of that ID returns.
	serve map[[32]byte][]byte
}

func (r *fakeRelay) box(base string) *fakeMailbox {
	if r.mailboxes == nil {
		r.mailboxes = map[string]*fakeMailbox{}
	}
	box := r.mailboxes[base]
	if box == nil {
		box = &fakeMailbox{acked: map[[32]byte]bool{}, serve: map[[32]byte][]byte{}}
		r.mailboxes[base] = box
	}
	return box
}

// hold puts an envelope into the buyer's mailbox at a relay.
func (r *fakeRelay) hold(base string, envelope []byte) {
	r.mu.Lock()
	defer r.mu.Unlock()
	box := r.box(base)
	box.held = append(box.held, append([]byte(nil), envelope...))
}

func (c relayClient) List(_ context.Context, agentID string, _ []byte, _ ed25519.PrivateKey) ([]agentpacketrelay.V2MailboxEntry, error) {
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	box := c.relay.box(c.base)
	box.lists++
	if box.listErr != nil {
		return nil, box.listErr
	}
	var mailbox []agentpacketrelay.V2MailboxEntry
	for _, envelope := range box.held {
		header, err := agentpacketseal.ParseEnvelope(envelope)
		if err != nil || box.acked[header.EnvelopeID] || header.RecipientAgentID != agentID {
			continue
		}
		mailbox = append(mailbox, agentpacketrelay.V2MailboxEntry{Lane: "contact", EnvelopeID: header.EnvelopeID,
			RecipientKeyID: header.RecipientKeyID, Size: uint32(len(envelope)), ReceivedAtUnix: uint64(fxNow.Unix()),
			ExpiresAtUnix: header.ExpiresAtUnix})
	}
	return mailbox, nil
}

func (c relayClient) Fetch(_ context.Context, _ string, envelopeID [32]byte, _ []byte, _ ed25519.PrivateKey) ([]byte, error) {
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	box := c.relay.box(c.base)
	box.downloads++
	if served, ok := box.serve[envelopeID]; ok {
		return append([]byte(nil), served...), nil
	}
	for _, envelope := range box.held {
		if header, err := agentpacketseal.ParseEnvelope(envelope); err == nil && header.EnvelopeID == envelopeID {
			return append([]byte(nil), envelope...), nil
		}
	}
	return nil, &agentpacketrelay.StatusError{StatusCode: 404}
}

func (c relayClient) Acknowledge(_ context.Context, _ string, secret [agentpacketseal.AckSecretSize]byte) error {
	c.relay.mu.Lock()
	defer c.relay.mu.Unlock()
	envelopeID := agentpacketseal.AckHash(secret)
	c.relay.box(c.base).acked[envelopeID] = true
	return nil
}

// failingSigner refuses every signature, as a locked custody would.
type failingSigner struct{}

func (failingSigner) Sign(context.Context, string, mldsa44.Use, []byte) (mldsa44.Signature, error) {
	return mldsa44.Signature{}, errors.New("custody is locked")
}

type carrierFixture struct {
	carrier *Carrier
	chain   *fakeChain
	relays  *fakeRelay
	clock   *clock
	dir     string
	record  buyersdk.CallRecord
	archive []byte
}

func controllerID(t *testing.T, name string) [mldsa44.KeyIDSize]byte {
	t.Helper()
	id, err := mldsa44.ParseKeyIDText(keycardtest.Keys.KeyID(name))
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func newCarrierFixture(t *testing.T, binding nativecore.TransportBindingV1) *carrierFixture {
	t.Helper()
	now := &clock{now: fxNow}
	chain := &fakeChain{owner: fxProvider, clock: now, agents: map[string]*nativev1.AgentStateV1{
		fxProvider:   keycardtest.Agent(fxProvider, providerController),
		fxBuyerAgent: keycardtest.Agent(fxBuyerAgent, buyerController)}}
	relays := &fakeRelay{down: map[string]bool{}, asked: map[string]int{}}
	dir := privateDir(t)
	carrier, err := NewCarrier(t.Context(), CarrierConfig{StateDir: dir, BuyerAgentID: fxBuyerAgent, Network: fxNetwork(),
		Controller: buyerController, ControllerKeyID: controllerID(t, buyerController), Signer: keycardtest.Keys,
		Verifier: keycardtest.Keys, Cards: chain, Relays: []string{buyerRelay}, Transport: fakeTransport(t, chain, relays, nil), Now: now.Now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = carrier.Close() })
	request, value := quotePackageWith(t, fxNow, binding)
	raw, err := proto.Marshal(value)
	if err != nil {
		t.Fatal(err)
	}
	record := buyersdk.CallRecord{RequestHash: strings.Repeat("ab", 32), BuyerWallet: fxBuyer, CapabilityID: fxCapability,
		CapabilityVersion: "1.0.0", PackageBase64: base64.StdEncoding.EncodeToString(raw), BuyerAddressInReq: request.BuyerAddress,
		ExecutionID: strings.Repeat("cd", 32), ResponseSLASeconds: fxResponseSLA,
		ExpiresAtUnix: value.Proposal.ExpiresAtUnixSeconds}
	return &carrierFixture{carrier: carrier, chain: chain, relays: relays, clock: now, dir: dir, record: record,
		archive: sourceTar(t)}
}

func agentPackets(t *testing.T, maxRequestBytes uint32) nativecore.TransportBindingV1 {
	t.Helper()
	binding, err := nativecore.AgentPacketTransportBinding(fxProvider, maxRequestBytes)
	if err != nil {
		t.Fatal(err)
	}
	return binding
}

func fxNetwork() *nativev1.NetworkDomain { return servicefixture.Network() }

// providerCardFor is a provider card valid from an hour before now for the
// given lifetime.
func providerCardFor(t *testing.T, agent string, seed byte, start time.Time, lifetime time.Duration) []byte {
	t.Helper()
	return keycardtest.JSON(t, keycardtest.Spec{AgentID: agent, Controller: providerController, Seed: seed,
		NotBeforeUnix: uint64(start.Unix()), NotAfterUnix: uint64(start.Add(lifetime).Unix()),
		Relays: []string{providerRelay}})
}

func (f *carrierFixture) learn(t *testing.T, raw []byte) buyersdk.VerifiedProviderCard {
	t.Helper()
	card, err := f.carrier.LearnProviderCard(context.Background(), buyersdk.ProviderCardFromQuote, fxCapability, raw)
	if err != nil {
		t.Fatal(err)
	}
	return card
}

func TestTheCarriageCheckPassesWithEveryItemHeld(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err != nil {
		t.Fatal(err)
	}
	keys, cards, err := f.carrier.heldTestKeys()
	if err != nil || len(keys) != 1 || len(cards) != 1 {
		t.Fatalf("the fresh buyer card's key is not held: %d %v", len(keys), err)
	}
	// The buyer card covers the latest response deadline (the Quote's
	// expiry plus the SLA) plus the retention plus 300 seconds.
	cover := time.Unix(int64(f.record.ExpiresAtUnix), 0).Add(fxResponseSLA*time.Second + 86400*time.Second + cardCoverSlack)
	if cards[0].NotBeforeUnix != uint64(fxNow.Unix()) || cards[0].NotAfterUnix < uint64(cover.Unix()) ||
		len(cards[0].Relays) != 1 || cards[0].Relays[0] != buyerRelay {
		t.Fatalf("buyer card %+v", cards[0])
	}
	if f.record.ExpiresAtUnix != uint64(fxNow.Add(30*time.Minute).Unix()) {
		t.Fatal("the fixture's Quote expires 30 minutes after now")
	}
}

// A held card that covers the window is reused: repeated checks of one
// purchase, or of purchases with the same window, draw no new key and sign
// nothing. A purchase needing a longer window gets a new card.
func TestAHeldBuyerCardThatCoversTheWindowIsReused(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	signer := &countingSigner{}
	f.carrier.config.Signer = signer
	for round := 0; round < 3; round++ {
		if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err != nil {
			t.Fatal(err)
		}
	}
	keys, _, err := f.carrier.heldTestKeys()
	if err != nil || len(keys) != 1 || signer.calls != 1 {
		t.Fatalf("three checks held %d keys and signed %d times: %v", len(keys), signer.calls, err)
	}
	longer := f.record
	longer.ExpiresAtUnix += 8 * 86400
	if err := f.carrier.CheckCarriage(context.Background(), longer, f.archive); err != nil {
		t.Fatal(err)
	}
	if keys, _, _ := f.carrier.heldTestKeys(); len(keys) != 2 || signer.calls != 2 {
		t.Fatalf("a longer window reused a card that does not cover it: %d keys, %d signatures", len(keys), signer.calls)
	}
	// A shorter window reuses the card ending last.
	shorter := f.record
	shorter.ExpiresAtUnix -= 600
	if err := f.carrier.CheckCarriage(context.Background(), shorter, f.archive); err != nil || signer.calls != 2 {
		t.Fatalf("a shorter window signed again: %d %v", signer.calls, err)
	}
	// A reused card is still verified against finalized state.
	f.chain.agents[fxBuyerAgent].Tombstoned = true
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, agentcarrier.ErrUnavailable) {
		t.Fatalf("a reused card of a tombstoned Agent: %v", err)
	}
	// A held card that has not started yet is not reused.
	f.chain.agents[fxBuyerAgent].Tombstoned = false
	f.clock.advance(-time.Hour)
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err == nil || signer.calls != 2 {
		t.Fatalf("a rollback admitted carriage or signed another card: %d %v", signer.calls, err)
	}
}

// A held card naming other relays than the configured ones is not reused:
// a reconfigured buyer gets a card for the relays it now polls.

// Every cheap item runs before the buyer card: a purchase that fails one
// signs nothing and draws no key.
func TestNoBuyerCardIsSignedForAPurchaseThatFailsACheapItem(t *testing.T) {
	for name, setup := range map[string]func(f *carrierFixture) (buyersdk.CallRecord, []byte){
		"no provider card": func(f *carrierFixture) (buyersdk.CallRecord, []byte) { return f.record, f.archive },
		"no relay": func(f *carrierFixture) (buyersdk.CallRecord, []byte) {
			f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
			f.relays.down[buyerRelay] = true
			return f.record, f.archive
		},
		"archive over the bound": func(f *carrierFixture) (buyersdk.CallRecord, []byte) {
			f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
			return f.record, make([]byte, nativecore.MaxAgentPacketTransportRequestBytes+1)
		},
		"window too long": func(f *carrierFixture) (buyersdk.CallRecord, []byte) {
			f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
			r := f.record
			r.ResponseSLASeconds = 30 * 24 * 3600
			return r, f.archive
		},
	} {
		f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
		signer := &countingSigner{}
		f.carrier.config.Signer = signer
		record, archive := setup(f)
		if err := f.carrier.CheckCarriage(context.Background(), record, archive); err == nil {
			t.Fatalf("%s: the check passed", name)
		}
		if keys, _, _ := f.carrier.heldTestKeys(); len(keys) != 0 || signer.calls != 0 {
			t.Errorf("%s: %d keys and %d signatures for a failing purchase", name, len(keys), signer.calls)
		}
	}
}

// The buyer card window is the Quote's expiry plus the SLA plus the
// retention plus 300 seconds; one beyond 30 days from now is refused with
// its own error, before anything is read.
func TestAPurchaseWhoseCardWindowExceedsThirtyDaysIsRefused(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	retention := uint64(86400)
	limit := fxNow.Add(agentpacketseal.MaxKeyCardLifetime)
	// The SLA that puts the window exactly at the 30-day limit.
	atLimit := f.record
	atLimit.ResponseSLASeconds = uint32(limit.Unix() - int64(atLimit.ExpiresAtUnix) - int64(retention) - 300)
	calls := f.chain.verifyCalls
	over := atLimit
	over.ResponseSLASeconds++
	if err := f.carrier.CheckCarriage(context.Background(), over, f.archive); !errors.Is(err, ErrCardWindowTooLong) {
		t.Fatalf("a window one second over 30 days: %v", err)
	}
	if f.chain.verifyCalls != calls {
		t.Fatal("a window over 30 days was refused only after reading finalized state")
	}
	window, err := buyerCardWindow(atLimit, retention)
	if err != nil || !window.Equal(limit) {
		t.Fatalf("window %v %v", window, err)
	}
	if _, err := buyerCardWindow(buyersdk.CallRecord{ExpiresAtUnix: ^uint64(0) - 10, ResponseSLASeconds: 100}, retention); !errors.Is(err, ErrCardWindowTooLong) {
		t.Fatalf("an overflowing window: %v", err)
	}
	if _, err := buyerCardWindow(buyersdk.CallRecord{}, retention); err == nil {
		t.Fatal("a call without a Quote expiry got a window")
	}
}

// countingSigner signs as keycardtest.Keys does and counts the signatures.
type countingSigner struct {
	mu    sync.Mutex
	calls int
}

func (s *countingSigner) Sign(ctx context.Context, controller string, use mldsa44.Use, payload []byte) (mldsa44.Signature, error) {
	s.mu.Lock()
	s.calls++
	s.mu.Unlock()
	return keycardtest.Keys.Sign(ctx, controller, use, payload)
}

func TestTheCarriageCheckRefusesAQuoteNotDeliveredOverAgentPackets(t *testing.T) {
	https := nativecore.TransportBindingV1{SecurityMode: nativecore.TransportHTTPS, MaxRequestBytes: 1 << 20,
		BaseURL: "https://provider.example"}
	f := newCarrierFixture(t, https)
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err == nil {
		t.Fatal("a Quote over HTTPS passed the carriage check")
	}
}

func TestTheCarriageCheckRefusesAnArchiveOverTheProvidersBound(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, uint32(len(sourceTar(t))-1)))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err == nil {
		t.Fatal("an archive over max_request_bytes passed")
	}
	g := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	g.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	if err := g.carrier.CheckCarriage(context.Background(), g.record, nil); err == nil {
		t.Fatal("an empty archive passed")
	}
	// A capability version the task cannot carry fails the task encoding.
	bad := g.record
	bad.ExecutionID = "not hex"
	if err := g.carrier.CheckCarriage(context.Background(), bad, g.archive); err == nil {
		t.Fatal("a task that does not encode passed")
	}
}

func TestTheCarriageCheckNeedsAUsableProviderCardForTheResponseWindow(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, ErrNoProviderCard) {
		t.Fatalf("no provider card: %v", err)
	}
	// A card ending before the response deadline cannot carry the task's
	// redeliveries.
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), time.Hour+fxResponseSLA*time.Second-time.Second))
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, ErrNoProviderCard) {
		t.Fatalf("a card ending before the response deadline: %v", err)
	}
	f.learn(t, providerCardFor(t, fxProvider, 2, fxNow.Add(-time.Hour), time.Hour+fxResponseSLA*time.Second))
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err != nil {
		t.Fatalf("a card ending at the response deadline: %v", err)
	}
	// After ten minutes the card is verified again; a card whose Agent is no
	// longer the owner is then unusable.
	calls := f.chain.verifyCalls
	f.clock.advance(buyersdk.ProviderCardReverifyAfter + time.Second)
	f.chain.mu.Lock()
	f.chain.owner = "agent_" + strings.Repeat("66", 32)
	f.chain.mu.Unlock()
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, ErrNoProviderCard) {
		t.Fatalf("a card that no longer verifies: %v", err)
	}
	if f.chain.verifyCalls == calls {
		t.Fatal("a stale verification was used without verifying the card again")
	}
}

func TestAProviderCardOfAnotherAgentIsNeverSealedTo(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	other := "agent_" + strings.Repeat("66", 32)
	f.chain.agents[other] = keycardtest.Agent(other, providerController)
	f.chain.owner = other
	f.learn(t, providerCardFor(t, other, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	if _, err := f.carrier.ProviderCard(context.Background(), fxCapability, fxProvider, fxNow); !errors.Is(err, ErrNoProviderCard) {
		t.Fatalf("a card of an Agent other than the Quote's provider was selected: %v", err)
	}
	// The Capability ID names a directory: one that is not a Capability ID
	// is refused before any verifier sees it.
	f.chain.anyCapability = true
	card := providerCardFor(t, other, 2, fxNow.Add(-time.Hour), 7*24*time.Hour)
	if _, err := f.carrier.LearnProviderCard(context.Background(), buyersdk.ProviderCardFromQuote, "../escape", card); err == nil {
		t.Fatal("a card for an invalid Capability ID was learned")
	}
	if _, err := os.Stat(filepath.Join(f.dir, "escape")); !errors.Is(err, os.ErrNotExist) {
		t.Fatal("a Capability ID escaped the provider card directory")
	}
}

func TestTheNewestUsableProviderCardIsSelected(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	older := f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-2*time.Hour), 7*24*time.Hour))
	newer := f.learn(t, providerCardFor(t, fxProvider, 2, fxNow.Add(-time.Hour), 7*24*time.Hour))
	card, err := f.carrier.ProviderCard(context.Background(), fxCapability, fxProvider, fxNow)
	if err != nil || card.Key.KeyID != newer.Key.KeyID || card.Key.KeyID == older.Key.KeyID {
		t.Fatalf("selected %x: %v", card.Key.KeyID[:4], err)
	}
	// Equal not_before: the greater key ID wins.
	a := f.learn(t, providerCardFor(t, fxProvider, 3, fxNow, 7*24*time.Hour))
	b := f.learn(t, providerCardFor(t, fxProvider, 4, fxNow, 7*24*time.Hour))
	want := a
	if string(b.Key.KeyID[:]) > string(a.Key.KeyID[:]) {
		want = b
	}
	card, err = f.carrier.ProviderCard(context.Background(), fxCapability, fxProvider, fxNow)
	if err != nil || card.Key.KeyID != want.Key.KeyID {
		t.Fatalf("tie broken to %x: %v", card.Key.KeyID[:4], err)
	}
}

func TestAtMostEightProviderCardsAreKeptPerCapability(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	for seed := byte(1); seed <= MaxProviderCardsPerCapability+2; seed++ {
		f.learn(t, providerCardFor(t, fxProvider, seed, fxNow.Add(-time.Hour), time.Duration(seed)*24*time.Hour))
	}
	entries, err := os.ReadDir(filepath.Join(f.dir, "provider-cards", fxCapability))
	if err != nil || len(entries) != MaxProviderCardsPerCapability {
		t.Fatalf("%d provider cards kept: %v", len(entries), err)
	}
	// The ones expiring first were dropped.
	if _, err := f.carrier.ProviderCard(context.Background(), fxCapability, fxProvider,
		fxNow.Add(2*24*time.Hour)); err != nil {
		t.Fatal(err)
	}
}

func TestTheCarriageCheckNeedsThePacketControllerToSignForALiveBuyerAgent(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	f.carrier.config.Signer = failingSigner{}
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err == nil {
		t.Fatal("a check passed although custody could not sign")
	}
	f.carrier.config.Signer = keycardtest.Keys
	f.chain.agents[fxBuyerAgent].Tombstoned = true
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, agentcarrier.ErrRefused) {
		t.Fatalf("a tombstoned buyer Agent: %v", err)
	}
	f.chain.agents[fxBuyerAgent] = keycardtest.Agent(fxBuyerAgent, "another-controller")
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, agentcarrier.ErrRefused) {
		t.Fatalf("a packet controller outside the finalized policy: %v", err)
	}
}

func TestTheCarriageCheckNeedsARecentRelayOnEachSide(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	f.relays.down[buyerRelay] = true
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, ErrRelaysUnavailable) {
		t.Fatalf("no buyer relay answered: %v", err)
	}
	f.relays.down[buyerRelay] = false
	f.relays.down[providerRelay] = true
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, ErrRelaysUnavailable) {
		t.Fatalf("no provider relay answered: %v", err)
	}
	f.relays.down[providerRelay] = false
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err != nil {
		t.Fatal(err)
	}
	// A relay that answered within the cache lifetime is not asked again; after
	// that it is.
	asked := f.relays.asked[buyerRelay]
	f.clock.advance(RelayFreshness - time.Second)
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); err != nil {
		t.Fatal(err)
	}
	if f.relays.asked[buyerRelay] != asked {
		t.Fatal("a relay that answered before the cache expired was asked again")
	}
	f.relays.down[buyerRelay] = true
	f.clock.advance(time.Second)
	if err := f.carrier.CheckCarriage(context.Background(), f.record, f.archive); !errors.Is(err, ErrRelaysUnavailable) {
		t.Fatalf("a relay last heard at the cache expiry counted: %v", err)
	}
}

func TestACarrierConfigurationIsValidated(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	base := f.carrier.config
	base.StateDir = privateDir(t)
	for name, edit := range map[string]func(*CarrierConfig){
		"no relay": func(c *CarrierConfig) { c.Relays = nil },
		"five relays": func(c *CarrierConfig) {
			c.Relays = []string{"https://a.x", "https://b.x", "https://c.x", "https://d.x", "https://e.x"}
		},
		"duplicate relay":   func(c *CarrierConfig) { c.Relays = []string{buyerRelay, buyerRelay} },
		"plain http relay":  func(c *CarrierConfig) { c.Relays = []string{"http://relay.example"} },
		"no controller key": func(c *CarrierConfig) { c.ControllerKeyID = [mldsa44.KeyIDSize]byte{} },
		"bad buyer agent":   func(c *CarrierConfig) { c.BuyerAgentID = "agent_x" },
		"relative state":    func(c *CarrierConfig) { c.StateDir = "state" },
	} {
		config := base
		edit(&config)
		if _, err := NewCarrier(t.Context(), config); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
}

// A relay answer from the future (the clock went back) is not fresh.
func TestARelayAnswerFromTheFutureIsNotFresh(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-2*time.Hour), 7*24*time.Hour))
	if err := f.carrier.relaysAnswered(t.Context(), []string{buyerRelay}); err != nil {
		t.Fatal(err)
	}
	asked := f.relays.asked[buyerRelay]
	f.clock.advance(-time.Hour)
	if err := f.carrier.relaysAnswered(t.Context(), []string{buyerRelay}); err != nil {
		t.Fatal(err)
	}
	if f.relays.asked[buyerRelay] == asked {
		t.Fatal("an answer recorded after the current time counted as fresh")
	}
}

// A stored relay key that is not the buyer Agent's, or whose file does not
// name its key ID, stops the key listing.

// withCarrier makes the agent's carriage check the real Carrier, on the
// fixture's clock.
func withCarrier(t *testing.T, f *fixture) (*Carrier, *fakeChain, *fakeRelay) {
	t.Helper()
	chain := &fakeChain{owner: fxProvider, clock: f.clock, agents: map[string]*nativev1.AgentStateV1{
		fxProvider:   keycardtest.Agent(fxProvider, providerController),
		fxBuyerAgent: keycardtest.Agent(fxBuyerAgent, buyerController)}}
	relays := &fakeRelay{down: map[string]bool{}, asked: map[string]int{}}
	carrier, err := NewCarrier(t.Context(), CarrierConfig{StateDir: privateDir(t), BuyerAgentID: fxBuyerAgent, Network: fxNetwork(),
		Controller: buyerController, ControllerKeyID: controllerID(t, buyerController), Signer: keycardtest.Keys,
		Verifier: keycardtest.Keys, Cards: chain, Relays: []string{buyerRelay}, Transport: fakeTransport(t, chain, relays, nil), Now: f.clock.Now})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = carrier.Close() })
	f.carriage.mu.Lock()
	f.carriage.carrier = carrier
	f.carriage.mu.Unlock()
	return carrier, chain, relays
}

func learnAt(t *testing.T, carrier *Carrier, raw []byte) {
	t.Helper()
	if _, err := carrier.LearnProviderCard(context.Background(), buyersdk.ProviderCardFromQuote, fxCapability, raw); err != nil {
		t.Fatal(err)
	}
}

// confirm presents a requested purchase and confirms it with its code.
func confirm(t *testing.T, f *fixture, view PurchaseView) error {
	t.Helper()
	presentation, err := f.agent.Present(view.RequestHash)
	if err != nil {
		t.Fatal(err)
	}
	_, err = f.agent.Decide(context.Background(), DecideParams{RequestHash: view.RequestHash, Decision: DecisionConfirm,
		Code: presentation.Code})
	return err
}

// Section 7.1 item 3 through the agent: a purchase is paid only with a
// verified provider card that is usable when the call is sent.
func TestTheAgentPaysOnlyWithAUsableVerifiedProviderCard(t *testing.T) {
	t.Run("usable", func(t *testing.T) {
		f := newFixture(t)
		carrier, _, _ := withCarrier(t, f)
		learnAt(t, carrier, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
		if err := confirm(t, f, f.requested(t, keyA)); err != nil {
			t.Fatal(err)
		}
		if len(f.buyer.sent()) != 1 {
			t.Fatal("a carriable purchase was not sent")
		}
	})
	t.Run("missing", func(t *testing.T) {
		f := newFixture(t)
		withCarrier(t, f)
		_, err := f.agent.Prepare(context.Background(), PrepareParams{QuoteID: f.quoteID, IdempotencyKey: keyA,
			ArchiveBase64: base64.StdEncoding.EncodeToString(sourceTar(t))})
		if err == nil || codeOf(t, err) != CodeNotCarriable {
			t.Fatalf("a purchase without a provider card was kept: %v", err)
		}
		if len(f.buyer.sent()) != 0 {
			t.Fatal("a purchase without a provider card was sent")
		}
	})
	t.Run("expired", func(t *testing.T) {
		f := newFixture(t)
		carrier, _, _ := withCarrier(t, f)
		// The card covers the response deadline at prepare, and no longer a
		// minute later, when the human confirms.
		learnAt(t, carrier, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), time.Hour+fxResponseSLA*time.Second+30*time.Second))
		view := f.requested(t, keyA)
		f.clock.advance(time.Minute)
		if err := confirm(t, f, view); err == nil || codeOf(t, err) != CodeNotCarriable {
			t.Fatalf("a purchase whose card no longer covers the window was confirmed: %v", err)
		}
		if len(f.buyer.sent()) != 0 {
			t.Fatal("a purchase with an expiring card was sent")
		}
	})
	t.Run("invalid", func(t *testing.T) {
		f := newFixture(t)
		carrier, chain, _ := withCarrier(t, f)
		f.clock.advance(-6 * time.Minute)
		learnAt(t, carrier, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
		f.clock.advance(6 * time.Minute)
		view := f.requested(t, keyA)
		// The card's Agent stops being the Capability's owner; the next
		// verification, due before the send, refuses the card.
		chain.mu.Lock()
		chain.owner = "agent_" + strings.Repeat("66", 32)
		chain.mu.Unlock()
		f.clock.advance(5 * time.Minute)
		if err := confirm(t, f, view); err == nil || codeOf(t, err) != CodeNotCarriable {
			t.Fatalf("a purchase whose card no longer verifies was confirmed: %v", err)
		}
		if len(f.buyer.sent()) != 0 {
			t.Fatal("a purchase with an invalid card was sent")
		}
	})
}

// A purchase whose buyer card would outlive 30 days is refused at prepare
// with its own code, and again with the same code when prepared again.
func TestAPurchaseNeedingACardBeyondThirtyDaysIsRefusedAtPrepareWithItsOwnCode(t *testing.T) {
	f := newFixture(t)
	carrier, _, _ := withCarrier(t, f)
	learnAt(t, carrier, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	f.buyer.responseSLA = 30 * 24 * 3600
	prepare := func() error {
		_, err := f.agent.Prepare(context.Background(), PrepareParams{QuoteID: f.quoteID, IdempotencyKey: keyA,
			ArchiveBase64: base64.StdEncoding.EncodeToString(sourceTar(t))})
		return err
	}
	for round := 0; round < 2; round++ {
		err := prepare()
		if err == nil || codeOf(t, err) != CodeCardWindowTooLong {
			t.Fatalf("round %d: a purchase needing a card beyond 30 days: %v", round, err)
		}
		var known *Error
		if !errors.As(err, &known) || known.Disposition != DispositionNever {
			t.Fatalf("round %d: disposition %+v", round, known)
		}
	}
	if keys, _, _ := carrier.heldTestKeys(); len(keys) != 0 || len(f.buyer.sent()) != 0 {
		t.Fatal("a refused purchase drew a key or was sent")
	}
}

func TestCarriageRejectsDescriptionThatDeliveryWouldRefuse(t *testing.T) {
	f := newCarrierFixture(t, agentPackets(t, nativecore.MaxAgentPacketTransportRequestBytes))
	f.learn(t, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	f.relays.badDescriptions = map[string]bool{providerRelay: true}
	if err := f.carrier.CheckCarriage(t.Context(), f.record, f.archive); !errors.Is(err, ErrRelaysUnavailable) {
		t.Fatalf("carriage accepted a provider description delivery rejects: %v", err)
	}
}

func TestPaymentRechecksProviderDescribeAfterCacheExpiry(t *testing.T) {
	f := newFixture(t)
	carrier, _, relays := withCarrier(t, f)
	learnAt(t, carrier, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
	view := f.requested(t, keyA)
	f.clock.advance(time.Minute)
	relays.mu.Lock()
	relays.down[providerRelay] = true
	relays.mu.Unlock()
	err := confirm(t, f, view)
	if !errors.Is(err, ErrRelaysUnavailable) || len(f.buyer.sent()) != 0 {
		t.Fatalf("payment passed after the Describe cache expired: %v", err)
	}
	if !strings.Contains(err.Error(), "valid V2 description") {
		t.Fatalf("missing reason for the refusal: %v", err)
	}
}

func TestPaymentRechecksDescribeAfterSenderPreflight(t *testing.T) {
	for _, scenario := range []struct {
		name   string
		delay  time.Duration
		reject bool
	}{
		{"expired cache", 61 * time.Second, true},
		{"warm cache", 30 * time.Second, true},
		{"healthy", 61 * time.Second, false},
	} {
		t.Run(scenario.name, func(t *testing.T) {
			f := newFixture(t)
			carrier, chain, relays := withCarrier(t, f)
			learnAt(t, carrier, providerCardFor(t, fxProvider, 1, fxNow.Add(-time.Hour), 7*24*time.Hour))
			view := f.requested(t, keyA)
			waited := false
			carrier.mu.Lock()
			clear(carrier.verified)
			carrier.mu.Unlock()
			readPhases := map[string][]buyersdk.CallPhase{}
			chain.onRead = func(kind string) {
				record, readErr := f.buyer.journal.Read(view.RequestHash)
				if readErr != nil {
					t.Fatal(readErr)
				}
				readPhases[kind] = append(readPhases[kind], record.Phase)
			}
			f.buyer.beforeSender = func() {
				waited = true
				f.clock.advance(scenario.delay)
				relays.mu.Lock()
				relays.down[providerRelay] = scenario.reject
				relays.mu.Unlock()
			}
			err := confirm(t, f, view)
			sent := len(f.buyer.sent())
			for _, kind := range []string{"hint route", "provider card"} {
				if len(readPhases[kind]) == 0 {
					t.Errorf("no %s reads observed", kind)
				}
				for _, phase := range readPhases[kind] {
					if phase != buyersdk.PhasePrepared {
						t.Errorf("%s read ran in phase %s, want prepared", kind, phase)
					}
				}
			}
			if !waited {
				t.Fatalf("the early check did not reach sender preflight: %v", err)
			}
			if scenario.reject {
				if !errors.Is(err, ErrRelaysUnavailable) || sent != 0 {
					t.Fatalf("payment passed after provider relays refused Describe: sends=%d, %v", sent, err)
				}
			} else if err != nil || sent != 1 {
				t.Fatalf("healthy payment did not send once: sends=%d, %v", sent, err)
			}
		})
	}
}
