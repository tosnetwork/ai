package servicebridge

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"math/big"
	"os"
	"path/filepath"
	"strings"
	"testing"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/toschain"
)

type tokenDeployChain struct {
	RailChain
	account             *toschain.TokenActorAccount
	legacy              bool
	noCapabilityControl bool
}

func (c *tokenDeployChain) Endpoints() []string {
	endpoints := c.RailChain.Endpoints()
	for i := range endpoints {
		endpoints[i] += "/jsonRPC"
	}
	return endpoints
}

type tokenDeploySession struct {
	RailSession
	account             *toschain.TokenActorAccount
	legacy              bool
	noCapabilityControl bool
}

func (c *tokenDeployChain) BeginRail(ctx context.Context) (RailSession, error) {
	session, err := c.RailChain.BeginRail(ctx)
	return tokenDeploySession{RailSession: session, account: c.account, legacy: c.legacy, noCapabilityControl: c.noCapabilityControl}, err
}

func (s tokenDeploySession) ResolveRegistry(ctx context.Context, id string) (*nativev1.NativeStateV1, bool, error) {
	state, found, err := s.RailSession.ResolveRegistry(ctx, id)
	if agent := state.GetAgent(); agent != nil {
		if !s.legacy {
			agent.EncodingVersion = nativecore.StateEncodingVersion
			agent.AuthorizationEpoch = 1
		}
		if !s.noCapabilityControl {
			agent.Policy.Controllers[0].PurposeMask = nativecore.PurposeCapabilityControl
		}
	}
	return state, found, err
}

func (s tokenDeploySession) ReadTokenActor(_ context.Context, address string) (*toschain.TokenActorAccount, bool, error) {
	if s.account == nil || s.account.Address != address {
		return nil, false, nil
	}
	return s.account, true, nil
}

func (s tokenDeploySession) ReadTokenAsset(context.Context, string, []toschain.TokenAssetPin) (*toschain.TokenAssetRecognition, error) {
	return &toschain.TokenAssetRecognition{Record: toschain.SettlementAssetV1{MaxLiabilityPerActor: big.NewInt(10_000_000)}}, nil
}

type tokenDeployRunner struct {
	TOSCTLRunner
	t           *testing.T
	chain       *tokenDeployChain
	preview     *TokenDeployPreview
	deployed    *toschain.TokenActorAccount
	interrupt   bool
	deploySends int
	policySends int
}

func (r *tokenDeployRunner) Run(ctx context.Context, call TOSCTLCall) ([]byte, error) {
	if call.Label != "wallet send" || r.preview == nil || fakeArgument(call.Args, "--to") != r.preview.Actor.Address {
		return r.TOSCTLRunner.Run(ctx, call)
	}
	if stateInit := fakeArgument(call.Args, "--state-init-boc"); stateInit != "" {
		r.deploySends++
		init, err := tokenDeploymentCode(stateInit)
		if err != nil || "0:"+hex.EncodeToString(init.Hash()) != r.preview.Actor.Address {
			r.t.Fatalf("signed deployment addressed different StateInit: %v", err)
		}
		dataCell, err := init.PeekRef(1)
		if err != nil {
			r.t.Fatal(err)
		}
		data, err := nativecore.DecodeServiceActorTokenData(dataCell)
		if err != nil {
			r.t.Fatal(err)
		}
		if data.Policy.OpenAccess || data.Policy.HasAuthorizedCaller {
			r.t.Fatal("unbound actor admitted calls")
		}
		r.deployed = &toschain.TokenActorAccount{Address: r.preview.Actor.Address, CodeHash: r.preview.Actor.CodeHash, OwnWallet: r.preview.ActorWallet, Data: data}
		if r.interrupt {
			return nil, errors.New("fixture wallet interrupted after submission")
		}
		r.chain.account = r.deployed
		return nil, nil
	}
	r.policySends++
	policyBody, err := tokenDeploymentCode(fakeArgument(call.Args, "--body-boc"))
	if err != nil {
		r.t.Fatal(err)
	}
	policy := r.chain.account.Data.Policy
	policy.OpenAccess = true
	policy.MetadataHash = hash32(r.preview.MetadataHash)
	nonce := sha256.Sum256([]byte("tos.service.token-deployment.action.v1/" + r.preview.Actor.Address + "/" + r.preview.ManifestDigest))
	want, err := nativecore.BuildServiceActorTokenPolicyBody(binary.BigEndian.Uint64(nonce[:8]), policy, true, r.preview.Owner)
	if err != nil || hex.EncodeToString(want.Hash()) != hex.EncodeToString(policyBody.Hash()) {
		r.t.Fatalf("wrong policy message: %v", err)
	}
	policy.PolicyVersion++
	r.chain.account.Data.Policy = policy
	return nil, nil
}

