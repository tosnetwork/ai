package agentcarrier

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/hex"
	"errors"
	"sync"
	"testing"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/adnlpath"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

type directTimer struct {
	at time.Time
	ch chan time.Time
}
type directTestClock struct {
	base   *clock
	mu     sync.Mutex
	timers []directTimer
}

func (c *directTestClock) Now() time.Time { return c.base.Now() }
func (c *directTestClock) After(d time.Duration) <-chan time.Time {
	c.mu.Lock()
	defer c.mu.Unlock()
	ch := make(chan time.Time, 1)
	c.timers = append(c.timers, directTimer{c.Now().Add(d), ch})
	return ch
}
func (c *directTestClock) advance(d time.Duration) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.base.n.Add(int64(d / time.Second))
	now := c.Now()
	kept := c.timers[:0]
	for _, t := range c.timers {
		if !now.Before(t.at) {
			t.ch <- now
		} else {
			kept = append(kept, t)
		}
	}
	c.timers = kept
}

type directTestSigner struct {
	key        ed25519.PrivateKey
	delegation agenttransport.Delegation
}

func (s directTestSigner) SignDirectHello(_ context.Context, h agenttransport.Hello) (agenttransport.Hello, error) {
	return agenttransport.SignHello(h, s.key)
}
func (s directTestSigner) SignDirectReceipt(_ context.Context, r agenttransport.Receipt) (agenttransport.Receipt, error) {
	return agenttransport.SignReceipt(r, s.delegation, s.key)
}

type directTestDriver struct {
	mu                                  sync.Mutex
	chosen                              map[adnlpath.Key]bool
	dialled                             map[adnlpath.Channel]adnlpath.Key
	inbound                             map[adnlpath.Key]adnlpath.Channel
	pending                             map[uint32]adnlpath.Incoming
	generation                          uint64
	readyAfter                          time.Time
	queries                             int
	helloAnswers                        int
	ops                                 []string
	answerError                         error
	beforeAnswer                        func(context.Context)
	local                               adnlpath.Key
	remote                              *Direct
	egress                              bool
	pingError                           error
	pingHook                            func(context.Context, adnlpath.Channel) error
	pingOutcomes                        []error
	resetError                          error
	sendError                           error
	queryHook                           func(context.Context)
	queryBinding                        *adnlpath.Binding
	sendHook                            func(context.Context)
	answerHook                          func([]byte) []byte
	afterResponse                       func()
	events                              chan adnlpath.Incoming
	answers                             chan []byte
	discarded                           chan uint32
	pings, resets, dials, sends, closes int
	sent                                [][]byte
}

