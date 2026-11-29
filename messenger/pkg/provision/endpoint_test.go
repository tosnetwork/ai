package provision

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/identity"
	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44/mldsa44test"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

type fixedClock struct{}

func (fixedClock) Now() time.Time { return time.Unix(1_800_000_000, 0) }

type fixtureLocator struct{}

func (fixtureLocator) Locate(string, string) (string, error) { return "0:test", nil }

// chain is the fixture finalized Registry: one Agent, read as the
// strict-majority resolver returns it, and a submitter that commits a
// delegation the way DelegateAgentV1 does.
type chain struct {
	t         *testing.T
	mu        sync.Mutex
	snapshot  agenttransport.Snapshot
	verifier  *mldsa44test.Fake
	directory string
	submits   int
	reads     int
	finalize  bool
	lost      bool
}

func (c *chain) ResolveFinalizedAgent(ctx context.Context, agentID string) (agenttransport.Snapshot, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	if err := ctx.Err(); err != nil {
		return agenttransport.Snapshot{}, err
	}
	c.reads++
	if c.snapshot.State.GetAgent().GetAgentId() != agentID {
		return agenttransport.Snapshot{}, nil
	}
	return c.snapshot, nil
}

func (c *chain) SubmitNativeAction(ctx context.Context, r *nativev1.SubmitNativeActionRequest) (*nativev1.SubmitNativeActionResponse, error) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.submits++
	raw, err := os.ReadFile(filepath.Join(c.directory, JournalFile))
	if err != nil || !bytes.Contains(raw, []byte(`"phase":"dispatching"`)) {
		c.t.Fatal("the submission was not journalled as dispatching before it was sent")
	}
	built, err := nativecore.BuildAction(r.Submission.Action)
	if err != nil {
		c.t.Fatal(err)
	}
	if err := nativecore.VerifySignatures(ctx, c.verifier, c.snapshot.State.GetAgent().Policy, r.Submission.AuthoritySignatures,
		nativecore.PurposeDelegation, false, built); err != nil {
		c.t.Fatal(err)
	}
	if c.finalize {
		c.commit(r.Submission)
	}
	if c.lost {
		return nil, errors.New("lost acknowledgement")
	}
	return &nativev1.SubmitNativeActionResponse{ActionHash: built.HashString, RelayAccepted: true}, nil
}

func (c *chain) commit(s *nativev1.SignedNativeActionV1) {
	c.snapshot.State = proto.Clone(c.snapshot.State).(*nativev1.NativeStateV1)
	agent := c.snapshot.State.GetAgent()
	payload := s.Action.GetDelegateAgent()
	agent.DelegationAdmissions = append(agent.DelegationAdmissions,
		&nativev1.DelegationAdmissionV1{Digest: payload.DelegationDigest, AdmissionEpoch: payload.AuthorizationEpoch})
	raw, err := hex.DecodeString(strings.TrimPrefix(payload.DelegationDigest, "sha256:"))
	if err != nil {
		c.t.Fatal(err)
	}
	c.snapshot.AdmissionEpochs[[32]byte(raw)] = payload.AuthorizationEpoch
	agent.Sequence = s.Action.Sequence
	c.snapshot.State.Reference.FinalizedCheckpoint++
	c.snapshot.EpochCheckpoint = c.snapshot.State.Reference.FinalizedCheckpoint
}

// bump is a policy update: a new authorization epoch with no delegations.
func (c *chain) bump() {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.snapshot.State = proto.Clone(c.snapshot.State).(*nativev1.NativeStateV1)
	agent := c.snapshot.State.GetAgent()
	agent.AuthorizationEpoch++
	agent.DelegationAdmissions = nil
	agent.Sequence++
	epoch := agent.AuthorizationEpoch
	c.snapshot.CurrentEpoch = &epoch
	c.snapshot.State.Reference.FinalizedCheckpoint++
	c.snapshot.EpochCheckpoint = c.snapshot.State.Reference.FinalizedCheckpoint
}

const agentID = "agent_1111111111111111111111111111111111111111111111111111111111111111"

