package servicebridge

import (
	"context"
	"errors"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"math/big"
	"net/http"
	"net/http/httptest"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"connectrpc.com/connect"
	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/gen/tos/service/v1/tosservicev1connect"
	"github.com/tosnetwork/ai/protocol/pkg/agentcarrier"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/buyersdk"
	"github.com/tosnetwork/ai/protocol/pkg/nativeclient"
)

// cardDiscovery is an in-process gateway discovery service that answers
// every Quote request with one package and one provider key card.
type cardDiscovery struct {
	tosservicev1connect.UnimplementedCapabilityDiscoveryServiceHandler

	mu   sync.Mutex
	pkg  *nativev1.QuoteProposalPackageV1
	card []byte
}

func (c *cardDiscovery) RequestQuoteProposal(
	_ context.Context,
	_ *connect.Request[nativev1.RequestQuoteProposalRequest],
) (*connect.Response[nativev1.RequestQuoteProposalResponse], error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	return connect.NewResponse(&nativev1.RequestQuoteProposalResponse{
		Package: c.pkg, ProviderKeyCardPacketJson: c.card,
	}), nil
}

func newCardGateway(t *testing.T, pkg *nativev1.QuoteProposalPackageV1, card []byte) *nativeclient.Client {
	t.Helper()
	mux := http.NewServeMux()
	path, handler := tosservicev1connect.NewCapabilityDiscoveryServiceHandler(&cardDiscovery{pkg: pkg, card: card})
	mux.Handle(path, handler)
	server := httptest.NewServer(mux)
	t.Cleanup(server.Close)
	client, err := nativeclient.New(nativeclient.Config{BaseURL: server.URL, BearerToken: "test-token", Insecure: true})
	if err != nil {
		t.Fatalf("native client: %v", err)
	}
	t.Cleanup(func() { _ = client.Close() })
	return client
}

// relayQuotePackage is a package for the relay tests' Capability whose
// proposal names provider. GatewayQuotes does not validate packages; the
// buyer does, after the Quote.
func relayQuotePackage(provider string) *nativev1.QuoteProposalPackageV1 {
	return &nativev1.QuoteProposalPackageV1{Proposal: &nativev1.QuoteProposalV1{
		CapabilityId: relayCapability, CapabilityVersion: "1.0.0", ProviderAgentId: provider,
	}}
}

func relayQuoteRequest() *nativev1.RequestQuoteProposalRequest {
	return &nativev1.RequestQuoteProposalRequest{CapabilityId: relayCapability, CapabilityVersion: "1.0.0"}
}

// A first purchase quoted by a gateway reaches a provider that receives only
// through a relay: the card served next to the Quote is verified, learned,
// and the task is sealed to it.
func TestAVerifiedQuoteCarriedCardIsLearnedAndUsedForSealing(t *testing.T) {
	net := newRailNet(t, 2)
	buyer := newRelayTestNode(t, net, testBuyer)
	seller := newRelayTestNode(t, net, testSeller)
	routes := RoutedTransport{Relay: buyer.carrier}
	if routes.Route(testSeller) != RouteNone {
		t.Fatal("the buyer could already reach the provider; the test exercises nothing")
	}
	var reports []string
	source := GatewayQuotes{
		Client: newCardGateway(t, relayQuotePackage(testSeller), seller.card()), CallerID: "buyer-test",
		Cards: buyer.cards, Report: func(stage string, err error) { reports = append(reports, stage+": "+err.Error()) },
	}
	pkg, err := source.Quote(context.Background(), relayQuoteRequest())
	if err != nil || pkg.GetProposal().GetProviderAgentId() != testSeller {
		t.Fatalf("Quote: %v", err)
	}
	if len(reports) != 0 {
		t.Fatalf("the verified card was reported as discarded: %v", reports)
	}
	if routes.Route(testSeller) != RouteRelay {
		t.Fatal("the verified Quote-carried card was not learned")
	}
	if _, err = buyer.courier.Deliver(context.Background(), relayEnvelopeTo(testSeller), markedBody(10)); err != nil {
		t.Fatalf("the task could not be sealed to the learned card: %v", err)
	}
	seller.poll()
	if len(seller.pending()) != 1 {
		t.Fatal("the provider did not receive the task sealed to its Quote-carried card")
	}
}

