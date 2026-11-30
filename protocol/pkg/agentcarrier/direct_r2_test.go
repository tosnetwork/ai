package agentcarrier

import (
	"bytes"
	"context"
	"errors"
	"runtime"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/adnlpath"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

func TestDirectIncomingHandleSharesOnlyTheAuthenticatedPeerAdmission(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	raw := append([]byte(adnlpath.DeliverDomain), x.envelope(t)...)
	in := adnlpath.Incoming{ID: 8, Channel: adnlpath.Channel{88}, Transport: "rldp2", Binding: x.bd.binding(), Body: raw}
	if in.Channel == x.b.peers[x.f.alice.agent].channel {
		t.Fatal("test did not use a separate incoming handle")
	}
	answer, err := x.b.acceptDelivery(t.Context(), in)
	if err != nil || len(answer) == 0 || x.stored != 1 {
		t.Fatal("authenticated pair rejected on a separate inbound handle", err)
	}
	in.Binding.Peer[0] ^= 1
	if other, err := x.b.acceptDelivery(t.Context(), in); err == nil || bytes.Equal(other, answer) || x.stored != 1 {
		t.Fatal("another authenticated peer inherited admission", err)
	}
}

func TestDirectHelloPrecedesAnyPing(t *testing.T) {
	x := newDirectFixture(t)
	ch, err := x.ad.Dial(t.Context(), adnlpath.Address{Peer: x.bd.local, Port: 19000})
	if err != nil {
		t.Fatal(err)
	}
	if _, err = x.ad.Ping(t.Context(), ch, DirectProbeTimeout); !errors.Is(err, adnlpath.ErrTimeout) {
		t.Fatal("unchosen responder sent a pong", err)
	}
	x.ad.ops = nil
	x.connect(t)
	if len(x.ad.ops) != 2 || x.ad.ops[0] != "dial" || x.ad.ops[1] != "query" {
		t.Fatal("probe used ping before hello", x.ad.ops)
	}
	if _, err = x.ad.Ping(t.Context(), x.a.peers[x.f.bob.agent].channel, DirectProbeTimeout); err != nil {
		t.Fatal("answered hello did not admit pings", err)
	}
}

func TestDirectSuccessfulPingStartsANewMissEpisode(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	x.ad.pingOutcomes = []error{ErrUnavailable, ErrUnavailable, nil, ErrUnavailable, ErrUnavailable}
	for i := 0; i < 2; i++ {
		x.clock.advance(DirectKeepalive)
		if err := x.a.Tick(t.Context()); i == 0 && err == nil {
			t.Fatal("first miss hidden")
		}
	}
	p := x.a.peers[x.f.bob.agent]
	if x.ad.resets != 1 || !p.reset || p.state != DirectActive {
		t.Fatal("first episode did not reset once")
	}
	x.clock.advance(DirectKeepalive)
	if err := x.a.Tick(t.Context()); err != nil || p.reset || p.misses != 0 {
		t.Fatal("successful ping did not end the miss episode", err)
	}
	for i := 0; i < 2; i++ {
		x.clock.advance(DirectKeepalive)
		_ = x.a.Tick(t.Context())
	}
	if x.ad.resets != 2 || x.ad.queries != 3 || p.state != DirectActive || !p.reset {
		t.Fatal("new miss episode inherited the old reset allowance", x.ad.resets, x.ad.queries)
	}
}

func TestDirectHelloUsesQueryAuthenticatedKeys(t *testing.T) {
	x := newDirectFixture(t)
	bad := x.ad.binding()
	info, err := x.bd.Info(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	bad.Peer = adnlpath.Key(info.ShortID)
	x.ad.queryBinding = &bad
	h, err := agenttransport.DecodeHintRecord(x.hint)
	if err != nil {
		t.Fatal(err)
	}
	x.a.peers[x.f.bob.agent] = &directPeer{state: DirectProbing, serial: 1, probeUntil: x.clock.Now().Add(DirectProbeTimeout)}
	x.a.probe(t.Context(), x.f.bob.agent, x.hint, h.Hint.Direct[0], 1)
	if x.a.Snapshot(x.f.bob.agent).State == DirectActive {
		t.Fatal("query short ID accepted as an authenticated public key")
	}
}

func TestDirectRestartNeedsAnAnsweredHelloAfterNativeRecovery(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	x.b.mu.Lock()
	x.b.peers = map[string]*directPeer{}
	x.b.mu.Unlock()
	x.bd.reconnect(x.clock.Now().Add(17500 * time.Millisecond))
	x.clock.advance(15 * time.Second)
	if err := x.a.Tick(t.Context()); err == nil {
		t.Fatal("restart unexpectedly answered keepalive")
	}
	if x.a.Snapshot(x.f.bob.agent).State != DirectActive {
		t.Fatal("first miss ended session")
	}
	x.clock.advance(3 * time.Second)
	if _, err := x.ad.Ping(t.Context(), x.a.peers[x.f.bob.agent].channel, DirectProbeTimeout); !errors.Is(err, adnlpath.ErrTimeout) {
		t.Fatal("native recovery alone admitted peer", err)
	}
	x.clock.advance(12 * time.Second)
	if err := x.a.Tick(t.Context()); err != nil {
		t.Fatal("reset plus fresh hello failed", err)
	}
	if x.ad.resets != 1 || x.ad.queries != 2 || x.a.Snapshot(x.f.bob.agent).State != DirectActive || x.b.Snapshot(x.f.alice.agent).State != DirectActive {
		t.Fatal("restart did not re-establish mutual hello", x.ad.resets, x.ad.queries)
	}
	if _, err := x.ad.Ping(t.Context(), x.a.peers[x.f.bob.agent].channel, DirectProbeTimeout); err != nil {
		t.Fatal("fresh hello did not restore keepalive", err)
	}
}

func TestDirectControlReconnectStartsUnadmitted(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	config := x.a.c
	if err := x.a.Close(); err != nil {
		t.Fatal(err)
	}
	if x.ad.admits(x.bd.local) {
		t.Fatal("control disconnect kept channel admission")
	}
	if _, err := x.bd.Ping(t.Context(), x.b.peers[x.f.alice.agent].channel, DirectProbeTimeout); !errors.Is(err, adnlpath.ErrTimeout) {
		t.Fatal("reconnecting driver answered before a new hello", err)
	}
	a, err := newDirect(t.Context(), config, false)
	if err != nil {
		t.Fatal(err)
	}
	defer a.Close()
	x.a = a
	x.bd.remote = a
	if a.Snapshot(x.f.bob.agent).State != DirectRelay {
		t.Fatal("control reconnect retained session")
	}
	x.connect(t)
	if x.ad.queries != 2 {
		t.Fatal("control reconnect skipped fresh hello")
	}
}

func TestDirectResponderWaitsForTheInitiatorsFreshHello(t *testing.T) {
	x := newDirectFixture(t)
	x.connect(t)
	x.bd.pingError = adnlpath.ErrTimeout
	for i := 0; i < 2; i++ {
		x.clock.advance(DirectKeepalive)
		if err := x.b.Tick(t.Context()); err == nil {
			t.Fatal("missed ping hidden")
		}
	}
	if x.bd.resets != 0 || x.b.Snapshot(x.f.alice.agent).State != DirectActive {
		t.Fatal("responder raced the initiating reconnect")
	}
}

func TestDirectInboundAdmissionWaitsForAnswerSuccess(t *testing.T) {
	t.Run("closed-before-deadline", func(t *testing.T) { testInboundAnswerRefusal(t, false) })
	t.Run("deadline", func(t *testing.T) { testInboundAnswerRefusal(t, true) })
}

func testInboundAnswerRefusal(t *testing.T, expire bool) {
	t.Helper()
	x := newDirectFixture(t)
	if err := x.b.Close(); err != nil {
		t.Fatal(err)
	}
	x.bd.events = make(chan adnlpath.Incoming, 1)
	x.bd.discarded = make(chan uint32, 1)
	entered, release := make(chan struct{}), make(chan struct{})
	defer close(release)
	x.bd.beforeAnswer = func(ctx context.Context) {
		close(entered)
		if !expire {
			return
		}
		select {
		case <-release:
		case <-ctx.Done():
		}
	}
	x.bd.answerError = adnlpath.ErrClosed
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
	nonce := [32]byte{1}
	hello, err := agenttransport.SignHello(agenttransport.Hello{Role: agenttransport.HelloInitiator, Delegation: grant, LocalADNL: [32]byte(x.ad.local), PeerADNL: [32]byte(x.bd.local), InitiatorNonce: nonce, IssuedAt: start}, x.f.alice.transport)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := hello.Encode()
	if err != nil {
		t.Fatal(err)
	}
	x.bd.events <- adnlpath.Incoming{ID: 1, Channel: adnlpath.Channel{9}, Transport: "adnl", Binding: adnlpath.Binding{Local: x.bd.local, Peer: x.ad.local}, Body: raw}
	select {
	case <-entered:
	case <-time.After(2 * time.Second):
		t.Fatal("hello not answered")
	}
	if b.Snapshot(x.f.alice.agent).State == DirectActive || b.receivable(x.f.alice.agent) || x.bd.admits(x.ad.local) {
		t.Fatal("admitted before answering hello")
	}
	if expire {
		x.clock.advance(DirectProbeTimeout)
	}
	select {
	case <-x.bd.discarded:
	case <-time.After(2 * time.Second):
		t.Fatal("failed answer did not discard")
	}
	deadline := time.Now().Add(2 * time.Second)
	for b.Snapshot(x.f.alice.agent).State == DirectProbing && time.Now().Before(deadline) {
		runtime.Gosched()
	}
	if b.Snapshot(x.f.alice.agent).State == DirectActive || b.receivable(x.f.alice.agent) || x.bd.admits(x.ad.local) {
		t.Fatal("failed answer retained admission")
	}
}

func TestDirectSidecarTestPolicyIsBoundToExplicitApprovedNetwork(t *testing.T) {
	x := newDirectFixture(t)
	info, err := x.ad.Info(t.Context())
	if err != nil {
		t.Fatal(err)
	}
	info.AddressPolicy = "test"
	n := x.f.verifier.NetworkIdentity()
	if directSidecarPolicy(info, n, agenttransport.HintPolicy{}) {
		t.Fatal("test policy without owner flag")
	}
	if !directSidecarPolicy(info, n, agenttransport.HintPolicy{AllowPrivateIPv4: true}) {
		t.Fatal("approved explicit test policy refused")
	}
	prod := n
	prod[0] = "tos:global-id:1"
	if directSidecarPolicy(info, prod, agenttransport.HintPolicy{AllowPrivateIPv4: true}) {
		t.Fatal("production accepted test sidecar")
	}
	unknown := n
	unknown[1] = "unknown"
	if directSidecarPolicy(info, unknown, agenttransport.HintPolicy{AllowPrivateIPv4: true}) {
		t.Fatal("unapproved genesis accepted test sidecar")
	}
}