func fixture(t *testing.T) (*EndpointIssuer, *chain, EndpointRequest) {
	t.Helper()
	fake := &mldsa44test.Fake{}
	network := &nativev1.NetworkDomain{NetworkId: "tos:global-id:3",
		GenesisRootHash: "65735247a371030abe811aeac0afe357301ce90e161450d26f88b4beb5b4c366",
		GenesisFileHash: "c3860fe196a2a1b5e4e74a9cf9448624a353ce68a8c4c5f6413347586d688769"}
	policy := &nativev1.ControllerPolicyV1{Threshold: 1, RecoveryThreshold: 1, Controllers: []*nativev1.ControllerV1{
		{KeyId: fake.KeyID("owner"), Mldsa44PublicKey: fake.PublicKey("owner"), Weight: 1, PurposeMask: 15, Recovery: true}}}
	code := nativecore.RegistryV2CodeHash
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	c := &chain{t: t, verifier: fake, finalize: true, directory: filepath.Join(directory, "journal")}
	epoch := uint64(1)
	c.snapshot = agenttransport.Snapshot{CurrentEpoch: &epoch, EpochCheckpoint: 10, AdmissionEpochs: map[[32]byte]uint64{},
		State: &nativev1.NativeStateV1{Network: network, TvmStateHash: "tvm-cell-sha256:" + strings.Repeat("4", 64),
			Reference: &nativev1.ChainReference{FinalizedCheckpoint: 10, ContractCodeHash: code, Account: "0:test",
				TransactionHash: "sha256:" + strings.Repeat("5", 64)},
			State: &nativev1.NativeStateV1_Agent{Agent: &nativev1.AgentStateV1{EncodingVersion: 2, AuthorizationEpoch: epoch,
				AgentId: agentID, Generation: 1, Sequence: 1, Policy: policy}}}}
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, 32)).Public().(ed25519.PublicKey)
	request := EndpointRequest{AgentID: agentID, Epoch: 1, EndpointPublicKey: hex.EncodeToString(key),
		ADNLID: "adnl:" + strings.Repeat("2e", 32), ProtocolVersions: []uint32{1}, EventClasses: []string{"message.text"},
		Lifetime: 7 * 86400, MaxSessionSeconds: 86400, DescriptorPolicyDigest: "sha256:" + strings.Repeat("3d", 32),
		InboxPolicyDigest: "sha256:" + strings.Repeat("4c", 32), Controllers: []string{"owner"}}
	issuer := &EndpointIssuer{Config: agenttransport.Config{Network: network, Clock: fixedClock{},
		ChainPolicy: agenttransport.ChainPolicy{RegistryCodeHashes: []string{code}, Locator: fixtureLocator{}}},
		Resolver: c, Signer: fake, Submitter: c, Confirm: func(context.Context, nativewallet.Review, identity.Delegation) error { return nil },
		PollInterval: time.Millisecond}
	return issuer, c, request
}

func issue(t *testing.T, w *EndpointIssuer, c *chain, r EndpointRequest, budget time.Duration) ([]byte, error) {
	t.Helper()
	ctx, cancel := context.WithTimeout(context.Background(), budget)
	defer cancel()
	return w.IssueEndpoint(ctx, c.directory, r)
}

func calls(w *EndpointIssuer) int { return w.Signer.(*mldsa44test.Fake).Calls() }