func (s *directTestDriver) Info(context.Context) (adnlpath.Info, error) {
	return adnlpath.Info{Local: s.local, ShortID: sha256.Sum256(s.local[:]), Port: 19000, AddressPolicy: "public", IPv4Egress: s.egress}, nil
}
func (s *directTestDriver) Dial(_ context.Context, a adnlpath.Address) (adnlpath.Channel, error) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.dials++
	s.ops = append(s.ops, "dial")
	ch := adnlpath.Channel{byte(s.dials)}
	if s.dialled == nil {
		s.dialled = map[adnlpath.Channel]adnlpath.Key{}
	}
	s.dialled[ch] = a.Peer
	return ch, nil
}
func (s *directTestDriver) binding() adnlpath.Binding {
	return adnlpath.Binding{Local: s.local, Peer: s.remote.info.Local}
}
func (s *directTestDriver) admits(peer adnlpath.Key) bool {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chosen[peer] {
		return true
	}
	for _, p := range s.dialled {
		if p == peer {
			return true
		}
	}
	return false
}
func (s *directTestDriver) incoming(peer adnlpath.Key) adnlpath.Channel {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.inbound == nil {
		s.inbound = map[adnlpath.Key]adnlpath.Channel{}
	}
	if ch, ok := s.inbound[peer]; ok {
		return ch
	}
	raw := append(append([]byte("inbound"), s.local[:]...), peer[:]...)
	raw = append(raw, byte(s.generation))
	hash := sha256.Sum256(raw)
	var ch adnlpath.Channel
	copy(ch[:], hash[:16])
	s.inbound[peer] = ch
	return ch
}
func (s *directTestDriver) answered(peer adnlpath.Key) {
	s.mu.Lock()
	defer s.mu.Unlock()
	if s.chosen == nil {
		s.chosen = map[adnlpath.Key]bool{}
	}
	s.chosen[peer] = true
}
func (s *directTestDriver) reconnect(ready time.Time) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.generation++
	s.dialled = nil
	s.inbound = nil
	s.chosen = nil
	s.pending = nil
	s.readyAfter = ready
}
func (s *directTestDriver) Ping(ctx context.Context, ch adnlpath.Channel, _ time.Duration) (adnlpath.Binding, error) {
	s.mu.Lock()
	s.pings++
	s.ops = append(s.ops, "ping")
	hook, err := s.pingHook, s.pingError
	if len(s.pingOutcomes) > 0 {
		err = s.pingOutcomes[0]
		s.pingOutcomes = s.pingOutcomes[1:]
	}
	s.mu.Unlock()
	remote := s.remote.c.Driver.(*directTestDriver)
	remote.mu.Lock()
	ready := remote.readyAfter
	remote.mu.Unlock()
	if !remote.admits(s.local) || s.remote.c.Clock.Now().Before(ready) {
		return s.binding(), adnlpath.ErrTimeout
	}
	if hook != nil {
		err = hook(ctx, ch)
	}
	return s.binding(), err
}
func (s *directTestDriver) Query(ctx context.Context, _ adnlpath.Channel, b []byte, _ time.Duration, _ int) (adnlpath.Message, error) {
	s.mu.Lock()
	s.queries++
	s.ops = append(s.ops, "query")
	s.mu.Unlock()
	if s.queryHook != nil {
		s.queryHook(ctx)
	}
	if ctx.Err() != nil {
		return adnlpath.Message{}, ctx.Err()
	}
	remote := s.remote.c.Driver.(*directTestDriver)
	remote.mu.Lock()
	ready := remote.readyAfter
	remote.mu.Unlock()
	if s.remote.c.Clock.Now().Before(ready) {
		return adnlpath.Message{}, adnlpath.ErrTimeout
	}
	in := adnlpath.Incoming{Channel: remote.incoming(s.local), Transport: "adnl", Binding: adnlpath.Binding{Local: s.remote.info.Local, Peer: s.local}, Body: b}
	raw, err := s.remote.acceptHello(ctx, in)
	if err == nil {
		remote.mu.Lock()
		remote.helloAnswers++
		remote.mu.Unlock()
		if !s.remote.finishHello(ctx, in, raw, s.remote.c.Clock.Now().Add(DirectProbeTimeout), true) {
			return adnlpath.Message{}, ErrUnavailable
		}
		remote.answered(s.local)
	}
	binding := s.binding()
	if s.queryBinding != nil {
		binding = *s.queryBinding
	}
	return adnlpath.Message{Binding: binding, Body: raw}, err
}
func (s *directTestDriver) Send(ctx context.Context, _ adnlpath.Channel, b []byte, _ time.Duration, _ int) (adnlpath.Message, error) {
	s.sends++
	s.sent = append(s.sent, bytes.Clone(b))
	if s.sendHook != nil {
		s.sendHook(ctx)
	}
	if s.sendError != nil {
		return adnlpath.Message{}, s.sendError
	}
	if ctx.Err() != nil {
		return adnlpath.Message{}, ctx.Err()
	}
	remote := s.remote.c.Driver.(*directTestDriver)
	raw, err := s.remote.acceptDelivery(ctx, adnlpath.Incoming{Channel: remote.incoming(s.local), Transport: "rldp2", Binding: adnlpath.Binding{Local: s.remote.info.Local, Peer: s.local}, Body: b})
	if err == nil {
		remote.answered(s.local)
	}
	if s.answerHook != nil {
		raw = s.answerHook(raw)
	}
	if s.afterResponse != nil {
		s.afterResponse()
	}
	return adnlpath.Message{Binding: s.binding(), Body: raw}, err
}
func (s *directTestDriver) Reset(context.Context, adnlpath.Channel, time.Duration) (adnlpath.Binding, error) {
	s.resets++
	return s.binding(), s.resetError
}
func (s *directTestDriver) CloseChannel(_ context.Context, ch adnlpath.Channel) error {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.closes++
	delete(s.dialled, ch)
	for peer, in := range s.inbound {
		if in == ch {
			delete(s.inbound, peer)
			delete(s.chosen, peer)
		}
	}
	return nil
}
func (s *directTestDriver) Receive(ctx context.Context) (adnlpath.Incoming, error) {
	select {
	case in := <-s.events:
		s.mu.Lock()
		if s.pending == nil {
			s.pending = map[uint32]adnlpath.Incoming{}
		}
		s.pending[in.ID] = in
		s.mu.Unlock()
		return in, nil
	case <-ctx.Done():
		return adnlpath.Incoming{}, ctx.Err()
	}
}
func (s *directTestDriver) Answer(ctx context.Context, id uint32, raw []byte) error {
	if s.beforeAnswer != nil {
		s.beforeAnswer(ctx)
	}
	if s.answerError != nil {
		return s.answerError
	}
	if ctx.Err() != nil {
		return ctx.Err()
	}
	s.mu.Lock()
	in, ok := s.pending[id]
	delete(s.pending, id)
	s.mu.Unlock()
	if ok {
		s.answered(in.Binding.Peer)
	}
	if s.answers != nil {
		select {
		case s.answers <- bytes.Clone(raw):
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func (s *directTestDriver) Discard(ctx context.Context, id uint32) error {
	if s.discarded != nil {
		select {
		case s.discarded <- id:
		case <-ctx.Done():
			return ctx.Err()
		}
	}
	return nil
}
func (s *directTestDriver) Close() error { s.reconnect(time.Time{}); return nil }

type directFixture struct {
	f        *fixture
	clock    *directTestClock
	a, b     *Direct
	ad, bd   *directTestDriver
	hint     []byte
	stored   int
	admitted bool
}

func directGrant(t *testing.T, f *fixture, p *person) {
	t.Helper()
	d, err := agenttransport.DecodeDelegation(p.wire)
	if err != nil {
		t.Fatal(err)
	}
	d.Purposes |= agenttransport.Direct
	wire, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	p.wire = wire
	hash := sha256.Sum256(wire)
	f.resolver.mu.Lock()
	defer f.resolver.mu.Unlock()
	s := f.resolver.state[p.agent]
	s.State.GetAgent().DelegationAdmissions = append(s.State.GetAgent().DelegationAdmissions, &nativev1.DelegationAdmissionV1{Digest: "sha256:" + hex.EncodeToString(hash[:]), AdmissionEpoch: 1})
	s.AdmissionEpochs[hash] = 1
	f.resolver.state[p.agent] = s
}
func newDirectFixture(t *testing.T) *directFixture {
	t.Helper()
	f := newFixture(t)
	directGrant(t, f, f.alice)
	directGrant(t, f, f.bob)
	x := &directFixture{f: f, clock: &directTestClock{base: f.clock}, admitted: true}
	x.ad = &directTestDriver{local: adnlpath.Key(testKey("direct-a-adnl").Public().(ed25519.PublicKey)), egress: true}
	x.bd = &directTestDriver{local: adnlpath.Key(testKey("direct-b-adnl").Public().(ed25519.PublicKey)), egress: true}
	makeDirect := func(p *person, driver *directTestDriver) *Direct {
		grant, err := agenttransport.DecodeDelegation(p.wire)
		if err != nil {
			t.Fatal(err)
		}
		d, err := newDirect(t.Context(), DirectConfig{Enabled: true, AgentID: p.agent, Delegation: p.wire, Verifier: f.verifier, Driver: driver, Signer: directTestSigner{p.transport, grant}, Clock: x.clock, AdmittedContact: func(string) bool { return x.admitted }, ReceiveEnvelope: func(context.Context, string, []byte) (agenttransport.ReceiptOutcome, error) {
			x.stored++
			return agenttransport.ReceiptStored, nil
		}, HintPolicy: agenttransport.HintPolicy{AllowPrivateIPv4: true}}, false)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() {
			if err := d.Close(); err != nil {
				t.Error(err)
			}
		})
		return d
	}
	x.a = makeDirect(f.alice, x.ad)
	x.b = makeDirect(f.bob, x.bd)
	x.ad.remote = x.b
	x.bd.remote = x.a
	x.hint = x.makeHint(t)
	return x
}
func (x *directFixture) makeHint(t *testing.T) []byte {
	t.Helper()
	d, err := agenttransport.DecodeDelegation(x.f.bob.wire)
	if err != nil {
		t.Fatal(err)
	}
	ip := sha256.Sum256([]byte("direct-address"))
	h, err := agenttransport.SignHint(agenttransport.Hint{Delegation: d, IssuedAt: start, ExpiresAt: start + 21600, Relays: []string{relayOne, relayTwo}, Direct: []agenttransport.DirectEntry{{Kind: 1, ADNLID: [32]byte(x.bd.local), IPv4: [4]byte{ip[0], ip[1], ip[2], ip[3]}, Port: 19000, InboundClass: 1}}}, x.f.bob.transport)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := (agenttransport.HintRecord{Hint: h, Objects: []agenttransport.HintObject{}}).Encode()
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
func (x *directFixture) connect(t *testing.T) {
	t.Helper()
	h, err := agenttransport.DecodeHintRecord(x.hint)
	if err != nil {
		t.Fatal(err)
	}
	x.a.mu.Lock()
	x.a.peers[x.f.bob.agent] = &directPeer{state: DirectProbing, serial: 1, hint: sha256.Sum256(x.hint), entry: h.Hint.Direct[0]}
	x.a.mu.Unlock()
	x.a.probe(t.Context(), x.f.bob.agent, x.hint, h.Hint.Direct[0], 1)
	if s := x.a.Snapshot(x.f.bob.agent); s.State != DirectActive {
		t.Fatalf("probe: %+v", s)
	}
}

func TestDirectHelloAndBothOwnerFlags(t *testing.T) {
	for _, side := range []string{"initiator", "responder", "egress", "contact"} {
		t.Run(side, func(t *testing.T) {
			x := newDirectFixture(t)
			if side == "initiator" {
				x.a.c.Enabled = false
			}
			if side == "responder" {
				x.b.c.Enabled = false
			}
			if side == "egress" {
				x.a.info.IPv4Egress = false
			}
			if side == "contact" {
				x.admitted = false
			}
			if side == "responder" {
				h, _ := agenttransport.DecodeHintRecord(x.hint)
				x.a.peers[x.f.bob.agent] = &directPeer{state: DirectProbing, serial: 1}
				x.a.probe(t.Context(), x.f.bob.agent, x.hint, h.Hint.Direct[0], 1)
				if x.a.Snapshot(x.f.bob.agent).State == DirectActive || x.bd.helloAnswers != 0 {
					t.Fatal("disabled responder accepted")
				}
			} else if x.a.Consider(x.f.bob.agent, x.hint, true) {
				t.Fatal("ineligible probe")
			}
		})
	}
	x := newDirectFixture(t)
	x.connect(t)
	if x.b.Snapshot(x.f.alice.agent).State != DirectActive {
		t.Fatal("responder not active")
	}
}
func TestDirectKeepaliveResetCooldownIdleAndRevocation(t *testing.T) {
	t.Run("keepalive", func(t *testing.T) {
		x := newDirectFixture(t)
		x.connect(t)
		x.clock.advance(14 * time.Second)
		if err := x.a.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if x.ad.pings != 0 {
			t.Fatal("early keepalive")
		}
		x.clock.advance(time.Second)
		if err := x.a.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if x.ad.pings != 1 {
			t.Fatal("missing keepalive")
		}
		x.ad.pingError = ErrUnavailable
		x.clock.advance(15 * time.Second)
		_ = x.a.Tick(t.Context())
		x.clock.advance(15 * time.Second)
		x.ad.resetError = ErrUnavailable
		_ = x.a.Tick(t.Context())
		s := x.a.Snapshot(x.f.bob.agent)
		if s.State != DirectCooldown || s.CooldownUntil != x.clock.Now().Add(time.Hour) || x.ad.resets != 1 {
			t.Fatalf("reset/cooldown %+v", s)
		}
	})
	t.Run("idle", func(t *testing.T) {
		x := newDirectFixture(t)
		x.connect(t)
		x.clock.advance(300 * time.Second)
		if err := x.a.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		x.clock.advance(300 * time.Second)
		if err := x.a.Tick(t.Context()); err != nil {
			t.Fatal(err)
		}
		if x.a.Snapshot(x.f.bob.agent).State != DirectRelay {
			t.Fatal("idle session retained")
		}
	})
	t.Run("revoked", func(t *testing.T) {
		x := newDirectFixture(t)
		x.connect(t)
		x.f.resolver.withdraw(x.f.bob)
		x.clock.advance(300 * time.Second)
		_ = x.a.Tick(t.Context())
		if x.a.Snapshot(x.f.bob.agent).State != DirectRelay {
			t.Fatal("revoked session retained")
		}
		if x.a.Consider(x.f.bob.agent, x.hint, true) {
			t.Fatal("revoked hint reused")
		}
	})
	t.Run("contact", func(t *testing.T) {
		x := newDirectFixture(t)
		x.connect(t)
		x.admitted = false
		if err := x.a.ContactChanged(x.f.bob.agent); err != nil {
			t.Fatal(err)
		}
		if x.a.Snapshot(x.f.bob.agent).State != DirectRelay {
			t.Fatal("removed contact retained")
		}
	})
}
func TestDirectDeadlineAndCooldownBounds(t *testing.T) {
	x := newDirectFixture(t)
	if directBudget(adnlpath.MaxEnvelope) != 13*time.Second || directBudget(1) <= 5*time.Second {
		t.Fatal("delivery budget")
	}
	p := &directPeer{}
	for _, h := range []time.Duration{1, 2, 4, 8, 16, 24, 24} {
		x.a.mu.Lock()
		x.a.failLocked(p, true)
		x.a.mu.Unlock()
		if p.cooldown != x.clock.Now().Add(h*time.Hour) {
			t.Fatal("backoff")
		}
	}
	ctx, cancel := x.a.budget(t.Context(), 5*time.Second)
	defer cancel()
	x.clock.advance(5 * time.Second)
	select {
	case <-ctx.Done():
	case <-time.After(time.Second):
		t.Fatal("fake deadline not enforced")
	}
}
func TestDirectRefreshFailureDoesNotInvalidateRelayLane(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	x.clock.advance(601 * time.Second)
	x.f.resolver.mu.Lock()
	x.f.resolver.failure = errors.New("unavailable")
	x.f.resolver.mu.Unlock()
	_ = x.a.Tick(t.Context())
	if x.a.Snapshot(x.f.bob.agent).State != DirectRelay {
		t.Fatal("stale direct authority retained")
	}
	if x.f.lane.direct != nil {
		t.Fatal("default unexpectedly enables direct")
	}
}

func (x *directFixture) envelope(t *testing.T) []byte {
	t.Helper()
	seed := sha256.Sum256([]byte("direct-envelope-key"))
	key, err := agentpacketseal.NewPrivateKey(x.f.bob.agent, seed[:])
	if err != nil {
		t.Fatal(err)
	}
	pub, err := key.PublicKey()
	if err != nil {
		t.Fatal(err)
	}
	secret := sha256.Sum256([]byte("direct-envelope-secret"))
	raw, err := agentpacketseal.Seal(agentpacketseal.RecipientKey{AgentID: x.f.bob.agent, KeyID: key.KeyID, PublicKey: pub}, secret, x.f.message(x.f.alice, x.f.bob), start+3600)
	if err != nil {
		t.Fatal(err)
	}
	return raw
}

func TestDirectReceiptAndAmbiguousFallback(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	raw := x.envelope(t)
	ok, outcome, err := x.a.Deliver(t.Context(), x.f.bob.agent, x.hint, raw)
	if err != nil || !ok || outcome != agenttransport.ReceiptStored || x.stored != 1 {
		t.Fatalf("direct delivery %v %v %v stores=%d", ok, outcome, err, x.stored)
	}
	x.ad.sendError = ErrUnavailable
	for i := 0; i < 2; i++ {
		ok, _, err = x.a.Deliver(t.Context(), x.f.bob.agent, x.hint, raw)
		if ok || err == nil {
			t.Fatal("missing receipt treated as carried")
		}
		if !bytes.Equal(x.ad.sent[len(x.ad.sent)-1], append([]byte(adnlpath.DeliverDomain), raw...)) {
			t.Fatal("fallback bytes changed")
		}
	}
	if x.a.Snapshot(x.f.bob.agent).State != DirectCooldown {
		t.Fatal("two delivery failures did not cool down")
	}
}
func TestDirectNoLateSendOrReceiptAcrossBlockingRead(t *testing.T) {
	for _, kind := range []string{"delegation", "freshness", "receipt-budget"} {
		t.Run(kind, func(t *testing.T) {
			x := newDirectFixture(t)
			x.connect(t)
			raw := x.envelope(t)
			if kind == "delegation" {
				x.a.mu.Lock()
				x.a.peers[x.f.bob.agent].until = start + 1
				x.a.mu.Unlock()
			}
			if kind == "freshness" {
				x.clock.advance(599 * time.Second)
			}
			x.ad.afterResponse = func() {
				if kind == "freshness" {
					x.clock.advance(2 * time.Second)
				} else if kind == "delegation" {
					x.clock.advance(time.Second)
				} else {
					x.clock.advance(13 * time.Second)
				}
			}
			ok, _, err := x.a.Deliver(t.Context(), x.f.bob.agent, x.hint, raw)
			if ok || err == nil {
				t.Fatal("late receipt accepted")
			}
		})
	}
}
func TestDirectProbeFiveSecondBudget(t *testing.T) {
	x := newDirectFixture(t)
	x.ad.queryHook = func(context.Context) { x.clock.advance(5 * time.Second) }
	h, err := agenttransport.DecodeHintRecord(x.hint)
	if err != nil {
		t.Fatal(err)
	}
	x.a.peers[x.f.bob.agent] = &directPeer{state: DirectProbing, serial: 1}
	// Isolate the absolute commit deadline from context-timer scheduling.
	x.a.probe(t.Context(), x.f.bob.agent, x.hint, h.Hint.Direct[0], 1)
	if x.a.Snapshot(x.f.bob.agent).State != DirectCooldown {
		t.Fatal("late hello enabled direct")
	}
}
func TestDirectCrossedDialKeepsSmallerInitiator(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	peer := x.f.alice
	d, err := agenttransport.DecodeDelegation(peer.wire)
	if err != nil {
		t.Fatal(err)
	}
	nonce := sha256.Sum256([]byte("crossed"))
	hello, err := agenttransport.SignHello(agenttransport.Hello{Role: agenttransport.HelloInitiator, Delegation: d, LocalADNL: [32]byte(x.ad.local), PeerADNL: [32]byte(x.bd.local), InitiatorNonce: nonce, IssuedAt: start}, peer.transport)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := hello.Encode()
	if err != nil {
		t.Fatal(err)
	}
	p := x.b.peers[peer.agent]
	smaller := x.bd.local
	if bytes.Compare(x.ad.local[:], smaller[:]) < 0 {
		smaller = x.ad.local
	}
	p.initiator = smaller
	_, err = x.b.acceptHello(t.Context(), adnlpath.Incoming{Channel: adnlpath.Channel{2}, Transport: "adnl", Binding: adnlpath.Binding{Local: x.bd.local, Peer: x.ad.local}, Body: wire})
	if bytes.Compare(smaller[:], x.ad.local[:]) < 0 && err == nil {
		t.Fatal("larger crossed initiator replaced winner")
	}
	if x.b.peers[peer.agent].initiator != smaller {
		t.Fatal("wrong crossed winner")
	}
}
func TestDirectBoundsAndCooldownEntryChange(t *testing.T) {
	x := newDirectFixture(t)
	for i := 0; i < MaxDirectSessions; i++ {
		x.a.peers[string(rune(i+1))] = &directPeer{state: DirectActive}
	}
	if x.a.Consider(x.f.bob.agent, x.hint, true) {
		t.Fatal("session limit exceeded")
	}
	clear(x.a.peers)
	x.a.probes[x.f.bob.agent] = x.clock.Now()
	if x.a.Consider(x.f.bob.agent, x.hint, true) {
		t.Fatal("peer budget bypassed")
	}
	clear(x.a.probes)
	for i := 0; i < MaxDirectProbes; i++ {
		x.a.global = append(x.a.global, x.clock.Now())
	}
	if x.a.Consider(x.f.bob.agent, x.hint, true) {
		t.Fatal("global budget bypassed")
	}
	x.clock.advance(time.Minute)
	if !x.a.Consider(x.f.bob.agent, x.hint, true) {
		t.Fatal("minute budget did not refill")
	}
	x.a.wg.Wait()
}

func TestDirectInvalidReceiptFallsBackAndNoEntryNeverProbes(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	x.ad.answerHook = func(raw []byte) []byte { raw[len(raw)-1] ^= 1; return raw }
	ok, _, err := x.a.Deliver(t.Context(), x.f.bob.agent, x.hint, x.envelope(t))
	if ok || err == nil {
		t.Fatal("invalid receipt accepted")
	}
	if x.a.Snapshot(x.f.bob.agent).State != DirectActive {
		t.Fatal("first failure cooled down")
	}
	route := x.f.peerRoute()
	x.a.peers = map[string]*directPeer{}
	if x.a.Consider(x.f.bob.agent, route.HintRecord, true) {
		t.Fatal("NAT-to-NAT probe")
	}
}

func TestDirectResponderRateConcurrencyAndBodyBounds(t *testing.T) {
	for _, kind := range []string{"rate", "peer-inflight", "lane-inflight", "body"} {
		t.Run(kind, func(t *testing.T) {
			x := newDirectFixture(t)
			x.connect(t)
			p := x.b.peers[x.f.alice.agent]
			raw := append([]byte(adnlpath.DeliverDomain), x.envelope(t)...)
			in := adnlpath.Incoming{Channel: p.channel, Transport: "rldp2", Binding: p.binding, Body: raw}
			switch kind {
			case "rate":
				for i := 0; i < 60; i++ {
					if _, err := x.b.acceptDelivery(t.Context(), in); err != nil {
						t.Fatal("below rate limit", i, err)
					}
				}
			case "peer-inflight":
				p.inFlight = 4
			case "lane-inflight":
				x.b.inFlight = 16
			case "body":
				in.Body = make([]byte, adnlpath.MaxEnvelope+len(adnlpath.DeliverDomain)+1)
			}
			before := x.stored
			if _, err := x.b.acceptDelivery(t.Context(), in); err == nil || x.stored != before {
				t.Fatal("request bound bypassed")
			}
		})
	}
}

func TestDirectStalledKeepaliveDoesNotDelayAnotherSession(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	p := *x.a.peers[x.f.bob.agent]
	p.channel = adnlpath.Channel{2}
	x.a.peers["another-admitted-peer"] = &p
	entered, release := make(chan adnlpath.Channel, 2), make(chan struct{})
	defer close(release)
	x.ad.pingHook = func(ctx context.Context, ch adnlpath.Channel) error {
		entered <- ch
		select {
		case <-release:
		case <-ctx.Done():
		}
		return nil
	}
	x.clock.advance(15 * time.Second)
	done := make(chan error, 1)
	go func() { done <- x.a.Tick(t.Context()) }()
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("first keepalive did not start")
	}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("stalled peer serialized unrelated keepalive")
	}
	// Cancellation finishes the blocked peer; no wall-clock delay orders the test.
	x.clock.advance(5 * time.Second)
	if err := <-done; err == nil {
		t.Fatal("stalled keepalive did not time out")
	}
}

func TestDirectKeepaliveCadenceDoesNotAddRoundTripTime(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	x.ad.pingHook = func(context.Context, adnlpath.Channel) error { x.clock.advance(4 * time.Second); return nil }
	x.clock.advance(15 * time.Second)
	if err := x.a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	x.clock.advance(11 * time.Second)
	if err := x.a.Tick(t.Context()); err != nil {
		t.Fatal(err)
	}
	if x.ad.pings != 2 {
		t.Fatal("round trip extended the 15-second keepalive interval")
	}
}

func TestDirectReceiverDispatchesHelloDeliveryAndSilentRefusal(t *testing.T) {
	x := newDirectFixture(t)
	if err := x.b.Close(); err != nil {
		t.Fatal(err)
	}
	x.bd.events = make(chan adnlpath.Incoming, 3)
	x.bd.answers = make(chan []byte, 3)
	x.bd.discarded = make(chan uint32, 1)
	b, err := NewDirect(t.Context(), x.b.c)
	if err != nil {
		t.Fatal(err)
	}
	defer b.Close()
	x.b = b
	x.ad.remote = b
	grant, err := agenttransport.DecodeDelegation(x.f.alice.wire)
	if err != nil {
		t.Fatal(err)
	}
	nonce := sha256.Sum256([]byte("incoming-hello"))
	hello, err := agenttransport.SignHello(agenttransport.Hello{Role: agenttransport.HelloInitiator, Delegation: grant, LocalADNL: [32]byte(x.ad.local), PeerADNL: [32]byte(x.bd.local), InitiatorNonce: nonce, IssuedAt: start}, x.f.alice.transport)
	if err != nil {
		t.Fatal(err)
	}
	wire, err := hello.Encode()
	if err != nil {
		t.Fatal(err)
	}
	in := adnlpath.Incoming{ID: 1, Channel: adnlpath.Channel{1}, Transport: "adnl", Binding: adnlpath.Binding{Local: x.bd.local, Peer: x.ad.local}, Body: wire}
	x.bd.events <- in
	var answer []byte
	select {
	case answer = <-x.bd.answers:
	case <-time.After(2 * time.Second):
		t.Fatal("receiver did not answer authenticated hello")
	}
	if _, err = x.f.verifier.VerifyHello(t.Context(), answer, agenttransport.HelloExpectation{Role: agenttransport.HelloResponder, LocalADNL: [32]byte(x.ad.local), PeerADNL: [32]byte(x.bd.local), ExpectedAgent: x.f.bob.agent, InitiatorNonce: nonce, AdmittedContact: func(string) bool { return true }}); err != nil {
		t.Fatal(err)
	}
	in.ID = 2
	in.Body = []byte("invalid")
	x.bd.events <- in
	select {
	case id := <-x.bd.discarded:
		if id != 2 {
			t.Fatal("wrong discard")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("invalid hello was not discarded")
	}
	raw := x.envelope(t)
	in.ID = 3
	in.Transport = "rldp2"
	in.Body = append([]byte(adnlpath.DeliverDomain), raw...)
	x.bd.events <- in
	select {
	case answer = <-x.bd.answers:
	case <-time.After(2 * time.Second):
		t.Fatal("receiver did not answer durable delivery")
	}
	h, err := agentpacketseal.ParseEnvelope(raw)
	if err != nil {
		t.Fatal(err)
	}
	bobGrant, err := agenttransport.DecodeDelegation(x.f.bob.wire)
	if err != nil {
		t.Fatal(err)
	}
	receipt, err := x.f.verifier.VerifyReceipt(t.Context(), answer, x.f.bob.wire, bobGrant.AgentDigest, h.EnvelopeID)
	if err != nil || receipt.Outcome != agenttransport.ReceiptStored || len(answer) > adnlpath.MaxAnswer || x.stored != 1 {
		t.Fatal("invalid stored receipt", receipt, err, x.stored)
	}
}
