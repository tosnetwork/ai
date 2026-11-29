package nativewallet

import (
	"errors"
	"os"
	"path/filepath"
	"strings"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/internal/jsonstrict"
	"github.com/tosnetwork/ai/protocol/internal/osguard"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/toschain"
)

// RegistryConfig is the owner-private network, finalized-read and relay
// configuration that delegation issuance reads (tos-service-wallet's
// --transport-config and --registry-config file).
type RegistryConfig struct {
	Network                *nativev1.NetworkDomain `json:"network"`
	RPC                    []string                `json:"rpc"`
	Quorum                 int                     `json:"quorum"`
	RegistryCodeBOC        string                  `json:"registry_code_boc_base64"`
	RegistryCodeHash       string                  `json:"registry_code_hash"`
	MinFinalizedCheckpoint uint64                  `json:"min_finalized_checkpoint"`
	RelayURL               string                  `json:"relay_url"`
	InsecureRelay          bool                    `json:"insecure_relay"`
}

// RegistryLocator adapts a native locator to the transport account locator.
type RegistryLocator struct{ Locator *nativecore.Locator }

func (l RegistryLocator) Locate(code, id string) (string, error) {
	if code != l.Locator.CodeHash {
		return "", errors.New("unrecognized registry code")
	}
	found, err := l.Locator.Locate(id)
	return found.Address, err
}

// ChainPolicy is the finalized registry state this configuration accepts.
func (c RegistryConfig) ChainPolicy(locator *nativecore.Locator) agenttransport.ChainPolicy {
	return agenttransport.ChainPolicy{RegistryCodeHashes: []string{c.RegistryCodeHash},
		MinFinalizedCheckpoint: c.MinFinalizedCheckpoint, Locator: RegistryLocator{locator}}
}

// LoadRegistryConfig reads a strict, bounded, owner-private configuration.
func LoadRegistryConfig(path string) (RegistryConfig, error) {
	var config RegistryConfig
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return config, errors.New("transport config must be an absolute clean path")
	}
	info, err := os.Lstat(path)
	if err != nil || !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 || !osguard.CurrentUserOwns(info) || info.Size() > 1<<20 {
		return config, errors.New("transport config must be a bounded owner-private regular file")
	}
	raw, err := os.ReadFile(path)
	if err != nil {
		return config, err
	}
	err = jsonstrict.Decode(raw, &config)
	return config, err
}

// OpenRegistry opens the strict-majority finalized Registry v2 reader of an
// approved test network, with its checkpoint at checkpointPath.
func OpenRegistry(config RegistryConfig, checkpointPath string) (*toschain.SimplifiedNativeResolver, *nativecore.Locator, error) {
	if err := agenttransport.ValidateApprovedTestNetwork(config.Network); err != nil {
		return nil, nil, err
	}
	if config.RegistryCodeHash != nativecore.RegistryV2CodeHash {
		return nil, nil, errors.New("wallet requires the Registry v2 code hash")
	}
	locator, err := nativecore.NewLocator(NativeTransportNetwork(config.Network), 0, config.RegistryCodeBOC, config.RegistryCodeHash)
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
