package servicebridge

import (
	"context"
	"crypto/sha256"
	"encoding/base64"
	"encoding/binary"
	"encoding/hex"
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"strings"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/buyersdk"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/serviceactor"
	"github.com/tosnetwork/ai/protocol/pkg/toschain"
	"github.com/tosnetwork/tosutils-go/tvm/cell"
)

// TokenDeployInput holds the owner-chosen asset pins, policy and local budgets.
// The command derives the address, code hash, master and manifest identity.
type TokenDeployInput struct {
	Asset              toschain.TokenAssetPin `json:"asset"`
	AssetID            string                 `json:"asset_id"`
	ActorCodeBOC       string                 `json:"actor_code_boc"`
	WalletCodeBOC      string                 `json:"wallet_code_boc"`
	Policy             TokenPolicyInput       `json:"policy"`
	Version            string                 `json:"version"`
	RetentionSeconds   uint64                 `json:"retention_seconds"`
	RateLimitPerDay    uint32                 `json:"rate_limit_per_day"`
	DeployFundingNano  uint64                 `json:"deploy_funding_nanotos"`
	MinActorFreeNano   string                 `json:"min_actor_free_nanotos"`
	MinWalletNano      string                 `json:"min_wallet_nanotos"`
	MonitorReport      string                 `json:"monitor_report"`
	AttestorController string                 `json:"attestor_controller"`
	ExecutorSocket     string                 `json:"executor_socket,omitempty"`
	TestProfile        bool                   `json:"test_profile,omitempty"`
}

func ReadTokenDeployInput(path string) (TokenDeployInput, error) {
	var in TokenDeployInput
	if !cleanAbsolute(path) {
		return in, errors.New("deployment input path must be absolute and clean")
	}
	err := readJSON(path, 2<<20, &in)
	return in, err
}

type TokenDeployPreview struct {
	Network           NetworkConfig       `json:"network"`
	AgentID           string              `json:"agent_id"`
	Owner             string              `json:"owner"`
	Actor             TokenActorConfig    `json:"actor"`
	Token             TokenProviderConfig `json:"token"`
	Provider          *ProviderNode       `json:"provider,omitempty"`
	ActorWallet       string              `json:"actor_wallet"`
	ManifestDigest    string              `json:"manifest_digest"`
	MetadataHash      string              `json:"metadata_hash"`
	Policy            TokenPolicyInput    `json:"policy"`
	RateLimitPerDay   uint32              `json:"rate_limit_per_day"`
	DeployFundingNano uint64              `json:"deploy_funding_nanotos"`
	TotalAttachedNano uint64              `json:"total_attached_nanotos"`
	Digest            string              `json:"digest,omitempty"`
}

type tokenDeployJournal struct {
	Digest                       string
	Deploy, Registration, Policy ChainStep
}

type tokenDeploymentSession interface {
	RailSession
	ReadTokenActor(context.Context, string) (*toschain.TokenActorAccount, bool, error)
	ReadTokenAsset(context.Context, string, []toschain.TokenAssetPin) (*toschain.TokenAssetRecognition, error)
}

func tokenDeploymentCode(text string) (*cell.Cell, error) {
	raw, err := base64.StdEncoding.Strict().DecodeString(text)
	if err != nil || len(raw) == 0 || len(raw) > 512<<10 {
		return nil, errors.New("invalid deployment code BOC")
	}
	return cell.FromBOC(raw)
}

func tokenDeploymentConfig(c NodeConfig, in TokenDeployInput, actor TokenActorConfig) (TokenProviderConfig, error) {
	p := TokenProviderConfig{MonitorReport: in.MonitorReport}
	if c.Token != nil {
		p = *c.Token
		p.Pins = append([]toschain.TokenAssetPin(nil), p.Pins...)
		p.Actors = append([]TokenActorConfig(nil), p.Actors...)
		if p.MonitorReport != in.MonitorReport {
			return p, errors.New("deployment monitor differs from the configured token monitor")
		}
	}
	pinned := false
	for _, pin := range p.Pins {
		if pin.Master == in.Asset.Master {
			if pin != in.Asset {
				return p, errors.New("deployment pin conflicts with a configured asset")
			}
			pinned = true
		}
	}
	if !pinned {
		p.Pins = append(p.Pins, in.Asset)
	}
	for _, previous := range p.Actors {
		if previous.Address == actor.Address {
			if previous != actor {
				return p, errors.New("deployment conflicts with the configured actor")
			}
			return p, p.Validate()
		}
	}
	p.Actors = append(p.Actors, actor)
	return p, p.Validate()
}

