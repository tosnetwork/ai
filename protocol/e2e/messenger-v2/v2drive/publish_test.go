package main

import (
	"context"
	"crypto/ed25519"
	"io"
	"math"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"sync"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

type publishRelay struct {
	mu       sync.Mutex
	policies []agentpacketrelay.MailboxPolicy
	hints    []agenttransport.HintRecord
}

func (p *publishRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	p.mu.Lock()
	defer p.mu.Unlock()
	switch {
	case r.Method == http.MethodPut && len(r.URL.Path) > len("/v2/hints/") && r.URL.Path[:len("/v2/hints/")] == "/v2/hints/":
		record, err := agenttransport.DecodeHintRecord(body)
		if err != nil || r.Header.Get("TOS-Relay-Credential") != "" {
			w.WriteHeader(400)
			return
		}
		p.hints = append(p.hints, record)
	default:
		policy, err := agentpacketrelay.DecodeMailboxPolicy(body)
		raw, cerr := agenttransport.DecodeCredentialHeader(r.Header.Get("TOS-Relay-Credential"))
		if err != nil || cerr != nil || r.Header.Get("TOS-Relay-Proof") == "" {
			w.WriteHeader(400)
			return
		}
		if _, err := agenttransport.DecodeCredential(raw); err != nil {
			w.WriteHeader(400)
			return
		}
		p.policies = append(p.policies, policy)
	}
	w.WriteHeader(204)
}

func publishFixture(t *testing.T, kind string, issued uint64) (*publishRelay, []probeEvent) {
	t.Helper()
	_, delegationPath, seedPath := writeOwnerFiles(t, "publisher")
	delegation, err := os.ReadFile(delegationPath)
	if err != nil {
		t.Fatal(err)
	}
	seed, err := os.ReadFile(seedPath)
	if err != nil {
		t.Fatal(err)
	}
	d, err := agenttransport.DecodeDelegation(delegation)
	if err != nil {
		t.Fatal(err)
	}
	relay := &publishRelay{}
	server := httptest.NewTLSServer(relay)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	var events []probeEvent
	cfg := publishConfig{kind: kind, relays: []*url.URL{base}, agent: d.AgentID(), timeout: 5 * time.Second, issuedAt: issued, hintLifetime: 60,
		delegation: delegation, transport: ed25519.NewKeyFromSeed(seed), now: time.Now,
		emit: func(e probeEvent) error { events = append(events, e); return nil }}
	if err := runPublish(context.Background(), cfg, server.Client()); err != nil {
		t.Fatal(err)
	}
	return relay, events
}

func TestPublishPolicyCarriesTheChosenIssuedAtUnderAnOwnerCredential(t *testing.T) {
	issued := uint64(time.Now().Unix() + 301)
	relay, events := publishFixture(t, "policy", issued)
	if len(relay.policies) != 1 || relay.policies[0].IssuedAt != issued || events[0].Status != 204 || events[0].IssuedAt != issued {
		t.Fatalf("%+v %+v", relay.policies, events)
	}
}

func TestPublishHintIsSignedWithTheChosenIssuedAt(t *testing.T) {
	relay, events := publishFixture(t, "hint", math.MaxUint64-1)
	if len(relay.hints) != 1 || events[0].Status != 204 {
		t.Fatalf("%+v", events)
	}
	h := relay.hints[0].Hint
	if h.IssuedAt != math.MaxUint64-1 || h.ExpiresAt != math.MaxUint64 {
		t.Fatal(h.IssuedAt, h.ExpiresAt)
	}
	preimage, err := (agenttransport.Hint{Delegation: h.Delegation, IssuedAt: h.IssuedAt, ExpiresAt: h.ExpiresAt, Relays: h.Relays}).Encode()
	if err != nil || len(preimage) == 0 {
		t.Fatal(err)
	}
}

func TestIssuedAtChoicesAreBounded(t *testing.T) {
	now := time.Unix(1_800_000_000, 0)
	if v, _ := issuedAt(now, 300, false, "policy"); v != 1_800_000_300 {
		t.Fatal(v)
	}
	if v, _ := issuedAt(now, 0, true, "policy"); v != math.MaxUint64 {
		t.Fatal(v)
	}
	if _, err := issuedAt(now, 86401, false, "policy"); err == nil {
		t.Fatal("accepted an offset beyond one day")
	}
}
