package agentcarrier

import (
	"bytes"
	"context"
	"crypto/sha256"
	"errors"
	"os"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/adnlpath"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

func TestDirectCarriageJournalsBeforeSendAndFallsBackIdentically(t *testing.T) {
	for _, ambiguous := range []bool{false, true} {
		t.Run(map[bool]string{false: "receipt", true: "ambiguous"}[ambiguous], func(t *testing.T) {
			x := newDirectFixture(t)
			x.connect(t)
			f := x.f
			f.lane.direct = x.a
			f.lane.config.HintPolicy = agenttransport.HintPolicy{AllowPrivateIPv4: true}
			route := f.peerRoute()
			route.HintRecord = x.hint
			if _, err := f.lane.Queue(t.Context(), "direct-journal", f.message(f.alice, f.bob), start+86400); err != nil {
				t.Fatal(err)
			}
			var journalled []byte
			x.ad.sendHook = func(context.Context) {
				r, err := f.lane.readDelivery(deliveryName("direct-journal"))
				if err != nil || len(r.Generations) != 1 || r.Generations[0].DirectAttempts != 1 {
					t.Fatalf("send before journal: %+v %v", r, err)
				}
				journalled = bytes.Clone(r.Generations[0].Envelope)
			}
			if ambiguous {
				x.ad.sendError = ErrUnavailable
			}
			if err := f.lane.tryDirect(t.Context(), "direct-journal", route); err != nil {
				t.Fatal(err)
			}
			r, err := f.lane.readDelivery(deliveryName("direct-journal"))
			if err != nil {
				t.Fatal(err)
			}
			if ambiguous {
				if directSettled(r) || r.State != "pending" {
					t.Fatal("ambiguous marked carried")
				}
				if _, err = f.lane.Attempt(t.Context(), "direct-journal", route, 0); err != nil {
					t.Fatal(err)
				}
				if len(f.relays[relayOne].deposits) != 1 || !bytes.Equal(journalled, f.relays[relayOne].deposits[0]) || !bytes.Equal(x.ad.sent[0], append([]byte(adnlpath.DeliverDomain), journalled...)) {
					t.Fatal("relay fallback resealed")
				}
			} else {
				if !directSettled(r) || r.State != "carried" || copies(r) != 0 || len(f.relays[relayOne].deposits) != 0 {
					t.Fatal("direct receipt changed carrier semantics")
				}
				m := schedule{NextGeneration: start + 2880, ResolveAfter: 0, Targets: []relayRetry{{URL: relayOne, After: start}}, TTL: 3600}
				if nextCarriageAttempt(r, m, start) != start+2880 {
					t.Fatal("direct carriage lost redeposit schedule")
				}
			}
			if err = f.lane.Close(); err != nil {
				t.Fatal(err)
			}
			f.lane, err = Open(t.Context(), f.config)
			if err != nil {
				t.Fatal(err)
			}
			if f.lane.DirectSnapshot(f.bob.agent).State != DirectRelay {
				t.Fatal("persisted direct session")
			}
			r, err = f.lane.readDelivery(deliveryName("direct-journal"))
			if err != nil || !bytes.Equal(r.Generations[0].Envelope, journalled) {
				t.Fatal("restart lost seal", err)
			}
		})
	}
}

func TestDirectSettledEnvelopeIsAcknowledgedAtRelaysWithoutDownload(t *testing.T) {
	f := newFixture(t)
	card, err := f.lane.CurrentCard(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	public := card.Card
	secret := sha256.Sum256([]byte("direct-inbox-secret"))
	raw, err := agentpacketseal.Seal(agentpacketseal.RecipientKey{AgentID: f.alice.agent, KeyID: public.KeyID, PublicKey: public.PublicKey}, secret, f.message(f.bob, f.alice), start+3600)
	if err != nil {
		t.Fatal(err)
	}
	outcome, err := f.lane.receiveDirect(t.Context(), f.bob.agent, raw)
	if err != nil || outcome != agenttransport.ReceiptStored {
		t.Fatal(outcome, err)
	}
	outcome, err = f.lane.receiveDirect(t.Context(), f.bob.agent, raw)
	if err != nil || outcome != agenttransport.ReceiptDuplicate {
		t.Fatal(outcome, err)
	}
	header, err := agentpacketseal.ParseEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	for _, relay := range f.relays {
		relay.envelopes[header.EnvelopeID] = raw
	}
	view, err := f.lane.Poll(t.Context())
	if err != nil || view.Acknowledged != 2 || view.Stored != 0 {
		t.Fatal(view, err)
	}
	for _, relay := range f.relays {
		if relay.fetches != 0 {
			t.Fatal("downloaded a direct-settled envelope")
		}
	}
	if len(f.inbox) != 1 {
		t.Fatal("duplicate execution")
	}
}

func TestDirectTransientInboxFailureNeverIssuesPermanentReceipt(t *testing.T) {
	f := newFixture(t)
	f.lane.config.Store = func(context.Context, []byte) error { return errors.New("temporary") }
	outcome, err := f.lane.commitEnvelope(t.Context(), f.message(f.bob, f.alice), start+60, f.bob.agent)
	if err == nil || outcome != 0 {
		t.Fatal("transient store produced receipt")
	}
	f.lane.config.Store = func(context.Context, []byte) error { return ErrRefused }
	outcome, err = f.lane.commitEnvelope(t.Context(), f.message(f.bob, f.alice), start+60, f.bob.agent)
	if err != nil || outcome != agenttransport.ReceiptRefused {
		t.Fatal("permanent inbox admission refusal was retried")
	}
	f.lane.config.VerifyPacket = func(context.Context, agentpacket.Packet) error { return ErrRefused }
	outcome, err = f.lane.commitEnvelope(t.Context(), f.message(f.bob, f.alice), start+60, f.bob.agent)
	if err != nil || outcome != agenttransport.ReceiptRefused {
		t.Fatal("permanent refusal not reported")
	}
	f.clock.n.Add(61)
	if _, err = f.lane.commitEnvelope(t.Context(), f.message(f.bob, f.alice), start+60, f.bob.agent); err != nil {
		t.Fatal(err)
	}
}

func TestDirectTwoMissesResetOnceThenTwoMissesCoolDown(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	p := x.a.peers[x.f.bob.agent]
	binding := p.binding
	x.ad.pingOutcomes = []error{ErrUnavailable, ErrUnavailable, ErrUnavailable, ErrUnavailable}
	for i := 0; i < 2; i++ {
		x.clock.advance(15 * time.Second)
		_ = x.a.Tick(t.Context())
	}
	if x.ad.resets != 1 || p.state != DirectActive || !p.reset || p.binding != binding {
		t.Fatal("reset lost established binding")
	}
	for i := 0; i < 2; i++ {
		x.clock.advance(15 * time.Second)
		_ = x.a.Tick(t.Context())
	}
	if x.a.Snapshot(x.f.bob.agent).State != DirectCooldown || p.binding != binding || x.ad.resets != 1 {
		t.Fatal("second missed pair did not cool down with preserved binding")
	}
}

func TestDirectPublicationRequiresOwnerOptInAndOwnTransportIdentity(t *testing.T) {
	x := newDirectFixture(t)
	f := x.f
	f.config.Delegation = f.alice.wire
	f.lane.config.Delegation = f.alice.wire
	m := credentialManager(t, f, f.alice, func(context.Context, string) error { return nil })
	h, err := agenttransport.DecodeHintRecord(x.hint)
	if err != nil {
		t.Fatal(err)
	}
	c := PublicationConfig{Directories: []string{relayOne, relayTwo}, Directory: func(string) (Directory, error) { return &fakeDirectory{records: map[[32]byte][]byte{}}, nil }, DirectEntries: h.Hint.Direct}
	f.lane.direct = x.a
	c.DirectEntries[0].ADNLID = [32]byte(x.ad.local)
	if p, err := OpenPublisher(f.lane, m, c); err == nil {
		if closeErr := p.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("disabled owner advertised direct address")
	}
	f.lane.config.Direct = true
	f.lane.direct = x.a
	c.DirectEntries[0].ADNLID = [32]byte(x.bd.local)
	if p, err := OpenPublisher(f.lane, m, c); err == nil {
		if closeErr := p.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("another transport identity advertised")
	}
	c.DirectEntries[0].ADNLID = [32]byte(x.ad.local)
	c.DirectEntries[0].Port++
	if p, err := OpenPublisher(f.lane, m, c); err == nil {
		if closeErr := p.Close(); closeErr != nil {
			t.Error(closeErr)
		}
		t.Fatal("port differing from the sidecar's bound port advertised")
	}
	c.DirectEntries[0].Port = 0
	p, err := OpenPublisher(f.lane, m, c)
	if err != nil {
		t.Fatal(err)
	}
	defer p.Close()
	if p.config.DirectEntries[0].Port != x.a.info.Port || c.DirectEntries[0].Port != 0 {
		t.Fatal("actual bound port not filled, or caller configuration mutated")
	}
	fingerprint, err := encodePublicationConfig(f.config.Relays, nil, c)
	if err != nil {
		t.Fatal(err)
	}
	c.DirectEntries = nil
	other, err := encodePublicationConfig(f.config.Relays, nil, c)
	if err != nil || bytes.Equal(fingerprint, other) {
		t.Fatal("direct entries absent from publication identity")
	}
}

func TestDirectProbingNeverDelaysTheDueRelayEnvelope(t *testing.T) {
	x := newDirectFixture(t)
	f := x.f
	f.lane.direct = x.a
	f.lane.config.HintPolicy = agenttransport.HintPolicy{AllowPrivateIPv4: true}
	route := f.peerRoute()
	route.HintRecord = x.hint
	entered, release := make(chan struct{}), make(chan struct{})
	x.ad.queryHook = func(ctx context.Context) {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	if _, err := f.lane.Queue(t.Context(), "probing", f.message(f.alice, f.bob), start+3600); err != nil {
		t.Fatal(err)
	}
	if err := f.lane.tryDirect(t.Context(), "probing", route); err != nil {
		t.Fatal(err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("probe not started")
	}
	if x.a.Snapshot(f.bob.agent).State != DirectProbing {
		t.Fatal("probe did not block at fake")
	}
	if _, err := f.lane.Attempt(t.Context(), "probing", route, 0); err != nil {
		t.Fatal(err)
	}
	if len(f.relays[relayOne].deposits) != 1 || x.ad.sends != 0 {
		t.Fatal("due envelope waited for direct")
	}
	close(release)
	x.a.wg.Wait()
	if x.a.Snapshot(f.bob.agent).State != DirectActive {
		t.Fatal("probe did not complete")
	}
}

func TestDirectAmbiguityCannotSilentlyResealWhenTheOldCardIsRevoked(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	f := x.f
	f.lane.direct = x.a
	f.lane.config.HintPolicy = agenttransport.HintPolicy{AllowPrivateIPv4: true}
	first, second := f.peerRoute(), f.peerRoute()
	first.HintRecord = x.hint
	second.HintRecord = x.hint
	if _, err := f.lane.Queue(t.Context(), "ambiguous-card", f.message(f.alice, f.bob), start+7200); err != nil {
		t.Fatal(err)
	}
	x.ad.sendError = ErrUnavailable
	if err := f.lane.tryDirect(t.Context(), "ambiguous-card", first); err != nil {
		t.Fatal(err)
	}
	old, err := f.lane.readDelivery(deliveryName("ambiguous-card"))
	if err != nil {
		t.Fatal(err)
	}
	check := f.lane.config.VerifyCard
	f.lane.config.VerifyCard = func(ctx context.Context, raw []byte, now time.Time) (agentpacketseal.RecipientKey, agentpacketseal.KeyCard, error) {
		if bytes.Equal(raw, first.CardPacket) {
			return agentpacketseal.RecipientKey{}, agentpacketseal.KeyCard{}, ErrRefused
		}
		return check(ctx, raw, now)
	}
	if _, err = f.lane.Attempt(t.Context(), "ambiguous-card", second, 0); !errors.Is(err, ErrPeerRevoked) {
		t.Fatal("ambiguous direct seal replaced", err)
	}
	current, err := f.lane.readDelivery(deliveryName("ambiguous-card"))
	if err != nil || len(current.Generations) != 1 || !bytes.Equal(old.Generations[0].Envelope, current.Generations[0].Envelope) || len(f.relays[relayOne].deposits) != 0 {
		t.Fatal("revoked direct fallback resealed", err)
	}
}

func TestDirectAuthorityIsRecheckedAfterPacketVerificationBeforeInboxWrite(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	f := x.f
	f.lane.direct = x.a
	writes := 0
	f.lane.config.Store = func(context.Context, []byte) error { writes++; return nil }
	check := f.lane.config.VerifyPacket
	f.lane.config.VerifyPacket = func(ctx context.Context, p agentpacket.Packet) error {
		err := check(ctx, p)
		x.clock.advance(601 * time.Second)
		return err
	}
	if _, err := f.lane.commitEnvelope(t.Context(), f.message(f.bob, f.alice), start+3600, f.bob.agent); err == nil || writes != 0 {
		t.Fatal("expired direct authority wrote inbox", err, writes)
	}
}

func TestDirectA11ThroughProductionScheduler(t *testing.T) {
	x := newDirectFixture(t)
	f := x.f
	f.lane.direct = x.a
	f.lane.config.HintPolicy = agenttransport.HintPolicy{AllowPrivateIPv4: true}
	bConfig := f.config
	bConfig.StateDir = t.TempDir()
	if err := os.Chmod(bConfig.StateDir, 0700); err != nil {
		t.Fatal(err)
	}
	bConfig.AgentID = f.bob.agent
	bConfig.Delegation = f.bob.wire
	bConfig.Credentials = credentialManager(t, f, f.bob, func(context.Context, string) error { return nil })
	bConfig.SignCard = func(_ context.Context, card agentpacketseal.KeyCard) ([]byte, error) {
		return f.cardPacket(f.bob, card), nil
	}
	bob, err := Open(t.Context(), bConfig)
	if err != nil {
		t.Fatal(err)
	}
	defer bob.Close()
	bob.direct = x.b
	x.b.c.ReceiveEnvelope = bob.receiveDirect
	card, err := bob.CurrentCard(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	route := Route{HintRecord: x.hint, CardPacket: card.Packet}
	resolver, _ := resolverFixture(t, f)
	scheduler, err := OpenScheduler(f.lane, resolver)
	if err != nil {
		t.Fatal(err)
	}
	defer scheduler.Close()
	entered, release := make(chan struct{}), make(chan struct{})
	x.ad.queryHook = func(ctx context.Context) {
		close(entered)
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	queue := func(id string, seq uint64) {
		raw := f.message(f.alice, f.bob)
		p, err := agentpacket.DecodeJSON(raw)
		if err != nil {
			t.Fatal(err)
		}
		p.Sequence = seq
		p.Nonce[0] = byte(seq)
		raw, err = agentpacket.EncodeJSON(p)
		if err != nil {
			t.Fatal(err)
		}
		if _, err = f.lane.Queue(t.Context(), id, raw, start+86400); err != nil {
			t.Fatal(err)
		}
	}
	queue("first", 1)
	view, err := scheduler.Advance(t.Context(), "first", route)
	if err != nil || view.Copies != 2 {
		t.Fatal("first envelope was not relay-first", view, err)
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("scheduler never started probe")
	}
	close(release)
	x.a.wg.Wait()
	if x.a.Snapshot(f.bob.agent).State != DirectActive {
		t.Fatal("hello did not activate direct")
	}
	if _, err = bob.Poll(t.Context()); err != nil {
		t.Fatal(err)
	}
	for _, r := range f.relays {
		r.mu.Lock()
		r.deposits = nil
		r.mu.Unlock()
	}
	queue("second", 2)
	view, err = scheduler.Advance(t.Context(), "second", route)
	if err != nil || view.State != "carried" || view.Copies != 0 || view.Code != "" || x.ad.sends != 1 {
		t.Fatal("later envelope did not use direct", view, err)
	}
	for _, r := range f.relays {
		if len(r.deposits) != 0 {
			t.Fatal("valid direct receipt deposited at a relay")
		}
	}
	// The recipient commits, but its signed receipt is lost. Both relay copies
	// must be the exact original seal and must not execute that packet again.
	x.ad.answerHook = func([]byte) []byte { return nil }
	queue("lost-receipt", 3)
	view, err = scheduler.Advance(t.Context(), "lost-receipt", route)
	if err != nil || view.Copies != 2 {
		t.Fatal("lost receipt did not fall back", view, err)
	}
	sent := x.ad.sent[len(x.ad.sent)-1][len(adnlpath.DeliverDomain):]
	for _, r := range f.relays {
		if len(r.deposits) != 1 || !bytes.Equal(sent, r.deposits[0]) {
			t.Fatal("fallback changed journalled bytes")
		}
	}
	before := len(f.inbox)
	polled, err := bob.Poll(t.Context())
	if err != nil || polled.Stored != 0 || polled.Acknowledged != 2 || len(f.inbox) != before || before != 3 {
		t.Fatal("fallback duplicated execution", polled, err, before, len(f.inbox))
	}
}