// The issued bytes are the canonical delegation a fresh finalized read
// admits, under the Endpoint ID that binds the supplied key; a rerun only
// reconciles.
func TestEndpointDelegationHappyPathAndRerun(t *testing.T) {
	w, c, r := fixture(t)
	var reviewed identity.Delegation
	var reviewedAction nativewallet.Review
	w.Confirm = func(_ context.Context, review nativewallet.Review, d identity.Delegation) error {
		reviewed, reviewedAction = d, review
		return nil
	}
	wire, err := issue(t, w, c, r, 30*time.Second)
	if err != nil {
		t.Fatal(err)
	}
	// The reviewer saw the exact delegation whose digest the action commits.
	reviewedDigest, err := identity.Digest(reviewed)
	if err != nil || !strings.Contains(string(reviewedAction.SignedAction), strings.TrimPrefix(reviewedDigest, "sha256:")) {
		t.Fatalf("the reviewed delegation is not the one the action commits: %v", err)
	}
	if reviewedJSON, _ := identity.EncodeJSON(reviewed); !bytes.Equal(reviewedJSON, wire) {
		t.Fatal("the reviewed delegation is not the issued one")
	}
	resolver := finalizedResolver{context.Background(), c}
	d, err := identity.Verify(resolver, w.Config.Network, w.Config.ChainPolicy, wire, fixedClock{}.Now())
	if err != nil {
		t.Fatalf("the issued delegation does not verify: %v", err)
	}
	key, _ := EndpointPublicKey(r.EndpointPublicKey)
	endpointID, _ := identity.DeriveEndpointID(w.Config.Network, agentID, key)
	if d.EndpointID != endpointID || d.AuthorizationEpoch != 1 || d.ADNLID != r.ADNLID ||
		d.ExpiresAtUnix-d.NotBeforeUnix != r.Lifetime || d.InboxAdmissionPolicyDigest != r.InboxPolicyDigest {
		t.Fatalf("delegation fields: %+v", d)
	}
	if canonical, _ := identity.EncodeJSON(d); !bytes.Equal(canonical, wire) {
		t.Fatal("the issued bytes are not the canonical encoding the daemon requires")
	}
	signed := calls(w)
	again, err := issue(t, w, c, r, 30*time.Second)
	if err != nil || !bytes.Equal(again, wire) || c.submits != 1 || calls(w) != signed {
		t.Fatalf("rerun: %v submits=%d", err, c.submits)
	}
	for _, name := range []string{JournalFile, "lock"} {
		info, err := os.Lstat(filepath.Join(c.directory, name))
		if err != nil || info.Mode().Perm() != 0o600 {
			t.Fatalf("%s: %v %v", name, info, err)
		}
	}
}

// A lost acknowledgement is reconciled from finalized state, never by a
// second signature or submission.
func TestEndpointDelegationJournalReconcilesLostAcknowledgement(t *testing.T) {
	w, c, r := fixture(t)
	c.lost = true
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil || !strings.Contains(err.Error(), "outcome unknown") {
		t.Fatalf("a lost acknowledgement was not reported as unknown: %v", err)
	}
	signed := calls(w)
	wire, err := issue(t, w, c, r, 30*time.Second)
	if err != nil || c.submits != 1 || calls(w) != signed {
		t.Fatalf("reconcile: %v submits=%d", err, c.submits)
	}
	if _, err := identity.DecodeJSON(wire); err != nil {
		t.Fatal(err)
	}
}

// An action dispatched but not yet finalized is never sent again: the rerun
// waits for finalized state and reports the operation unconfirmed.
func TestEndpointDelegationDispatchedButUnfinalizedNeverResends(t *testing.T) {
	w, c, r := fixture(t)
	c.finalize = false
	if _, err := issue(t, w, c, r, nativewallet.DefaultTransportSubmitBudget+time.Second); err == nil {
		t.Fatal("an unfinalized delegation was reported as issued")
	}
	if _, err := issue(t, w, c, r, time.Second); err == nil || c.submits != 1 {
		t.Fatalf("rerun of a dispatched journal: %v submits=%d", err, c.submits)
	}
}

func TestEndpointDelegationRefusesWrongAgent(t *testing.T) {
	w, c, r := fixture(t)
	r.AgentID = "agent_" + strings.Repeat("2", 64)
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil || calls(w) != 0 || c.submits != 0 {
		t.Fatalf("an Agent absent from finalized state was delegated: %v", err)
	}
	// A journal is bound to its request: a rerun naming another Agent is
	// refused, so one operation never commits two delegations.
	w, c, r = fixture(t)
	w.Confirm = func(context.Context, nativewallet.Review, identity.Delegation) error { return errors.New("not yet") }
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil {
		t.Fatal("declined confirmation was accepted")
	}
	w.Confirm = func(context.Context, nativewallet.Review, identity.Delegation) error { return nil }
	other := r
	other.AgentID = "agent_" + strings.Repeat("3", 64)
	if _, err := issue(t, w, c, other, 30*time.Second); err == nil || !strings.Contains(err.Error(), "belongs to another request") {
		t.Fatalf("a journal was reused for another Agent: %v", err)
	}
	if calls(w) != 0 || c.submits != 0 {
		t.Fatal("a refused journal reuse signed or submitted")
	}
}