// The red control of the verification: every card here has the shape of a
// key card, and only its verification against finalized state (the signing
// controller, the validity window, the Capability's finalized owner) keeps
// it out. Learning a card without that verification fails this test.
func TestAQuoteCarriedCardThatDoesNotVerifyIsIgnored(t *testing.T) {
	cases := map[string]func(t *testing.T, clock *relayClock, agents *switchableAgents, net *railNet) (string, []byte){
		"a card of another Agent than the proposal's provider": func(t *testing.T, clock *relayClock,
			agents *switchableAgents, net *railNet) (string, []byte) {
			return testSeller, newRelayTestNode(t, net, relayThird).card()
		},
		"a card of an Agent that is not the Capability's finalized owner": func(t *testing.T, clock *relayClock,
			agents *switchableAgents, net *railNet) (string, []byte) {
			// The proposal and the card agree; finalized state names
			// another owner.
			return relayThird, newRelayTestNode(t, net, relayThird).card()
		},
		"a stale card": func(t *testing.T, clock *relayClock, agents *switchableAgents, net *railNet) (string, []byte) {
			card := newRelayTestNode(t, net, testSeller).card()
			clock.Advance(agentcarrier.KeyLifetime + time.Hour)
			return testSeller, card
		},
		"a card whose signing controller left the Agent's finalized policy": func(t *testing.T, clock *relayClock,
			agents *switchableAgents, net *railNet) (string, []byte) {
			card := newRelayTestNode(t, net, testSeller).card()
			agents.revoke(testSeller)
			return testSeller, card
		},
		"a malformed card": func(*testing.T, *relayClock, *switchableAgents, *railNet) (string, []byte) {
			return testSeller, []byte(`{"not":"a packet"}`)
		},
		"an oversized card": func(*testing.T, *relayClock, *switchableAgents, *railNet) (string, []byte) {
			return testSeller, []byte(strings.Repeat(" ", maxCardJSON+1))
		},
	}
	for name, build := range cases {
		t.Run(name, func(t *testing.T) {
			net := newRailNet(t, 2)
			clock := net.clock
			agents := net.agents
			buyer := newRelayTestNode(t, net, testBuyer)
			provider, card := build(t, clock, agents, net)
			var reports []string
			source := GatewayQuotes{
				Client: newCardGateway(t, relayQuotePackage(provider), card), CallerID: "buyer-test",
				Cards: buyer.cards, Report: func(stage string, err error) {
					reports = append(reports, stage+": "+err.Error())
				},
			}
			pkg, err := source.Quote(context.Background(), relayQuoteRequest())
			if err != nil || pkg == nil {
				t.Fatalf("a discarded card invalidated the Quote: %v", err)
			}
			for _, agent := range []string{testSeller, relayThird} {
				if buyer.cards.Has(agent) {
					t.Fatalf("the card was learned for %s", agent)
				}
			}
			if len(reports) != 1 || !strings.HasPrefix(reports[0], "buyer.quote_card: ") {
				t.Fatalf("the discarded card was not reported once: %v", reports)
			}
		})
	}
}

