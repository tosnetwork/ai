package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/sha256"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"io"
	"net"
	"net/http"
	"net/http/httptest"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tosnetwork/tosutils-go/tvm/cell"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// fakeRelay admits a fixed number of stranger deposits per mailbox and then
// answers the relay's structured 507; acknowledgements always succeed.
type fakeRelay struct {
	mu       sync.Mutex
	limit    int
	admitted map[string]int
	sources  map[string]bool
	agents   map[string]bool
	bodies   [][]byte
}

func (f *fakeRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	body, _ := io.ReadAll(r.Body)
	host, _, _ := net.SplitHostPort(r.RemoteAddr)
	parts := strings.Split(strings.TrimPrefix(r.URL.Path, "/v2/mailboxes/"), "/")
	f.mu.Lock()
	defer f.mu.Unlock()
	f.sources[host] = true
	f.agents[parts[0]] = true
	f.bodies = append(f.bodies, body)
	if r.Method == http.MethodPost && strings.HasSuffix(r.URL.Path, "/ack") {
		w.WriteHeader(http.StatusNoContent)
		return
	}
	if r.Header.Get("Content-Type") != "application/octet-stream" || r.Header.Get("TOS-Relay-Credential") != "" {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	header, err := agentpacketseal.ParseEnvelope(body)
	if err != nil || header.RecipientAgentID != parts[0] {
		w.WriteHeader(http.StatusBadRequest)
		return
	}
	if f.admitted[parts[0]] >= f.limit {
		w.WriteHeader(http.StatusInsufficientStorage)
		_, _ = w.Write([]byte(`{"error":"mailbox_full","lane":"stranger"}`))
		return
	}
	f.admitted[parts[0]]++
	w.WriteHeader(http.StatusCreated)
}

func newFake(t *testing.T, limit int) (*fakeRelay, floodConfig) {
	t.Helper()
	f := &fakeRelay{limit: limit, admitted: map[string]int{}, sources: map[string]bool{}, agents: map[string]bool{}}
	server := httptest.NewTLSServer(f)
	t.Cleanup(server.Close)
	base, err := url.Parse(server.URL)
	if err != nil {
		t.Fatal(err)
	}
	pool := server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs
	cfg := floodConfig{relay: base, ttl: time.Hour, timeout: 5 * time.Second, now: time.Now,
		client: func(source netip.Addr) *http.Client {
			return tlsClient(pool, source, 5*time.Second)
		}}
	return f, cfg
}

func testAgent() string {
	return agentpacketseal.AgentID(sha256.Sum256([]byte("v2drive-test-recipient")))
}

func TestMailboxFloodUsesSixtyFourSourcesAndCountsStrangerRefusals(t *testing.T) {
	f, cfg := newFake(t, 32)
	cfg.mode, cfg.agent, cfg.count = "mailbox", testAgent(), 1
	result, err := runFlood(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if result.Requests != 64 || result.Status["201"] != 32 || result.Status["507"] != 32 || result.FirstRefusal != 32 || result.RefusalLanes["stranger"] != 32 {
		t.Fatalf("%+v", result)
	}
	if len(f.sources) != 64 || f.sources["127.0.0.1"] {
		t.Fatal("flood must use 64 distinct non-contact loopback sources", len(f.sources))
	}
}

func TestGlobalFloodSpreadsOverDistinctAgentsAndSources(t *testing.T) {
	f, cfg := newFake(t, 1)
	cfg.mode, cfg.count = "global", 300
	result, err := runFlood(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if result.Requests != 300 || result.Status["201"] != 300 || len(f.agents) != 300 || len(f.sources) != 300 {
		t.Fatalf("%+v agents=%d sources=%d", result, len(f.agents), len(f.sources))
	}
}

func TestTombstoneRotatesOverTheRequestedSources(t *testing.T) {
	f, cfg := newFake(t, 1000)
	cfg.mode, cfg.agent, cfg.count, cfg.sources = "tombstone", testAgent(), 128, 64
	result, err := runFlood(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if result.Sources != 64 || result.Status["201"] != 128 || len(f.sources) != 64 {
		t.Fatalf("%+v sources=%d", result, len(f.sources))
	}
	cfg.sources = maxTombstones + 1
	if _, err := runFlood(context.Background(), cfg); err == nil {
		t.Fatal("accepted an unbounded rotation")
	}
}

func TestTombstoneCyclesAcknowledgeEachAdmittedDeposit(t *testing.T) {
	_, cfg := newFake(t, 3)
	cfg.mode, cfg.agent, cfg.count = "tombstone", testAgent(), 5
	result, err := runFlood(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	if result.Status["201"] != 3 || result.Status["507"] != 2 || result.AckStatus["204"] != 3 {
		t.Fatalf("%+v", result)
	}
}

func TestSummaryCarriesNoSecretOrEnvelopeBytes(t *testing.T) {
	f, cfg := newFake(t, 2)
	cfg.mode, cfg.agent, cfg.count = "tombstone", testAgent(), 2
	result, err := runFlood(context.Background(), cfg)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := json.Marshal(result)
	if err != nil {
		t.Fatal(err)
	}
	for _, body := range f.bodies {
		for _, form := range []string{hex.EncodeToString(body), base64.StdEncoding.EncodeToString(body)} {
			if len(body) > 0 && bytes.Contains(encoded, []byte(form)) {
				t.Fatal("summary leaked request bytes")
			}
		}
	}
}

func TestFloodRefusesUnboundedOrNonLoopbackRuns(t *testing.T) {
	for _, value := range []string{"http://127.0.0.1:8097", "https://192.0.2.1:8097", "https://localhost:8097", "https://127.0.0.1", "https://127.0.0.1:8097/v2", "https://u:p@127.0.0.1:8097", "https://[::1]:8097"} {
		if _, err := loopbackRelay(value); err == nil {
			t.Fatal("accepted", value)
		}
	}
	if _, err := loopbackRelay("https://127.0.0.1:8097"); err != nil {
		t.Fatal(err)
	}
	_, cfg := newFake(t, 1)
	for _, bad := range []floodConfig{
		{mode: "mailbox", agent: testAgent(), count: 65},
		{mode: "global", count: maxGlobalAgents + 1},
		{mode: "global", agent: testAgent(), count: 1},
		{mode: "tombstone", agent: "not-an-agent", count: 1},
		{mode: "other", agent: testAgent(), count: 1},
	} {
		bad.relay, bad.ttl, bad.timeout, bad.now, bad.client = cfg.relay, cfg.ttl, cfg.timeout, cfg.now, cfg.client
		if _, err := runFlood(context.Background(), bad); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
}

func TestCellHashMatchesTheCellRepresentationHash(t *testing.T) {
	c := cell.BeginCell().MustStoreUInt(0xfeed, 16).EndCell()
	var out bytes.Buffer
	if err := cellHash(strings.NewReader(base64.StdEncoding.EncodeToString(c.ToBOC())+"\n"), &out); err != nil {
		t.Fatal(err)
	}
	if strings.TrimSpace(out.String()) != "tvm-cell-sha256:"+hex.EncodeToString(c.Hash()) {
		t.Fatal(out.String())
	}
	if err := cellHash(strings.NewReader("not base64"), &out); err == nil {
		t.Fatal("accepted junk")
	}
}

func TestLocateRequiresEveryPin(t *testing.T) {
	var out bytes.Buffer
	if err := run([]string{"locate", "-agent", testAgent()}, nil, &out); err == nil {
		t.Fatal("located without pins")
	}
	args := []string{"locate", "-code-boc", "/nonexistent", "-code-hash", "x", "-network-id", "tos:global-id:3",
		"-genesis-root", strings.Repeat("A", 64), "-genesis-file", strings.Repeat("0", 64), "-agent", testAgent()}
	if err := run(args, nil, &out); err == nil || !strings.Contains(err.Error(), "lowercase") {
		t.Fatal("accepted non-canonical genesis hash", err)
	}
}

// proofRelay answers like the V2 relay for the closed-mailbox and replay
// checks: no credential 401, a reused proof 403, a proof for another relay 403.
type proofRelay struct {
	mu     sync.Mutex
	seen   map[string]bool
	owner  string
	values []string
}

func (p *proofRelay) ServeHTTP(w http.ResponseWriter, r *http.Request) {
	p.mu.Lock()
	defer p.mu.Unlock()
	credential, proof := r.Header.Get("TOS-Relay-Credential"), r.Header.Get("TOS-Relay-Proof")
	p.values = append(p.values, credential, proof)
	fail := func(status int, code string) {
		w.WriteHeader(status)
		_, _ = w.Write([]byte(`{"schema":"x","code":"` + code + `"}`))
	}
	if credential == "" {
		fail(401, "credential_required")
		return
	}
	raw, err := agenttransport.DecodeCredentialHeader(credential)
	if err != nil {
		fail(400, "bad_request")
		return
	}
	c, err := agenttransport.DecodeCredential(raw)
	if err != nil {
		fail(400, "bad_request")
		return
	}
	d, err := c.Delegation()
	if err != nil || d.AgentID() != p.owner {
		fail(403, "forbidden")
		return
	}
	if p.seen[proof] {
		fail(403, "proof_replayed")
		return
	}
	p.seen[proof] = true
	w.WriteHeader(200)
}

func writeOwnerFiles(t *testing.T, agentSeed string) (string, string, string) {
	t.Helper()
	return writeOwnerFilesLimit(t, agentSeed, 21600)
}

// writeOwnerFilesLimit is writeOwnerFiles for a delegation whose
// max_credential_seconds is limit.
func writeOwnerFilesLimit(t *testing.T, agentSeed string, limit uint32) (string, string, string) {
	t.Helper()
	dir := t.TempDir()
	seed := sha256.Sum256([]byte(agentSeed))
	key := ed25519.NewKeyFromSeed(seed[:])
	var d agenttransport.Delegation
	d.AgentDigest = sha256.Sum256([]byte("agent-" + agentSeed))
	copy(d.TransportKey[:], key.Public().(ed25519.PublicKey))
	d.AuthorizationEpoch, d.Purposes = 1, 3
	d.NotBefore, d.NotAfter, d.MaxCredentialSeconds = uint64(time.Now().Unix())-60, uint64(time.Now().Unix())+86400, limit
	raw, err := d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	delegation, seedPath := filepath.Join(dir, "delegation"), filepath.Join(dir, "seed")
	if err := os.WriteFile(delegation, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(seedPath, seed[:], 0o600); err != nil {
		t.Fatal(err)
	}
	return d.AgentID(), delegation, seedPath
}

// A delegation whose max_credential_seconds is below the probe's and the
// publisher's wanted spans still yields credentials: the span is capped at
// the limit, and a proof dated past it renews the credential.
func TestCredentialSpanIsCappedAtTheDelegationLimitAndRenewed(t *testing.T) {
	agent, delegation, seed := writeOwnerFilesLimit(t, "short", 600)
	now := time.Now()
	o, err := loadOwner(agent, delegation, seed, now)
	if err != nil {
		t.Fatal("a 600 s delegation refused the probe credential:", err)
	}
	if o.span != 600 || o.until != uint64(now.Unix())-credentialBackdate+600 {
		t.Fatal("span not capped at the delegation limit", o.span, o.until)
	}
	relay, _ := url.Parse("https://127.0.0.1:1")
	first := bytes.Clone(o.credential)
	later := now.Add(20 * time.Minute)
	if _, err := o.sign(relay, listPath(agent), later); err != nil {
		t.Fatal(err)
	}
	if bytes.Equal(first, o.credential) {
		t.Fatal("a proof past the credential's span did not renew it")
	}
	c, err := agenttransport.DecodeCredential(o.credential)
	if err != nil {
		t.Fatal(err)
	}
	if err := c.CheckScope(uint64(later.Unix()), relay.String(), agenttransport.OperationList); err != nil {
		t.Fatal("the renewed credential does not cover the proof time:", err)
	}

	raw, err := os.ReadFile(delegation)
	if err != nil {
		t.Fatal(err)
	}
	seedBytes, err := os.ReadFile(seed)
	if err != nil {
		t.Fatal(err)
	}
	transport := ed25519.NewKeyFromSeed(seedBytes)
	p, err := ownerWith(raw, transport, now, agenttransport.OperationPublish)
	if err != nil || p.span != 600 {
		t.Fatal("the publisher credential is not capped at the delegation limit", err)
	}
	_, tiny, tinySeed := writeOwnerFilesLimit(t, "tiny", 100)
	if _, err := loadOwner(agent, tiny, tinySeed, now); err == nil || !strings.Contains(err.Error(), "too short") {
		t.Fatal("a delegation too short for any probe credential was accepted", err)
	}
}

func probeFixture(t *testing.T, agent string) (probeConfig, *proofRelay, *[]probeEvent) {
	t.Helper()
	relay := &proofRelay{seen: map[string]bool{}, owner: agent}
	server := httptest.NewTLSServer(relay)
	t.Cleanup(server.Close)
	base, _ := url.Parse(server.URL)
	events := &[]probeEvent{}
	return probeConfig{relays: []*url.URL{base}, agent: agent, timeout: 5 * time.Second, now: time.Now,
		pool: server.Client().Transport.(*http.Transport).TLSClientConfig.RootCAs,
		emit: func(e probeEvent) error { *events = append(*events, e); return nil },
		wait: func(string) error { return nil }}, relay, events
}

func TestProbeClosedAndReplayChecksRecordOnlyPublicCodes(t *testing.T) {
	agent, delegation, seed := writeOwnerFiles(t, "owner")
	other, otherDelegation, otherSeed := writeOwnerFiles(t, "other")
	cfg, relay, events := probeFixture(t, agent)
	var err error
	if cfg.owner, err = loadOwner(agent, delegation, seed, time.Now()); err != nil {
		t.Fatal(err)
	}
	if cfg.other, err = loadOwner(other, otherDelegation, otherSeed, time.Now()); err != nil {
		t.Fatal(err)
	}
	cfg.check = "closed"
	if err := runProbe(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	cfg.check = "replay-restart"
	if err := runProbe(context.Background(), cfg); err != nil {
		t.Fatal(err)
	}
	got := map[string]string{}
	for _, e := range *events {
		got[e.Step] = strconv.Itoa(e.Status) + " " + e.Code
	}
	want := map[string]string{
		"list-without-credential":             "401 credential_required",
		"fetch-without-credential":            "401 credential_required",
		"list-with-another-agents-credential": "403 forbidden",
		"fresh-proof":                         "200 ",
		"same-proof-same-relay":               "403 proof_replayed",
		"same-proof-after-restart":            "403 proof_replayed",
	}
	for step, value := range want {
		if got[step] != value {
			t.Fatalf("%s: got %q want %q", step, got[step], value)
		}
	}
	encoded, _ := json.Marshal(*events)
	for _, value := range relay.values {
		if value != "" && bytes.Contains(encoded, []byte(value)) {
			t.Fatal("event log leaked a credential or proof header")
		}
	}
}

func TestProbeRefusesPublicOrMalformedOwnerFiles(t *testing.T) {
	agent, delegation, seed := writeOwnerFiles(t, "owner")
	if err := os.Chmod(seed, 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOwner(agent, delegation, seed, time.Now()); err == nil {
		t.Fatal("accepted a group-readable seed")
	}
	if err := os.Chmod(seed, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := loadOwner(agent, seed, seed, time.Now()); err == nil {
		t.Fatal("accepted a seed as the delegation")
	}
	_, _, wrongSeed := writeOwnerFiles(t, "someone-else")
	if _, err := loadOwner(agent, delegation, wrongSeed, time.Now()); err == nil {
		t.Fatal("accepted a seed that does not match the delegation")
	}
	cfg, _, _ := probeFixture(t, agent)
	cfg.check = "poll"
	if err := runProbe(context.Background(), cfg); err == nil {
		t.Fatal("poll ran without owner files")
	}
}
