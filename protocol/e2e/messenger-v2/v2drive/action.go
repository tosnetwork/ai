package main

import (
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/internal/jsonstrict"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
	"github.com/tosnetwork/ai/protocol/pkg/toschain"
)

// readConfig is the wallet's transport-config schema, so one reviewed file
// serves both the wallet and this builder. relay_url is not used here.
type readConfig struct {
	Network                *nativev1.NetworkDomain `json:"network"`
	RPC                    []string                `json:"rpc"`
	Quorum                 int                     `json:"quorum"`
	RegistryCodeBOC        string                  `json:"registry_code_boc_base64"`
	RegistryCodeHash       string                  `json:"registry_code_hash"`
	MinFinalizedCheckpoint uint64                  `json:"min_finalized_checkpoint"`
	RelayURL               string                  `json:"relay_url"`
	InsecureRelay          bool                    `json:"insecure_relay"`
}

// agentReader returns one strict-majority finalized Agent snapshot.
type agentReader func(ctx context.Context, agent string) (agenttransport.Snapshot, error)

// action drafts one unsigned Registry v2 NativeActionV1 (policy update,
// delegation withdrawal or delegation add) bound to the Agent's current
// finalized predecessor, for review and signing with
// `tos-service-wallet --action`. It reads the chain and writes one new file;
// it signs and submits nothing. -kind show writes the current finalized
// ControllerPolicyV1 instead, so a next policy can be derived from it.
func action(args []string, stdout io.Writer) error {
	set := flag.NewFlagSet("action", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	kind := set.String("kind", "", "update-policy, withdraw, delegate or show")
	configPath := set.String("transport-config", "", "owner-private wallet transport-config JSON")
	checkpoint := set.String("checkpoint", "", "new absolute path for this builder's finalized checkpoint fence")
	agent := set.String("agent", "", "target Agent ID")
	policyPath := set.String("policy-file", "", "update-policy: protojson ControllerPolicyV1 of the new policy")
	delegationPath := set.String("delegation-file", "", "withdraw/delegate: the raw 167-byte delegation")
	digest := set.String("delegation-digest", "", "withdraw/delegate: sha256:<hex> digest instead of a delegation file")
	epoch := set.Uint64("authorization-epoch", 0, "with -delegation-digest: the admission epoch the action carries")
	out := set.String("out", "", "new 0600 file for the NativeActionV1 JSON (or the policy, for show)")
	timeout := set.Duration("timeout", 2*time.Minute, "finalized read deadline")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return errors.New("action takes no positional arguments")
	}
	var config readConfig
	if err := loadReadConfig(*configPath, &config); err != nil {
		return err
	}
	read, err := openReader(config, *checkpoint)
	if err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	if *kind == "show" {
		snapshot, err := read(ctx, *agent)
		if err != nil {
			return fmt.Errorf("finalized Agent read: %w", err)
		}
		a := snapshot.State.GetAgent()
		if a == nil || a.Policy == nil {
			return errors.New("no finalized Agent policy")
		}
		raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(a.Policy)
		if err != nil {
			return err
		}
		if err := writeCreateOnly(*out, append(raw, '\n')); err != nil {
			return err
		}
		return json.NewEncoder(stdout).Encode(map[string]any{"agent": *agent, "authorization_epoch": a.AuthorizationEpoch,
			"sequence": a.Sequence, "finalized_checkpoint": snapshot.State.GetReference().GetFinalizedCheckpoint()})
	}
	payload, err := actionPayload(*kind, *policyPath, *delegationPath, *digest, *epoch)
	if err != nil {
		return err
	}
	signed, summary, err := draftAction(ctx, read, config.Network, *agent, payload)
	if err != nil {
		return err
	}
	if err := writeCreateOnly(*out, signed); err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(summary)
}