// Without a card the buyer could seal to, a gateway-quoted purchase from a
// provider that is neither a direct peer nor reachable through a Messenger
// is refused before anything is prepared or paid.
func TestABuyerWithoutARouteToTheProviderRefusesToPay(t *testing.T) {
	f, offer, _ := publishedOffer(t)
	world := f.world()
	now := func() time.Time { return time.Unix(loadWorld(f.worldPath).Clock, 0) }
	// The gateway serves the real package with a card that does not verify.
	pkg, err := offerQuotes(f, offer).Quote(context.Background(), offerRequest(offer))
	if err != nil {
		t.Fatal(err)
	}
	relayNode := newRelayTestNode(t, newRailNet(t, 2), testBuyer)
	var reports []string
	manifests := &MemoryManifests{}
	quotes := &PackageQuotes{manifests: manifests, next: GatewayQuotes{
		Client: newCardGateway(t, pkg, []byte(`{"not":"a packet"}`)), CallerID: "buyer-test",
		Cards: relayNode.cards, Report: func(stage string, err error) { reports = append(reports, stage) },
	}}
	if err = ensurePrivateDirectory(filepath.Join(f.root, "calls")); err != nil {
		t.Fatal(err)
	}
	journal, err := buyersdk.OpenServiceActorJournal(filepath.Join(f.root, "calls"), now())
	if err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	sdk, err := buyersdk.NewServiceActorBuyer(buyersdk.ServiceActorBuyerConfig{
		Reader: offerSessions{path: f.worldPath}, Manifests: manifests, Network: world.network(),
		ActorCodeHash: fakeCodeHashActor, BuyerWallet: testWallet, Sender: sender, Journal: journal,
		Limits: buyersdk.ServiceActorLimits{
			Window: time.Hour, MaxCalls: 4, MaxPerCallNanoTOS: big.NewInt(2_000_000_000),
			MaxWindowNanoTOS: big.NewInt(10_000_000_000),
		},
		Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The relays are the only route: no direct peer, no Messenger.
	courier, err := OpenCourier(filepath.Join(f.root, "outbox"), testSigner(t, testBuyer),
		RoutedTransport{Relay: relayNode.carrier})
	if err != nil {
		t.Fatal(err)
	}
	disclosed := 0
	buyer, err := NewBuyer(BuyerConfig{
		AgentID: testBuyer, Wallet: testWallet, Network: world.network(), Buyer: sdk, Quotes: quotes,
		Policy: SpendingPolicy{
			MaxCommittedPerPurchase: big.NewInt(2_000_000_000), MaxCommittedInWindow: big.NewInt(10_000_000_000),
			Window: time.Hour, MaxOpenPurchases: 4, RefundReserve: big.NewInt(300_000_000),
			AllowedProviders: map[string]bool{offer.ProviderAgentID: true},
		},
		Disclose: func(Costs) { disclosed++ },
		Courier:  courier, Lifecycle: idleLifecycle{}, Directory: filepath.Join(f.root, "purchases"), Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	_, err = buyer.Buy(context.Background(), offer.CapabilityID, offer.Version, []byte("a source archive"))
	if !errors.Is(err, ErrProviderUnreachable) {
		t.Fatalf("a purchase with no route to the provider was not refused for it: %v", err)
	}
	if len(reports) != 1 {
		t.Fatalf("the discarded card was not reported: %v", reports)
	}
	if len(sender.calls) != 0 || disclosed != 0 {
		t.Fatalf("the refused purchase went on: %d calls, %d disclosures", len(sender.calls), disclosed)
	}
	records, err := buyer.Purchases()
	if err != nil || len(records) != 0 {
		t.Fatalf("the refused purchase left records: %d, %v", len(records), err)
	}
	if calls, listErr := journal.Records(); listErr != nil || len(calls) != 0 {
		t.Fatalf("the refused purchase was prepared: %d calls, %v", len(calls), listErr)
	}
}

type lateRefusingRelay struct{ agentcarrier.Relay }

func (lateRefusingRelay) Describe(context.Context) (agentpacketrelay.V2Description, error) {
	return agentpacketrelay.V2Description{}, errors.New("description refused after confirmation")
}

func TestBuyerRechecksDescribeAtPayment(t *testing.T) {
	t.Run("confirmation expires cache", func(t *testing.T) { testBuyerRechecksBeforePayment(t, 61*time.Second, true, false) })
	t.Run("confirmation leaves warm cache", func(t *testing.T) { testBuyerRechecksBeforePayment(t, time.Second, true, false) })
	t.Run("healthy", func(t *testing.T) { testBuyerRechecksBeforePayment(t, 61*time.Second, false, false) })
}

func TestBuyerCrashDuringRouteResolutionKeepsCallPrepared(t *testing.T) {
	testBuyerRechecksBeforePayment(t, 61*time.Second, false, true)
}

type observingCardResolver struct {
	next    agentpacket.AgentResolver
	observe func()
}

func (r observingCardResolver) ResolveAgent(id string) (*nativev1.AgentStateV1, bool, error) {
	r.observe()
	return r.next.ResolveAgent(id)
}

func testBuyerRechecksBeforePayment(t *testing.T, delay time.Duration, reject, crash bool) {
	f, offer, _ := publishedOffer(t)
	world := f.world()
	now := func() time.Time { return time.Unix(loadWorld(f.worldPath).Clock, 0) }
	network := newRailNet(t, 2)
	seller := newRelayTestNode(t, network, offer.ProviderAgentID)
	config := railCarrierConfig(t, network, privateTempDir(t), testBuyer)
	var observe func()
	config.CardResolver = observingCardResolver{config.CardResolver, func() {
		if observe != nil {
			observe()
		}
	}}
	var down atomic.Bool
	config.Relay = func(url string) (agentcarrier.Relay, error) {
		relay, err := network.dialRecorded(url)
		if err != nil {
			return nil, err
		}
		if down.Load() {
			return lateRefusingRelay{relay}, nil
		}
		return relay, nil
	}
	carrier, err := OpenRailCarrier(t.Context(), config)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = carrier.Close() })
	carrier.Cards.AllowLoopbackRelays(true)
	if learnErr := carrier.Cards.Learn(t.Context(), seller.card(), offer.ProviderAgentID, ""); learnErr != nil {
		t.Fatal(learnErr)
	}
	manifests := &MemoryManifests{}
	quotes := &PackageQuotes{manifests: manifests}
	quotes.UseSource(offerQuotes(f, offer))
	if err = ensurePrivateDirectory(filepath.Join(f.root, "calls")); err != nil {
		t.Fatal(err)
	}
	journal, err := buyersdk.OpenServiceActorJournal(filepath.Join(f.root, "calls"), now())
	if err != nil {
		t.Fatal(err)
	}
	sender := &recordingSender{}
	sdk, err := buyersdk.NewServiceActorBuyer(buyersdk.ServiceActorBuyerConfig{
		Reader: offerSessions{path: f.worldPath}, Manifests: manifests, Network: world.network(),
		ActorCodeHash: fakeCodeHashActor, BuyerWallet: testWallet, Sender: sender, Journal: journal,
		Limits: buyersdk.ServiceActorLimits{
			Window: time.Hour, MaxCalls: 4, MaxPerCallNanoTOS: big.NewInt(2_000_000_000),
			MaxWindowNanoTOS: big.NewInt(10_000_000_000),
		},
		Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	// The relays are the only route: no direct peer, no Messenger.
	courier, err := OpenCourier(filepath.Join(f.root, "outbox"), testSigner(t, testBuyer),
		RoutedTransport{Relay: carrier})
	if err != nil {
		t.Fatal(err)
	}
	confirmed := 0
	routeReads := 0
	var phases []buyersdk.CallPhase
	crashMarker := new(int)
	observe = func() {
		if confirmed == 0 {
			return
		}
		records, readErr := journal.Records()
		if readErr != nil || len(records) != 1 {
			t.Fatalf("reading the call during route resolution: %+v, %v", records, readErr)
		}
		routeReads++
		phases = append(phases, records[0].Phase)
		if crash {
			panic(crashMarker)
		}
	}

	buyer, err := NewBuyer(BuyerConfig{
		AgentID: testBuyer, Wallet: testWallet, Network: world.network(), Buyer: sdk, Quotes: quotes,
		Policy: SpendingPolicy{
			MaxCommittedPerPurchase: big.NewInt(2_000_000_000), MaxCommittedInWindow: big.NewInt(10_000_000_000),
			Window: time.Hour, MaxOpenPurchases: 4, RefundReserve: big.NewInt(300_000_000),
			ConfirmAbove:     big.NewInt(1),
			AllowedProviders: map[string]bool{offer.ProviderAgentID: true},
		},
		Confirm: func(context.Context, Costs) error {
			confirmed++
			f.change(func(w *fakeWorld) { w.Clock += int64(delay / time.Second) })
			network.clock.Advance(delay)
			down.Store(reject)
			return nil
		},
		Courier: courier, Lifecycle: idleLifecycle{}, Directory: filepath.Join(f.root, "purchases"), Now: now,
	})
	if err != nil {
		t.Fatal(err)
	}
	if crash {
		func() {
			defer func() {
				if got := recover(); got != crashMarker {
					t.Fatalf("expected a crash during route resolution, got %v", got)
				}
			}()
			_, _ = buyer.Buy(t.Context(), offer.CapabilityID, offer.Version, []byte("a source archive"))
		}()
		reopened, openErr := buyersdk.OpenServiceActorJournal(filepath.Join(f.root, "calls"), now())
		if openErr != nil {
			t.Fatal(openErr)
		}
		records, readErr := reopened.Records()
		if readErr != nil || len(records) != 1 || records[0].Phase != buyersdk.PhasePrepared || len(sender.calls) != 0 {
			t.Fatalf("crash left an unsubmitted call outside Prepared: %+v, sends=%d, err=%v", records, len(sender.calls), readErr)
		}
		return
	}
	record, err := buyer.Buy(t.Context(), offer.CapabilityID, offer.Version, []byte("a source archive"))
	if routeReads == 0 {
		t.Fatal("no route reads observed after confirmation")
	}
	for _, phase := range phases {
		if phase != buyersdk.PhasePrepared {
			t.Errorf("route resolution ran in phase %s, want prepared", phase)
		}
	}

	if confirmed != 1 {
		t.Fatalf("early route did not reach confirmation: %d, %v", confirmed, err)
	}
	if !reject {
		if err != nil || len(sender.calls) != 1 {
			t.Fatalf("healthy purchase did not reach the sender once: %d, %v", len(sender.calls), err)
		}
		return
	}
	if !errors.Is(err, ErrProviderUnreachable) || len(sender.calls) != 0 {
		t.Fatalf("payment reached sender after relays refused Describe: %d calls, %v", len(sender.calls), err)
	}
	if record.Phase != PurchaseNotCalled {
		t.Fatalf("refused purchase phase = %s", record.Phase)
	}
	call, err := journal.Read(record.RequestHash)
	if err != nil || call.Phase != buyersdk.PhasePrepared {
		t.Fatalf("refused call phase = %s, %v", call.Phase, err)
	}
}