func newTokenDeployFixture(t *testing.T) (*setupFixture, TokenDeployInput, *tokenDeployRunner, SetupEnv) {
	t.Helper()
	f := newSetupFixture(t)
	f.mustInit(t)
	c, err := LoadNodeConfig(f.init.RailConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	f.change(func(w *fakeWorld) { w.Controllers["attestor"] = true })
	if err := writeJSON(c.TOSCTL.ConfigPath, map[string]any{"chain_rpc": map[string]any{"urls": fakeEndpoints}}, false); err != nil {
		t.Fatal(err)
	}
	w := newTokenWorld(t)
	raw, err := os.ReadFile(filepath.Join("..", "..", "..", "spec", "test-vectors", "service-actor-token-conformance-vectors.json"))
	if err != nil {
		t.Fatal(err)
	}
	var vector struct {
		Code string `json:"contract_code_boc_base64"`
	}
	if err := json.Unmarshal(raw, &vector); err != nil {
		t.Fatal(err)
	}
	in := TokenDeployInput{Asset: w.c.Token.Pins[0], AssetID: "asset-a",
		ActorCodeBOC: vector.Code, WalletCodeBOC: base64.StdEncoding.EncodeToString(w.account.Data.Route.WalletCode.ToBOC()),
		Policy: TokenPolicyInput{PriceAtomic: "300000", MaxLiabilityAtomic: "3000000", StorageFeeNanoTOS: "250000000",
			CleanupBountyNanoTOS: "100000000", ResponseSLA: 3600, RefundClaimWindow: 7200},
		Version: "1.0.0", RetentionSeconds: 86400, RateLimitPerDay: 100, DeployFundingNano: 5 * NanoPerTOS,
		MinActorFreeNano: "200000000", MinWalletNano: "200000000",
		MonitorReport: filepath.Join(c.StateDir, "monitor.json"), AttestorController: "attestor",
		ExecutorSocket: filepath.Join(c.StateDir, "executor.sock")}
	in.TestProfile = strings.HasSuffix(w.account.CodeHash, hex.EncodeToString(nativecore.ServiceActorTokenTestProfileCodeHash[:]))
	chain := &tokenDeployChain{RailChain: fakeChain{path: f.worldPath}}
	runner := &tokenDeployRunner{t: t, TOSCTLRunner: fakeRunner{path: f.worldPath}, chain: chain}
	env := f.env()
	env.Runner = func(TOSCTLConfig, string) (TOSCTLRunner, error) { return runner, nil }
	env.OpenChain = func(NodeConfig) (RailChain, error) { return chain, nil }
	env.ExecutorService = func(string) (ExecutorService, error) {
		return &memoryExecutor{description: goodDescription()}, nil
	}
	return f, in, runner, env
}

func TestTokenDeployPreviewApplyAndRetry(t *testing.T) {
	f, in, runner, env := newTokenDeployFixture(t)
	ctx := context.Background()
	preview, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, false, "", env)
	if err != nil || preview == nil || preview.Digest == "" {
		t.Fatalf("preview: %+v %v", preview, err)
	}
	before, err := LoadNodeConfig(f.init.RailConfigPath)
	if err != nil || before.Token != nil || runner.deploySends != 0 {
		t.Fatalf("preview changed the rail or sent: %v", err)
	}
	runner.preview = preview
	for range 2 {
		if _, err = RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, preview.Digest, env); err != nil {
			t.Fatal(err)
		}
	}
	c, err := LoadNodeConfig(f.init.RailConfigPath)
	if err != nil || c.Token == nil || len(c.Token.Pins) != 1 || len(c.Token.Actors) != 1 ||
		c.Token.Actors[0] != preview.Actor || runner.deploySends != 1 || runner.policySends != 1 ||
		runner.chain.account.Data.Policy.MetadataHash != hash32(preview.MetadataHash) {
		t.Fatalf("deployment did not persist the bound actor once: %+v sends=%d/%d err=%v", c.Token, runner.deploySends, runner.policySends, err)
	}
	if _, err := (tokenManifestFile{path: preview.Actor.ManifestFile}).Manifest(ctx, preview.ManifestDigest); err != nil {
		t.Fatal(err)
	}
	if c.Provider == nil || c.ActorCodeHash != preview.Actor.CodeHash {
		t.Fatal("deployed offer was not selected for serving")
	}
	courier, err := OpenCourier(filepath.Join(c.StateDir, "outbox"), testSigner(t, c.AgentID), &recordingTransport{})
	if err != nil {
		t.Fatal(err)
	}
	node := &Node{Network: networkOf(c), Config: c, Manifests: &MemoryManifests{}, Courier: courier}
	defer func() {
		if err := node.Close(); err != nil {
			t.Error(err)
		}
	}()
	if err := node.openProvider(ctx, NodeOptions{Runner: &tokenRetryRunner{}, Artifacts: fixedArtifact(nil), Now: env.Now}, &countingLifecycle{}, &tokenNodeSession{}); err != nil {
		t.Fatal(err)
	}
	if !node.Provider.config.Token || node.Provider.config.CapabilityID != preview.Actor.CapabilityID {
		t.Fatal("provider opened the wrong offer")
	}
}