func loadReadConfig(path string, config *readConfig) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("-transport-config must be an absolute clean path")
	}
	raw, err := readPrivate(path, 1<<20)
	if err != nil {
		return fmt.Errorf("transport config: %w", err)
	}
	if err := jsonstrict.Decode(raw, config); err != nil {
		return fmt.Errorf("transport config: %w", err)
	}
	if config.RegistryCodeHash != nativecore.RegistryV2CodeHash {
		return errors.New("the builder requires the Registry v2 code hash")
	}
	return agenttransport.ValidateApprovedTestNetwork(config.Network)
}

func openReader(config readConfig, checkpoint string) (agentReader, error) {
	if !filepath.IsAbs(checkpoint) || filepath.Clean(checkpoint) != checkpoint {
		return nil, errors.New("-checkpoint must be an absolute clean path")
	}
	locator, err := nativecore.NewLocator(nativewallet.NativeTransportNetwork(config.Network), 0, config.RegistryCodeBOC, config.RegistryCodeHash)
	if err != nil {
		return nil, err
	}
	var globalID int32
	switch strings.TrimPrefix(config.Network.NetworkId, "tos:global-id:") {
	case "2":
		globalID = 2
	case "3":
		globalID = 3
	default:
		return nil, agenttransport.ErrUnapprovedNetwork
	}
	adapter, err := toschain.New(toschain.Config{Network: config.Network.NetworkId, Endpoints: config.RPC, Quorum: config.Quorum,
		PinnedNetworkDomain: &toschain.PinnedNetworkDomain{NetworkID: config.Network.NetworkId, GlobalID: globalID,
			ZeroStateRootHash: "sha256:" + config.Network.GenesisRootHash, ZeroStateFileHash: "sha256:" + config.Network.GenesisFileHash, WorkchainID: 0}})
	if err != nil {
		return nil, err
	}
	source, err := toschain.NewSimplifiedNativeResolver(adapter, locator, checkpoint)
	if err != nil {
		return nil, err
	}
	registry, err := agenttransport.NewRegistryResolver(config.Network, source)
	if err != nil {
		return nil, err
	}
	return registry.ResolveFinalizedAgent, nil
}

func actionPayload(kind, policyPath, delegationPath, digest string, epoch uint64) (func(*nativev1.NativeActionV1), error) {
	switch kind {
	case "update-policy":
		if policyPath == "" || delegationPath != "" || digest != "" {
			return nil, errors.New("update-policy takes -policy-file only")
		}
		raw, err := readBounded(policyPath, 64<<10)
		if err != nil {
			return nil, err
		}
		var policy nativev1.ControllerPolicyV1
		if err := (protojson.UnmarshalOptions{}).Unmarshal(raw, &policy); err != nil {
			return nil, errors.New("policy file is not a ControllerPolicyV1")
		}
		if _, err := nativecore.PolicyCell(&policy); err != nil {
			return nil, fmt.Errorf("invalid new policy: %w", err)
		}
		return func(a *nativev1.NativeActionV1) {
			a.Payload = &nativev1.NativeActionV1_UpdateAgentPolicy{UpdateAgentPolicy: &nativev1.UpdateAgentPolicyV1{NewPolicy: &policy}}
		}, nil
	case "withdraw", "delegate":
		if policyPath != "" {
			return nil, errors.New(kind + " takes no -policy-file")
		}
		if delegationPath != "" {
			if digest != "" || epoch != 0 {
				return nil, errors.New("give -delegation-file or -delegation-digest with -authorization-epoch, not both")
			}
			raw, err := readBounded(delegationPath, delegationBytes)
			if err != nil {
				return nil, err
			}
			d, err := agenttransport.DecodeDelegation(raw)
			if err != nil {
				return nil, errors.New("invalid delegation file")
			}
			sum, err := agenttransport.DelegationDigest(raw)
			if err != nil {
				return nil, err
			}
			digest, epoch = "sha256:"+hex.EncodeToString(sum[:]), d.AuthorizationEpoch
		} else if raw, err := hex.DecodeString(strings.TrimPrefix(digest, "sha256:")); err != nil || len(raw) != 32 || !strings.HasPrefix(digest, "sha256:") || epoch == 0 {
			// A digest with an explicit admission epoch also serves the A19 cases
			// that admit a document encoding another epoch, and the bound run.
			return nil, errors.New(kind + " needs -delegation-file, or -delegation-digest sha256:<64 hex> with a positive -authorization-epoch")
		}
		if kind == "withdraw" {
			return func(a *nativev1.NativeActionV1) {
				a.Payload = &nativev1.NativeActionV1_WithdrawAgentDelegation{WithdrawAgentDelegation: &nativev1.WithdrawAgentDelegationV1{DelegationDigest: digest, AuthorizationEpoch: epoch}}
			}, nil
		}
		return func(a *nativev1.NativeActionV1) {
			a.Payload = &nativev1.NativeActionV1_DelegateAgent{DelegateAgent: &nativev1.DelegateAgentV1{DelegationDigest: digest, AuthorizationEpoch: epoch}}
		}, nil
	default:
		return nil, errors.New("-kind must be update-policy, withdraw or delegate")
	}
}