func tokenDeploymentProvider(c NodeConfig, in TokenDeployInput, a TokenActorConfig) (*ProviderNode, error) {
	if in.ExecutorSocket == "" {
		if c.Provider == nil && c.Buyer == nil {
			return nil, errors.New("the first provider on this rail requires an executor socket")
		}
		return nil, nil
	}
	p := &ProviderNode{CapabilityID: a.CapabilityID, Version: a.Version, ManifestFile: a.ManifestFile,
		AttestorController: in.AttestorController, ExecutorSocket: in.ExecutorSocket, RespondBudgetSecond: DefaultRespondBudget}
	if _, err := p.ExecutorMode(); err != nil {
		return nil, err
	}
	if c.Buyer != nil || c.Provider != nil && (*c.Provider != *p || c.ActorCodeHash != a.CodeHash) {
		return nil, errors.New("token deployment cannot replace an existing provider or change the buyer's code pin")
	}
	return p, nil
}

// RunTokenDeploy validates a preview or resumes its three finalized steps.
// The setup lock also serializes config changes with init and offer.
func RunTokenDeploy(ctx context.Context, configPath string, in TokenDeployInput, yes bool, confirmed string, env SetupEnv) (*TokenDeployPreview, error) {
	env.fill()
	c, release, err := loadConfigLocked(configPath)
	if err != nil {
		return nil, err
	}
	defer release()
	if !agentIDPattern.MatchString(c.AgentID) || !walletNamePattern.MatchString(c.WalletName) || !walletNamePattern.MatchString(c.PacketController) ||
		!walletNamePattern.MatchString(in.AttestorController) || !cleanAbsolute(c.GlobalConfigFile) ||
		c.Provider != nil && c.Provider.AttestorController != in.AttestorController {
		return nil, errors.New("deployment requires an initialized Agent and the configured provider attestor")
	}
	if !validVersion(in.Version) || in.RetentionSeconds == 0 || in.RetentionSeconds > 366*86400 {
		return nil, errors.New("deployment requires a valid Capability version and retention between 1 second and 366 days")
	}
	if yes {
		stopServe, err := lockServe(c.StateDir)
		if err != nil {
			return nil, err
		}
		defer stopServe()
	}
	runner, err := env.Runner(c.TOSCTL, env.vaultURL(c.TOSCTL))
	if err != nil {
		return nil, err
	}
	ops := tosctlOps{runner: runner, globalConfig: c.GlobalConfigFile, networkLabel: c.Network.NetworkID}
	attestor, err := ops.controller(ctx, in.AttestorController)
	if err != nil {
		return nil, err
	}
	packet, err := ops.controller(ctx, c.PacketController)
	if err != nil {
		return nil, err
	}
	if packet.Text() != c.PacketKeyID {
		return nil, errors.New("custody packet key differs from the configured Agent key")
	}
	wallet, err := ops.wallet(ctx, c.WalletName)
	if err != nil {
		return nil, err
	}
	if wallet.Address != c.WalletAddress {
		return nil, errors.New("custody wallet differs from the configured owner")
	}
	code, err := tokenDeploymentCode(in.ActorCodeBOC)
	if err != nil {
		return nil, err
	}
	codeHash, boundsCode := nativecore.ServiceActorTokenReleaseCodeHash, nativecore.ServiceActorReleaseCodeHash
	if in.TestProfile {
		codeHash, boundsCode = nativecore.ServiceActorTokenTestProfileCodeHash, nativecore.ServiceActorTestProfileCodeHash
	}
	if hex.EncodeToString(code.Hash()) != hex.EncodeToString(codeHash[:]) {
		return nil, errors.New("token actor code differs from the selected frozen profile")
	}
	walletCode, err := tokenDeploymentCode(in.WalletCodeBOC)
	if err != nil {
		return nil, err
	}
	if "tvm-cell-sha256:"+hex.EncodeToString(walletCode.Hash()) != in.Asset.WalletCodeHash {
		return nil, errors.New("wallet code differs from the asset pin")
	}
	master, err := nativecore.StandardAddress(in.Asset.Master)
	if err != nil {
		return nil, err
	}
	route := nativecore.ServiceActorTokenAssetRouteV1{Master: master, WalletCode: walletCode, BridgeConfigParam: in.Asset.BridgeConfigParam}
	copy(route.WalletCodeHash[:], walletCode.Hash())
	p := in.Policy
	// Initial prices are exact. Future economic changes need an explicit edit
	// to the local operator bounds as well as the on-chain policy change.
	a := TokenActorConfig{CodeHash: "tvm-cell-sha256:" + hex.EncodeToString(codeHash[:]), Master: in.Asset.Master,
		AssetID: in.AssetID, Version: in.Version, MinPriceAtomic: p.PriceAtomic, MaxPriceAtomic: p.PriceAtomic,
		MaxLiabilityAtomic: p.MaxLiabilityAtomic, MaxStorageFeeNanoTOS: p.StorageFeeNanoTOS,
		MaxCleanupBountyNanoTOS: p.CleanupBountyNanoTOS, MinActorFreeNanoTOS: in.MinActorFreeNano, MinWalletNanoTOS: in.MinWalletNano}
	for _, amount := range []string{p.PriceAtomic, p.StorageFeeNanoTOS, p.CleanupBountyNanoTOS, p.MaxLiabilityAtomic, in.MinActorFreeNano, in.MinWalletNano} {
		if _, err := tokenUnits(amount, true); err != nil {
			return nil, err
		}
	}
	policy := nativecore.ServiceActorTokenPolicyV1{ServiceActorPolicyV1: nativecore.ServiceActorPolicyV1{
		PricePerCall: mustTokenUnits(p.PriceAtomic), StorageFee: mustTokenUnits(p.StorageFeeNanoTOS),
		CleanupBounty: mustTokenUnits(p.CleanupBountyNanoTOS), ResponseSLA: p.ResponseSLA, RefundClaimWindow: p.RefundClaimWindow,
		RateLimitPerDay: in.RateLimitPerDay, ProofSchemeHash: nativecore.ServiceActorSoftwareWorkProofScheme,
		HasAttestor: true, AttestorKeyID: attestor.KeyID, AttestorKey: attestor.PublicKey,
	}, MaxTokenLiability: mustTokenUnits(p.MaxLiabilityAtomic)}
	if err := serviceactor.CheckPolicyBounds(policy.ServiceActorPolicyV1, boundsCode); err != nil {
		return nil, err
	}
	floor := mustTokenUnits(in.MinActorFreeNano)
	if in.DeployFundingNano < MinimumDeployFundingNano || !floor.IsUint64() ||
		in.DeployFundingNano-nativecore.ServiceActorMinimumOperatingReserve <= floor.Uint64() ||
		policy.MaxTokenLiability.Cmp(policy.PricePerCall) < 0 {
		return nil, errors.New("deployment funding or token liability is below its required floor")
	}
	total, err := checkedAdd(in.DeployFundingNano, RegistryMessageValueNano+PolicyMessageValueNano)
	if err != nil {
		return nil, err
	}
	deployment, err := nativecore.BuildServiceActorTokenDeployment(c.WalletAddress, code, policy, route)
	if err != nil {
		return nil, err
	}
	a.Address = deployment.Address
	manifest, digest, _, err := BuildTokenManifest(ManifestInput{ProviderAgentID: c.AgentID, Actor: a.Address, ActorCodeHash: a.CodeHash,
		Attestor: attestor.Text(), Version: in.Version, RetentionSeconds: in.RetentionSeconds}, in.Asset)
	if err != nil {
		return nil, err
	}
	network := networkOf(c)
	objectNonce := sha256.Sum256([]byte("tos.service.token-deployment.object.v1/" + a.Address))
	actionNonce := sha256.Sum256([]byte("tos.service.token-deployment.action.v1/" + a.Address + "/" + digest))
	a.CapabilityID, err = nativecore.DeriveCapabilityID(network, objectNonce[:], c.AgentID,
		&nativev1.CapabilityVersionV1{Version: in.Version, ManifestDigest: digest})
	if err != nil {
		return nil, err
	}
	a.ManifestFile = filepath.Join(c.StateDir, "manifests", strings.TrimPrefix(digest, "sha256:")+".cbor")
	token, err := tokenDeploymentConfig(c, in, a)
	if err != nil {
		return nil, err
	}
	provider, err := tokenDeploymentProvider(c, in, a)
	if err != nil {
		return nil, err
	}
	initialHash, err := nativecore.ServiceActorTokenTermsHash(nativecore.TokenTermsOfPolicy(policy, route))
	if err != nil {
		return nil, err
	}
	policy.MetadataHash, err = nativecore.ServiceActorMetadataHash(nativecore.ServiceActorMetadataInputV1{Network: network, CapabilityID: a.CapabilityID,
		ProviderAgentID: c.AgentID, CapabilityVersion: in.Version, ManifestDigest: digest})
	if err != nil {
		return nil, err
	}
	// The deployment policy refuses all calls until the Capability and its
	// metadata are finalized. The policy message opens admission atomically.
	policy.OpenAccess = true
	body, err := nativecore.BuildServiceActorTokenPolicyBody(binary.BigEndian.Uint64(actionNonce[:8]), policy, true, c.WalletAddress)
	if err != nil {
		return nil, err
	}
	policy.PolicyVersion = 1
	boundHash, err := nativecore.ServiceActorTokenTermsHash(nativecore.TokenTermsOfPolicy(policy, route))
	if err != nil {
		return nil, err
	}
	preview := &TokenDeployPreview{Network: c.Network, AgentID: c.AgentID, Owner: c.WalletAddress, Actor: a, Token: token, Provider: provider,
		ActorWallet: deployment.Wallet, ManifestDigest: digest, MetadataHash: hex.EncodeToString(policy.MetadataHash[:]), Policy: p,
		RateLimitPerDay: in.RateLimitPerDay, DeployFundingNano: in.DeployFundingNano, TotalAttachedNano: total}
	// Scope confirmation to this actor, asset and monitor. Sibling actors
	// may be configured between runs without invalidating this journal.
	committed := *preview
	committed.Token.Pins, committed.Token.Actors = []toschain.TokenAssetPin{in.Asset}, []TokenActorConfig{a}
	encoded, err := json.Marshal(committed)
	if err != nil {
		return nil, err
	}
	preview.Digest = digestOf(string(encoded))
	if yes && confirmed != preview.Digest {
		return preview, ErrConfirmationRequired
	}
	if !yes && confirmed != "" {
		return preview, errors.New("confirmed digest requires --yes")
	}
	if provider != nil {
		if err := probeExecutorService(ctx, env, provider.ExecutorSocket); err != nil {
			return preview, err
		}
	}

	readerConfig := c
	readerConfig.ActorCodeHash = a.CodeHash
	chain, err := env.OpenChain(readerConfig)
	if err != nil {
		return preview, err
	}
	run := &setupRun{ctx: ctx, env: env, chain: chain, yes: yes, endpoints: c.RPCEndpoints, wallet: &wallet}
	if err := checkEndpointGenesis(ctx, chain, c); err != nil {
		return preview, err
	}
	agentCheck := tokenDeploymentAgent(ctx, c)
	session, err := run.begin()
	if err != nil {
		return preview, err
	}
	ready, err := agentCheck(session)
	if err != nil {
		return preview, err
	}
	if !ready {
		return preview, errors.New("deployment requires an existing finalized Agent")
	}
	tokenSession, ok := session.(tokenDeploymentSession)
	if !ok {
		return preview, errors.New("finalized reader cannot verify token deployments")
	}
	asset, err := tokenSession.ReadTokenAsset(ctx, a.Master, token.Pins)
	if err != nil {
		return preview, err
	}
	if asset == nil || asset.Record.MaxLiabilityPerActor == nil || policy.MaxTokenLiability.Cmp(asset.Record.MaxLiabilityPerActor) > 0 {
		return preview, errors.New("deployment liability exceeds finalized asset recognition")
	}
	if !yes {
		return preview, nil
	}
	return preview, applyTokenDeployment(run, c, configPath, ops, preview, deployment, body, initialHash, boundHash,
		agentCheck, objectNonce, actionNonce, manifest)
}

