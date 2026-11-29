package main

import (
	"bufio"
	"context"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/internal/jsonstrict"
	"github.com/tosnetwork/ai/protocol/internal/osguard"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44"
	"github.com/tosnetwork/ai/protocol/pkg/nativeclient"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
	"github.com/tosnetwork/ai/protocol/pkg/toschain"
)

type transportConfig struct {
	Network                *nativev1.NetworkDomain `json:"network"`
	RPC                    []string                `json:"rpc"`
	Quorum                 int                     `json:"quorum"`
	RegistryCodeBOC        string                  `json:"registry_code_boc_base64"`
	RegistryCodeHash       string                  `json:"registry_code_hash"`
	MinFinalizedCheckpoint uint64                  `json:"min_finalized_checkpoint"`
	RelayURL               string                  `json:"relay_url"`
	InsecureRelay          bool                    `json:"insecure_relay"`
}
type transportLocator struct{ locator *nativecore.Locator }

func (l transportLocator) Locate(code, id string) (string, error) {
	if code != l.locator.CodeHash {
		return "", errors.New("unrecognized registry code")
	}
	found, err := l.locator.Locate(id)
	return found.Address, err
}

type transportIssueOptions struct{ binary, pin, walletConfig, vaultBinary, vaultPin string }
type transportIssueCall func(context.Context, transportConfig, string, nativewallet.TransportRequest, transportIssueOptions, func(context.Context, nativewallet.Review) error) (nativewallet.TransportResult, error)

