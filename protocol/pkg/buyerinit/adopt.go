package buyerinit

import (
	"errors"
	"fmt"
	"os"
	"reflect"
	"sort"
)

// ExistingInput supplies the immutable provisioning inputs of an existing buyer.
// Missing files are a fresh init; unreadable or malformed files never are.
func ExistingInput(path string) (Input, bool, error) {
	raw, err := readPrivateFile(path, MaxAgentConfigBytes)
	if errors.Is(err, os.ErrNotExist) {
		return Input{}, false, nil
	}
	if err != nil {
		return Input{}, false, err
	}
	c, err := DecodeAgentConfig(raw)
	if err != nil {
		return Input{}, false, err
	}
	if c.BuyerAgentID == "" {
		return Input{}, false, errors.New("existing config has no buyer Agent")
	}
	quorum := c.Quorum
	if quorum == 0 {
		quorum = len(c.Endpoints)/2 + 1
	}
	return Input{ConfigPath: path, StateDir: c.StateDir, SocketDir: c.SocketDir, ClientUID: c.ClientUID,
		NetworkLabel: c.Network.NetworkID, GlobalConfig: c.GlobalConfig, Endpoints: c.Endpoints, Quorum: quorum,
		RegistryCodeFile: c.RegistryCodeFile, ActorCodeHash: c.ActorCodeHash, ManifestDir: c.ManifestDir,
		TOSCTLBinary: c.Tosctl.Binary, TOSCTLSHA256: c.Tosctl.SHA256, TOSCTLConfig: c.Tosctl.ConfigPath,
		Wallet: c.Tosctl.Wallet, Controller: c.Tosctl.Controller, Relays: c.Relays, RelayCAFile: c.RelayCAFile,
		RelayDirectories: c.RelayDirectories, TransportDelegationFile: c.TransportDelegationFile, TransportSeedFile: c.TransportSeedFile,
		Budget: c.Budget, GatewayURL: c.GatewayURL, GatewayCAFile: c.GatewayCAFile, GatewayTokenFile: c.GatewayTokenFile, CatalogDir: c.CatalogDir}, true, nil
}

func effectiveDirectories(in Input, relays []string) []string {
	dirs := in.RelayDirectories
	if len(dirs) == 0 {
		dirs = relays
	}
	result := append([]string(nil), dirs...)
	sort.Strings(result)
	return result
}

// adoptExisting changes carriage only, never builds, signs or sends a financial
// or registry message. The existing identity is rechecked at finalized state.
func (r *run) adoptExisting(c AgentConfig, relays []string) (*Report, error) {
	in := r.in
	original, _, err := ExistingInput(in.ConfigPath)
	if err != nil {
		return r.report, err
	}
	expected := in
	expected.Relays, expected.RelayCAFile = original.Relays, original.RelayCAFile
	expected.RelayDirectories = original.RelayDirectories
	expected.TransportDelegationFile, expected.TransportSeedFile = original.TransportDelegationFile, original.TransportSeedFile
	// Old configs did not record the global-config path; only its verified
	// network identity is authoritative during their first transport adoption.
	if original.GlobalConfig == "" {
		expected.GlobalConfig = ""
	}
	if !reflect.DeepEqual(expected, original) {
		return r.report, fmt.Errorf("%w: existing buyer init is transport-only", ErrInputChanged)
	}
	domain, err := r.env.Custody.Domain(r.ctx)
	if err != nil {
		return r.report, err
	}
	if domain.NetworkLabel != c.Network.NetworkID || domain.GenesisRootHash != c.Network.GenesisRootHash || domain.GenesisFileHash != c.Network.GenesisFileHash || domain.CodeHash != c.RegistryCodeHash {
		return r.report, ErrInputChanged
	}
	if err = r.checkEndpoints(); err != nil {
		return r.report, err
	}
	wallet, err := r.env.Custody.Wallet(r.ctx, in.Wallet, false)
	if err != nil {
		return r.report, err
	}
	controller, err := r.env.Custody.Controller(r.ctx, in.Controller)
	if err != nil {
		return r.report, err
	}
	if wallet.Address != c.BuyerWallet || controller.Text() != c.PacketControllerKeyID {
		return r.report, ErrInputChanged
	}
	identity := Identity{NetworkID: c.Network.NetworkID, GenesisRootHash: c.Network.GenesisRootHash, GenesisFileHash: c.Network.GenesisFileHash, RegistryCodeHash: c.RegistryCodeHash, Wallet: in.Wallet, WalletAddress: wallet.Address, Controller: in.Controller, ControllerKeyID: controller.Text()}
	if r.journal.registered() && (r.journal.Identity != identity || r.journal.Registration != nil && r.journal.Registration.AgentID != c.BuyerAgentID) {
		return r.report, ErrInputChanged
	}
	session, err := r.begin()
	if err != nil {
		return r.report, err
	}
	found, err := r.agentEffect(c.BuyerAgentID, controller.Text())(session)
	if err != nil {
		return r.report, err
	}
	if !found {
		return r.report, errors.New("existing buyer Agent is absent from finalized state")
	}
	c.Relays, c.RelayDirectories, c.RelayCAFile = relays, effectiveDirectories(in, relays), in.RelayCAFile
	c.TransportDelegationFile, c.TransportSeedFile = in.TransportDelegationFile, in.TransportSeedFile
	if c.GlobalConfig == "" {
		c.GlobalConfig = in.GlobalConfig
	}
	r.report.AgentID = c.BuyerAgentID
	if !r.apply {
		r.note("config.write", StatusPlanned, "update only the existing buyer transport configuration")
		return r.report, nil
	}
	if err = writeAgentConfig(in.ConfigPath, c); err != nil {
		return r.report, err
	}
	r.report.Complete = true
	r.note("agent.register", StatusAlready, "existing finalized Agent adopted without signing or sending")
	r.note("wallet.select", StatusAlready, "existing wallet retained")
	r.note("config.write", StatusDone, "transport updated; financial configuration and journals retained")
	return r.report, nil
}