type actionSummary struct {
	Kind                string `json:"kind"`
	Agent               string `json:"agent"`
	Sequence            uint64 `json:"sequence"`
	Generation          uint64 `json:"generation"`
	FinalizedCheckpoint uint64 `json:"finalized_checkpoint"`
	CurrentEpoch        uint64 `json:"current_authorization_epoch"`
	Predecessor         string `json:"predecessor_tvm_state_hash"`
}

func draftAction(ctx context.Context, read agentReader, network *nativev1.NetworkDomain, agent string, payload func(*nativev1.NativeActionV1)) ([]byte, actionSummary, error) {
	snapshot, err := read(ctx, agent)
	if err != nil {
		return nil, actionSummary{}, fmt.Errorf("finalized Agent read: %w", err)
	}
	state := snapshot.State
	a := state.GetAgent()
	if a == nil || a.Tombstoned || a.AgentId != agent || state.GetReference().GetContractCodeHash() != nativecore.RegistryV2CodeHash {
		return nil, actionSummary{}, errors.New("target is not a live Registry v2 Agent")
	}
	if a.Sequence == math.MaxUint64 {
		return nil, actionSummary{}, errors.New("Agent sequence exhausted")
	}
	nonce := make([]byte, 32)
	if _, err := rand.Read(nonce); err != nil {
		return nil, actionSummary{}, err
	}
	act := &nativev1.NativeActionV1{Protocol: nativecore.Protocol, Network: nativewallet.NativeTransportNetwork(network), TargetObjectId: agent,
		TargetContractCodeHash: state.GetReference().GetContractCodeHash(), Generation: a.Generation, Sequence: a.Sequence + 1,
		PredecessorTvmStateHash: state.TvmStateHash, Nonce: nonce}
	payload(act)
	if act.Payload == nil {
		return nil, actionSummary{}, errors.New("no payload")
	}
	raw, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(act)
	if err != nil {
		return nil, actionSummary{}, err
	}
	summary := actionSummary{Kind: fmt.Sprintf("%T", act.Payload), Agent: agent, Sequence: act.Sequence, Generation: act.Generation,
		FinalizedCheckpoint: state.GetReference().GetFinalizedCheckpoint(), CurrentEpoch: a.AuthorizationEpoch, Predecessor: state.TvmStateHash}
	summary.Kind = strings.TrimPrefix(strings.TrimPrefix(summary.Kind, "*v1.NativeActionV1_"), "*")
	return append(raw, '\n'), summary, nil
}

func writeCreateOnly(path string, raw []byte) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("-out must be an absolute clean path")
	}
	f, err := os.OpenFile(path, os.O_WRONLY|os.O_CREATE|os.O_EXCL, 0o600)
	if err != nil {
		return err
	}
	if _, err = f.Write(raw); err == nil {
		err = f.Sync()
	}
	if closeErr := f.Close(); err == nil {
		err = closeErr
	}
	return err
}