func TestTokenDeployReconcilesInterruptedSend(t *testing.T) {
	f, in, runner, env := newTokenDeployFixture(t)
	ctx := context.Background()
	preview, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, false, "", env)
	if err != nil {
		t.Fatal(err)
	}
	runner.preview, runner.interrupt = preview, true
	for range 2 {
		if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, preview.Digest, env); !errors.Is(err, ErrOutcomeUnknown) {
			t.Fatalf("unresolved send: %v", err)
		}
	}
	if runner.deploySends != 1 || runner.policySends != 0 {
		t.Fatalf("ambiguous deployment was resent: %d/%d", runner.deploySends, runner.policySends)
	}
	runner.chain.account = runner.deployed
	if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, preview.Digest, env); err != nil {
		t.Fatal(err)
	}
	if runner.deploySends != 1 || runner.policySends != 1 {
		t.Fatalf("reconciliation sent the deployment again: %d/%d", runner.deploySends, runner.policySends)
	}
}

func TestTokenDeployJournalRejectsChangedPreview(t *testing.T) {
	f, in, runner, env := newTokenDeployFixture(t)
	ctx := context.Background()
	path := f.init.RailConfigPath
	original, err := RunTokenDeploy(ctx, path, in, false, "", env)
	if err != nil {
		t.Fatal(err)
	}
	runner.preview, runner.interrupt = original, true
	if _, err := RunTokenDeploy(ctx, path, in, true, original.Digest, env); !errors.Is(err, ErrOutcomeUnknown) {
		t.Fatalf("interrupted apply: %v", err)
	}
	if runner.deploySends != 1 || runner.deployed == nil {
		t.Fatal("fixture did not interrupt a submitted deployment")
	}
	journalPath := filepath.Join(f.init.StateDir, setupDirectory, "token-deploy-"+original.Actor.Address[2:]+".json")
	var journal tokenDeployJournal
	if err := readJSON(journalPath, maxSetupJournal, &journal); err != nil {
		t.Fatal(err)
	}
	if journal.Deploy.State != stepSending || journal.Digest != original.Digest {
		t.Fatalf("journal did not bind the interrupted send: %+v", journal)
	}

	// Funding affects the reviewed spend while keeping the StateInit address
	// and its journal path fixed.
	changed := in
	changed.DeployFundingNano += NanoPerTOS
	revised, err := RunTokenDeploy(ctx, path, changed, false, "", env)
	if err != nil {
		t.Fatal(err)
	}
	if revised.Digest == original.Digest || revised.Actor.Address != original.Actor.Address {
		t.Fatal("fixture must change the digest for the same actor")
	}

	runner.chain.account = runner.deployed
	before := f.world().count("wallet send") + runner.deploySends + runner.policySends
	if _, err := RunTokenDeploy(ctx, path, changed, true, revised.Digest, env); !errors.Is(err, ErrSetupInputChanged) {
		t.Fatalf("changed preview should be refused by the journal: %v", err)
	}
	if after := f.world().count("wallet send") + runner.deploySends + runner.policySends; after != before {
		t.Fatalf("changed preview sent %d wallet messages", after-before)
	}

	if _, err := RunTokenDeploy(ctx, path, in, true, original.Digest, env); err != nil {
		t.Fatal(err)
	}
	c, err := LoadNodeConfig(path)
	if err != nil || c.Token == nil || len(c.Token.Actors) != 1 || c.Token.Actors[0] != original.Actor ||
		runner.deploySends != 1 || runner.policySends != 1 || f.world().count("wallet send") != before {
		t.Fatalf("original preview did not complete with one registration and one policy update: %v", err)
	}
}