func tokenDeploymentAgent(ctx context.Context, c NodeConfig) effectFunc {
	return func(session RailSession) (bool, error) {
		state, found, err := session.ResolveRegistry(ctx, c.AgentID)
		if err != nil || !found {
			return false, err
		}
		agent := state.GetAgent()
		if agent == nil || agent.GetAgentId() != c.AgentID || agent.GetEncodingVersion() != nativecore.StateEncodingVersion ||
			agent.GetAuthorizationEpoch() == 0 || agent.GetTombstoned() {
			return false, errors.New("deployment requires the configured live Registry v2 Agent")
		}
		policy := agent.GetPolicy()
		for _, controller := range policy.GetControllers() {
			if controller.GetKeyId() != c.PacketKeyID {
				continue
			}
			if policy.GetThreshold() == 0 || controller.GetWeight() < policy.GetThreshold() ||
				controller.GetPurposeMask()&nativecore.PurposeCapabilityControl == 0 {
				return false, errors.New("packet key cannot register a Capability under the finalized Agent policy")
			}
			return true, nil
		}
		return false, errors.New("finalized Agent policy does not hold packet key")
	}
}

func applyTokenDeployment(run *setupRun, c NodeConfig, configPath string, ops tosctlOps, preview *TokenDeployPreview,
	deployment *nativecore.ServiceActorTokenDeployment, body *cell.Cell, initialHash, boundHash [32]byte,
	agentCheck effectFunc, objectNonce, actionNonce [32]byte, manifest []byte) error {
	ctx := run.ctx
	a := preview.Actor
	if err := ensurePrivateDirectory(filepath.Dir(a.ManifestFile)); err != nil {
		return err
	}
	journalPath := filepath.Join(c.StateDir, setupDirectory, "token-deploy-"+a.Address[2:]+".json")
	journal := tokenDeployJournal{Digest: preview.Digest}
	if err := readJSON(journalPath, maxSetupJournal, &journal); err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	if journal.Digest != preview.Digest {
		return ErrSetupInputChanged
	}
	run.saveJournal = func() error { return writeJSON(journalPath, &journal, false) }
	raw, err := readPrivateFile(c.TOSCTL.ConfigPath, 1<<20)
	if err != nil {
		return err
	}
	if err := buyersdk.CheckSubmissionEndpoints(ctx, raw, run.chain); err != nil {
		return err
	}
	registryCode, err := os.ReadFile(c.RegistryCodeBOC)
	if err != nil || len(registryCode) == 0 || len(registryCode) > 1<<20 {
		return errors.New("cannot read the pinned registry code")
	}
	locator, err := nativecore.NewLocator(networkOf(c), 0, strings.Join(strings.Fields(string(registryCode)), ""), c.RegistryCodeHash)
	if err != nil {
		return err
	}
	agent, err := locator.Locate(c.AgentID)
	if err != nil {
		return err
	}
	capability, err := locator.Locate(a.CapabilityID)
	if err != nil {
		return err
	}
	encode := func(value *cell.Cell) string { return base64.StdEncoding.EncodeToString(value.ToBOC()) }
	actorEffect := func(binding bool) effectFunc {
		return func(s RailSession) (bool, error) {
			session, ok := s.(tokenDeploymentSession)
			if !ok {
				return false, errors.New("finalized reader cannot verify token deployments")
			}
			account, found, err := session.ReadTokenActor(ctx, a.Address)
			if err != nil || !found {
				return false, err
			}
			if account == nil || account.Data == nil || account.Address != a.Address || account.CodeHash != a.CodeHash ||
				account.OwnWallet != deployment.Wallet || account.Data.Owner.Text() != c.WalletAddress || !account.Data.Active {
				return false, errors.New("finalized actor contradicts the deployment identity")
			}
			d := account.Data
			var bridgeSlot uint32
			for _, pin := range preview.Token.Pins {
				if pin.Master == a.Master {
					bridgeSlot = pin.BridgeConfigParam
				}
			}
			key, keyErr := mldsa44.KeyID(d.Policy.AttestorKey)
			if d.Route.BridgeConfigParam != bridgeSlot || d.Policy.MaxTokenLiability == nil ||
				d.Policy.MaxTokenLiability.Cmp(mustTokenUnits(a.MaxLiabilityAtomic)) != 0 || !d.Policy.HasAttestor ||
				keyErr != nil || key != d.Policy.AttestorKeyID ||
				d.Policy.HasAuthorizedCaller || d.Policy.RateLimitPerDay != preview.RateLimitPerDay {
				return false, errors.New("finalized actor contradicts the planned route or liability")
			}
			hash, err := nativecore.ServiceActorTokenTermsHash(nativecore.TokenTermsOfPolicy(d.Policy, d.Route))
			if err != nil {
				return false, err
			}
			switch hash {
			case boundHash:
				if !d.Policy.OpenAccess {
					break
				}
				return true, nil
			case initialHash:
				if d.Policy.OpenAccess {
					break
				}
				return !binding, nil
			}
			return false, errors.New("finalized actor contradicts the planned policy")
		}
	}
	step := func(id string, journalStep *ChainStep, effect effectFunc, send func() error) error {
		return run.runStep(id, id, journalStep, func(session RailSession) (bool, error) {
			ready, err := agentCheck(session)
			if err != nil {
				return false, err
			}
			if !ready {
				return false, errors.New("Agent disappeared while deploying token actor")
			}
			done, err := effect(session)
			if err == nil && !done && journalStep.State == stepFinalized {
				return false, errors.New("previously finalized deployment step is absent")
			}
			return done, err
		}, send)
	}
	if err := step("token.deploy", &journal.Deploy, actorEffect(false), func() error {
		needed, err := checkedAdd(preview.TotalAttachedNano, 3*walletFeeMarginNano)
		if err != nil {
			return notSent(err)
		}
		if err := requireFundedWallet(*run.wallet, needed, "deploying the token actor"); err != nil {
			return notSent(err)
		}
		return ops.walletSendCell(ctx, c.WalletName, preview.DeployFundingNano, a.Address, encode(cell.BeginCell().EndCell()), encode(deployment.StateInit))
	}); err != nil {
		return err
	}
	if err := replaceSynced(a.ManifestFile, manifest); err != nil {
		return err
	}
	if err := step("token.capability", &journal.Registration, capabilityEffect(ctx, a.CapabilityID, c.AgentID, a.Version, preview.ManifestDigest), func() error {
		message, err := ops.registerCapability(ctx, agent.Address, hex.EncodeToString(actionNonce[:]), hex.EncodeToString(objectNonce[:]),
			a.Version, strings.TrimPrefix(preview.ManifestDigest, "sha256:"), c.PacketController)
		if err != nil {
			return notSent(err)
		}
		if message.FinalTarget != capability.Address || message.Destination != agent.Address ||
			strings.TrimPrefix(message.ObjectID, "cap_") != strings.TrimPrefix(a.CapabilityID, "cap_") {
			return notSent(errors.New("custody built a registration for another Capability or Agent"))
		}
		if err := run.handoff(&journal.Registration); err != nil {
			return notSent(err)
		}
		return ops.walletSend(ctx, c.WalletName, RegistryMessageValueNano, message)
	}); err != nil {
		return err
	}
	if err := step("token.policy", &journal.Policy, actorEffect(true), func() error {
		return ops.walletSendCell(ctx, c.WalletName, PolicyMessageValueNano, a.Address, encode(body), "")
	}); err != nil {
		return err
	}
	c.Token = &preview.Token
	if preview.Provider != nil {
		c.ActorCodeHash = a.CodeHash
		c.Provider = preview.Provider
	}
	return writeNodeConfig(configPath, c)
}