func transportCommand(ctx context.Context, args []string, input io.Reader, output, reviewOutput io.Writer) error {
	return transportCommandWith(ctx, args, input, output, reviewOutput, issueTransport)
}
func transportCommandWith(ctx context.Context, args []string, input io.Reader, output, reviewOutput io.Writer, issue transportIssueCall) error {
	set := flag.NewFlagSet("transport-delegate", flag.ContinueOnError)
	set.SetOutput(reviewOutput)
	configPath := set.String("transport-config", "", "owner-private network/registry/read/relay JSON configuration")
	directory := set.String("journal", "", "absolute owner-private operation directory; reuse it after a crash")
	agent := set.String("agent", "", "Agent identifier")
	key := set.String("key-name", "", "vault-key mode: operation label; exclusive with supplied public key")
	public := set.String("transport-public-key", "", "supplied public-key mode: 64 lowercase hex digits; never the seed")
	actionHash := set.String("action-hash", "", "reviewed journal-bound action hash; confirms without reading stdin")
	delegationOut := set.String("delegation-out", "", "new owner-private raw delegation file, written only after finalization")
	epoch := set.Uint64("authorization-epoch", 0, "positive current finalized authorization epoch")
	purposesText := set.String("purposes", "7", "relay,hints for services; relay,hints,direct or mask 1..7")
	lifetime := set.Uint64("lifetime-seconds", 86400, "delegation lifetime, at most 31536000 seconds")
	credential := set.Uint64("max-credential-seconds", 21600, "credential lifetime, at most 604800 seconds")
	binary := set.String("tosctl", "", "pinned tosctl custody helper")
	pin := set.String("tosctl-sha256", "", "tosctl SHA-256")
	walletConfig := set.String("tosctl-config", "", "tosctl configuration path")
	vaultBinary := set.String("vault-helper", "", "pinned secrets-vault-cli executable sharing VAULT_URL")
	vaultPin := set.String("vault-helper-sha256", "", "vault helper SHA-256")
	timeout := set.Duration("timeout", 10*time.Minute, "overall operation timeout, at most 30m")
	var controllers namesFlag
	set.Var(&controllers, "authority-controller", "delegation-purpose controller; repeat for multisig")
	if err := set.Parse(args); err != nil {
		return err
	}
	purposes, purposeErr := parseTransportPurposes(*purposesText)
	if set.NArg() != 0 || purposeErr != nil || *credential == 0 || *credential > agenttransport.MaxCredentialSeconds || *timeout <= 0 || *timeout > 30*time.Minute {
		return errors.New("invalid transport command limits")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	var config transportConfig
	if err := loadTransportConfig(*configPath, &config); err != nil {
		return err
	}
	if err := agenttransport.ValidateApprovedTestNetwork(config.Network); err != nil {
		return err
	}
	if config.RegistryCodeHash != nativecore.RegistryV2CodeHash {
		return errors.New("transport wallet requires the Registry v2 code hash")
	}
	if *epoch == 0 {
		return errors.New("transport wallet requires a positive current authorization epoch")
	}
	specified := map[string]bool{}
	set.Visit(func(f *flag.Flag) { specified[f.Name] = true })
	if specified["action-hash"] && *actionHash == "" {
		return errors.New("--action-hash must name the complete reviewed action hash")
	}
	if specified["key-name"] == specified["transport-public-key"] || specified["key-name"] && *key == "" || specified["transport-public-key"] && *public == "" {
		return errors.New("select exactly one of --key-name or --transport-public-key")
	}
	if *public != "" {
		if _, err := transportPublicKey(*public); err != nil {
			return err
		}
		if specified["vault-helper"] || specified["vault-helper-sha256"] {
			return errors.New("supplied public key cannot select transport vault custody")
		}
	}
	if *delegationOut != "" {
		if err := transportOutputDestination(*delegationOut); err != nil {
			return err
		}
	}
	if err := makeTransportDirectory(*directory); err != nil {
		return err
	}
	confirm := func(ctx context.Context, review nativewallet.Review) error {
		raw, err := json.MarshalIndent(review, "", "  ")
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(reviewOutput, "%s\n", raw); err != nil {
			return err
		}
		if specified["action-hash"] {
			if *actionHash != review.ActionHash {
				return errors.New("--action-hash does not match the journalled action; review it again")
			}
			return ctx.Err()
		}
		if _, err = fmt.Fprint(reviewOutput, "Type the complete action hash to sign: "); err != nil {
			return err
		}
		return confirmTransportHash(ctx, input, review.ActionHash)
	}
	result, err := issue(ctx, config, *directory, nativewallet.TransportRequest{AgentID: *agent, KeyName: *key, TransportPublicKey: *public, Epoch: *epoch, Purposes: purposes, Lifetime: *lifetime, CredentialLifetime: uint32(*credential), Controllers: controllers}, transportIssueOptions{*binary, *pin, *walletConfig, *vaultBinary, *vaultPin}, confirm)
	if err != nil {
		return err
	}
	if *delegationOut != "" {
		if _, err = agenttransport.DecodeDelegation(result.Delegation); err != nil {
			return err
		}
		if err = writeTransportMaterial(*delegationOut, result.Delegation, materialIO()); err != nil {
			return err
		}
	}

	digest, err := agenttransport.DelegationDigest(result.Delegation)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(struct {
		Version    string `json:"version"`
		Delegation string `json:"delegation_base64"`
		Digest     string `json:"delegation_digest"`
		KeyName    string `json:"key_name,omitempty"`
	}{"tos-service-transport-delegation.v1", base64.StdEncoding.EncodeToString(result.Delegation), "sha256:" + hex.EncodeToString(digest[:]), result.VaultKeyName})
}

func parseTransportPurposes(value string) (agenttransport.Purpose, error) {
	if n, err := strconv.ParseUint(value, 10, 8); err == nil && n > 0 && n <= 7 {
		return agenttransport.Purpose(n), nil
	}
	var result agenttransport.Purpose
	for _, part := range strings.Split(value, ",") {
		var purpose agenttransport.Purpose
		switch part {
		case "relay":
			purpose = agenttransport.Relay
		case "hints":
			purpose = agenttransport.Hints
		case "direct":
			purpose = agenttransport.Direct
		default:
			return 0, errors.New("unknown transport purpose")
		}
		if result&purpose != 0 {
			return 0, errors.New("duplicate transport purpose")
		}
		result |= purpose
	}
	return result, nil
}
func issueTransport(ctx context.Context, config transportConfig, directory string, request nativewallet.TransportRequest, options transportIssueOptions, confirm func(context.Context, nativewallet.Review) error) (nativewallet.TransportResult, error) {
	resolver, locator, err := openWalletRegistry(config, filepath.Join(directory, "registry.checkpoint"))
	if err != nil {
		return nativewallet.TransportResult{}, err
	}
	registry, err := agenttransport.NewRegistryResolver(config.Network, resolver)
	if err != nil {
		return nativewallet.TransportResult{}, err
	}
	signer, err := mldsa44.NewTosctl(mldsa44.TosctlConfig{Binary: options.binary, SHA256: options.pin, ConfigPath: options.walletConfig, VaultURL: os.Getenv("VAULT_URL")})
	if err != nil {
		return nativewallet.TransportResult{}, err
	}
	var keys nativewallet.TransportKeys
	if request.TransportPublicKey == "" {
		keys, err = signer.TransportKeys(options.vaultBinary, options.vaultPin)
		if err != nil {
			return nativewallet.TransportResult{}, err
		}
	}
	relay, err := nativeclient.New(nativeclient.Config{BaseURL: config.RelayURL, BearerToken: os.Getenv("TOS_SERVICE_RELAY_TOKEN"), Insecure: config.InsecureRelay})
	if err != nil {
		return nativewallet.TransportResult{}, err
	}
	defer relay.Close()
	issuer := nativewallet.TransportIssuer{Config: agenttransport.Config{Network: config.Network, ChainPolicy: agenttransport.ChainPolicy{RegistryCodeHashes: []string{config.RegistryCodeHash}, MinFinalizedCheckpoint: config.MinFinalizedCheckpoint, Locator: transportLocator{locator}}}, Resolver: registry, Keys: keys, Signer: signer, Submitter: relay, Confirm: confirm}
	return issuer.IssueTransport(ctx, directory, request)
}

func openWalletRegistry(config transportConfig, checkpointPath string) (*toschain.SimplifiedNativeResolver, *nativecore.Locator, error) {
	if err := agenttransport.ValidateApprovedTestNetwork(config.Network); err != nil {
		return nil, nil, err
	}
	if config.RegistryCodeHash != nativecore.RegistryV2CodeHash {
		return nil, nil, errors.New("wallet requires the Registry v2 code hash")
	}
	locator, err := nativecore.NewLocator(nativewallet.NativeTransportNetwork(config.Network), 0, config.RegistryCodeBOC, config.RegistryCodeHash)
	if err != nil {
		return nil, nil, err
	}
	idText := strings.TrimPrefix(config.Network.NetworkId, "tos:global-id:")
	if idText != "2" && idText != "3" {
		return nil, nil, agenttransport.ErrUnapprovedNetwork
	}
	var globalID int32 = 2
	if idText == "3" {
		globalID = 3
	}
	adapter, err := toschain.New(toschain.Config{Network: config.Network.NetworkId, Endpoints: config.RPC, Quorum: config.Quorum, PinnedNetworkDomain: &toschain.PinnedNetworkDomain{NetworkID: config.Network.NetworkId, GlobalID: globalID, ZeroStateRootHash: "sha256:" + config.Network.GenesisRootHash, ZeroStateFileHash: "sha256:" + config.Network.GenesisFileHash, WorkchainID: 0}})
	if err != nil {
		return nil, nil, err
	}
	resolver, err := toschain.NewSimplifiedNativeResolver(adapter, locator, checkpointPath)
	if err != nil {
		return nil, nil, err
	}
	return resolver, locator, nil
}

func loadTransportConfig(path string, config *transportConfig) error {
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("transport config must be an absolute clean path")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !osguard.CurrentUserOwns(info) || info.Size() > 1<<20 {
		return errors.New("transport config must be a bounded owner-private regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return err
	}
	return jsonstrict.Decode(raw, config)
}
func makeTransportDirectory(path string) error {
	// The issuer validates permissions again while acquiring the operation lock.
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return errors.New("journal must be an absolute clean path")
	}
	if err := os.MkdirAll(path, 0o700); err != nil {
		return err
	}
	info, err := os.Lstat(path)
	if err != nil || !info.IsDir() || info.Mode()&os.ModeSymlink != 0 || info.Mode().Perm()&0o077 != 0 || !osguard.CurrentUserOwns(info) {
		return errors.New("journal must be an owner-private directory")
	}
	return nil
}

// The command makes one prompt, then exits on cancellation. The buffered
// result lets a reader finish without blocking after the command times out.
func confirmTransportHash(ctx context.Context, input io.Reader, expected string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	result := make(chan error, 1)
	go func() {
		line, err := bufio.NewReader(io.LimitReader(input, 257)).ReadString('\n')
		if err != nil && !errors.Is(err, io.EOF) {
			result <- err
			return
		}
		if len(line) > 256 {
			result <- errors.New("transport confirmation line exceeds 256 bytes")
			return
		}
		result <- nativewallet.ConfirmHash(bufio.NewReader(strings.NewReader(line)), expected)
	}()
	select {
	case err := <-result:
		return err
	case <-ctx.Done():
		return ctx.Err()
	}
}