func TestTokenDeployRefusesUnreviewedOrInconsistentRequest(t *testing.T) {
	f, in, runner, env := newTokenDeployFixture(t)
	ctx := context.Background()
	preview, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, false, "", env)
	if err != nil {
		t.Fatal(err)
	}
	runner.preview = preview
	if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, "different-digest", env); !errors.Is(err, ErrConfirmationRequired) {
		t.Fatalf("unreviewed apply: %v", err)
	}
	badPin := in
	badPin.Asset.WalletCodeHash = "tvm-cell-sha256:" + strings.Repeat("1", 64)
	if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, badPin, false, "", env); err == nil || !strings.Contains(err.Error(), "wallet code differs") {
		t.Fatalf("mismatched wallet code: %v", err)
	}
	runner.chain.legacy = true
	if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, preview.Digest, env); err == nil || !strings.Contains(err.Error(), "live Registry v2 Agent") {
		t.Fatalf("legacy Agent: %v", err)
	}
	runner.chain.legacy = false
	runner.chain.noCapabilityControl = true
	if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, preview.Digest, env); err == nil || !strings.Contains(err.Error(), "cannot register a Capability") {
		t.Fatalf("insufficient Capability authority: %v", err)
	}
	runner.chain.noCapabilityControl = false
	c, err := LoadNodeConfig(f.init.RailConfigPath)
	if err != nil {
		t.Fatal(err)
	}
	c.Buyer = &BuyerNode{}
	if err := writeNodeConfig(f.init.RailConfigPath, c); err != nil {
		t.Fatal(err)
	}
	if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, preview.Digest, env); err == nil || !strings.Contains(err.Error(), "buyer's code pin") {
		t.Fatalf("replacing buyer code pin: %v", err)
	}
	c.Buyer = nil
	if err := writeNodeConfig(f.init.RailConfigPath, c); err != nil {
		t.Fatal(err)
	}
	f.change(func(w *fakeWorld) { w.Agents[preview.AgentID] = fakeKey("another-controller").Text() })
	if _, err := RunTokenDeploy(ctx, f.init.RailConfigPath, in, true, preview.Digest, env); err == nil || !strings.Contains(err.Error(), "does not hold packet key") {
		t.Fatalf("wrong Agent controller: %v", err)
	}
	if runner.deploySends != 0 || runner.policySends != 0 {
		t.Fatal("refused request reached the wallet sender")
	}
}