func TestEndpointDelegationRefusesNonCurrentEpoch(t *testing.T) {
	w, c, r := fixture(t)
	r.Epoch = 2
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil || !strings.Contains(err.Error(), "epoch") || calls(w) != 0 {
		t.Fatalf("a future epoch was delegated: %v", err)
	}
	if raw, err := os.ReadFile(filepath.Join(c.directory, JournalFile)); err != nil || bytes.Contains(raw, []byte(`"phase":"drafted"`)) {
		t.Fatalf("a refused epoch was drafted: %v", err)
	}
	// The epoch moves between the draft and the signature: the drafted
	// delegation encodes an epoch that is no longer current, so it is never
	// signed.
	w, c, r = fixture(t)
	w.Confirm = func(context.Context, nativewallet.Review, identity.Delegation) error { return errors.New("not yet") }
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil {
		t.Fatal("declined confirmation was accepted")
	}
	c.bump()
	w.Confirm = func(context.Context, nativewallet.Review, identity.Delegation) error { return nil }
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil || calls(w) != 0 || c.submits != 0 {
		t.Fatalf("a delegation drafted under an earlier epoch was signed: %v", err)
	}
}

// A delegation that may send nothing, or authorizes no protocol version,
// serves no purpose and is refused before any journal or read.
func TestEndpointDelegationRefusesMissingPurpose(t *testing.T) {
	cases := map[string]func(*EndpointRequest){
		"no event class":       func(r *EndpointRequest) { r.EventClasses = nil },
		"no protocol version":  func(r *EndpointRequest) { r.ProtocolVersions = nil },
		"no controller":        func(r *EndpointRequest) { r.Controllers = nil },
		"no inbox commitment":  func(r *EndpointRequest) { r.InboxPolicyDigest = "" },
		"zero epoch":           func(r *EndpointRequest) { r.Epoch = 0 },
		"zero endpoint key":    func(r *EndpointRequest) { r.EndpointPublicKey = strings.Repeat("0", 64) },
		"session beyond limit": func(r *EndpointRequest) { r.MaxSessionSeconds = r.Lifetime + 1 },
	}
	for name, mutate := range cases {
		w, c, r := fixture(t)
		mutate(&r)
		if _, err := issue(t, w, c, r, 30*time.Second); err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if c.reads != 0 || calls(w) != 0 {
			t.Fatalf("%s: read or signed before refusing", name)
		}
		if _, err := os.Lstat(filepath.Join(c.directory, JournalFile)); !errors.Is(err, os.ErrNotExist) {
			t.Fatalf("%s: journalled before refusing", name)
		}
	}
}

// A journalled action that no longer commits the journalled document is
// refused before signing.
func TestEndpointDelegationRefusesTamperedJournal(t *testing.T) {
	w, c, r := fixture(t)
	w.Confirm = func(context.Context, nativewallet.Review, identity.Delegation) error { return errors.New("not yet") }
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil {
		t.Fatal("declined confirmation was accepted")
	}
	path := filepath.Join(c.directory, JournalFile)
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	var record endpointRecord
	if err := json.Unmarshal(raw, &record); err != nil {
		t.Fatal(err)
	}
	var submission nativev1.SignedNativeActionV1
	if err := protojson.Unmarshal(record.Submission, &submission); err != nil {
		t.Fatal(err)
	}
	submission.Action.GetDelegateAgent().DelegationDigest = "sha256:" + strings.Repeat("9", 64)
	if record.Submission, err = protojson.Marshal(&submission); err != nil {
		t.Fatal(err)
	}
	if err := saveEndpoint(path, record); err != nil {
		t.Fatal(err)
	}
	w.Confirm = func(context.Context, nativewallet.Review, identity.Delegation) error { return nil }
	if _, err := issue(t, w, c, r, 30*time.Second); err == nil || calls(w) != 0 {
		t.Fatalf("a journal whose action commits another digest was signed: %v", err)
	}
}
