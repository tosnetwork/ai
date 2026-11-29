package main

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
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/ids"
	"github.com/tosnetwork/ai/messenger/pkg/admission"
	"github.com/tosnetwork/ai/messenger/pkg/directory"
	"github.com/tosnetwork/ai/messenger/pkg/identity"
	"github.com/tosnetwork/ai/messenger/pkg/provision"
	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
	"github.com/tosnetwork/tosutils-go/adnl/keys"
	"github.com/tosnetwork/tosutils-go/tl"
)

var testNetwork = &nativev1.NetworkDomain{NetworkId: "tos:global-id:3",
	GenesisRootHash: "65735247a371030abe811aeac0afe357301ce90e161450d26f88b4beb5b4c366",
	GenesisFileHash: "c3860fe196a2a1b5e4e74a9cf9448624a353ce68a8c4c5f6413347586d688769"}

const testAgent = "agent_1111111111111111111111111111111111111111111111111111111111111111"

func privateDir(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	return directory
}

type endpointFixture struct {
	dir, config, policy, out string
	key                      ed25519.PublicKey
}

func newEndpointFixture(t *testing.T) endpointFixture {
	t.Helper()
	dir := privateDir(t)
	f := endpointFixture{dir: dir, config: filepath.Join(dir, "transport.json"), policy: filepath.Join(dir, "policy.json"),
		out: filepath.Join(dir, "delegation.json"),
		key: ed25519.NewKeyFromSeed(bytes.Repeat([]byte{5}, 32)).Public().(ed25519.PublicKey)}
	config, _ := json.Marshal(nativewallet.RegistryConfig{Network: testNetwork, RPC: []string{"http://127.0.0.1:1"}, Quorum: 1,
		RegistryCodeHash: nativecore.RegistryV2CodeHash, RelayURL: "http://127.0.0.1:2"})
	if err := os.WriteFile(f.config, config, 0o600); err != nil {
		t.Fatal(err)
	}
	policy, err := directory.EncodeDescriptorPolicyJSON(directory.DescriptorPolicy{MaxEnvelopeBytes: 65536,
		MaxLifetimeSeconds: 86400, RequireADNL: true})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(f.policy, policy, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}

func (f endpointFixture) args(extra ...string) []string {
	return append([]string{"-transport-config", f.config, "-journal", filepath.Join(f.dir, "journal"), "-agent", testAgent,
		"-authorization-epoch", "1", "-endpoint-public-key", hex.EncodeToString(f.key),
		"-adnl-id", "adnl:" + strings.Repeat("2e", 32), "-protocol-versions", "1", "-event-classes", "text,message.text",
		"-descriptor-policy", f.policy, "-inbox-rule", "allow-list", "-inbox-unknown", "invite-or-hold",
		"-delegation-out", f.out, "-authority-controller", "owner", "-action-hash", "tvm-cell-sha256:" + strings.Repeat("a", 64)}, extra...)
}

// fakeIssue stands in for the chain: it builds the delegation the request
// commits, checks the confirmation, and returns its bytes as finalized.
func fakeIssue(calls *int, last *provision.EndpointRequest) endpointIssueCall {
	return func(ctx context.Context, config nativewallet.RegistryConfig, _ string, r provision.EndpointRequest, _ tosctlOptions,
		confirm endpointConfirm) ([]byte, error) {
		*calls++
		*last = r
		key, err := provision.EndpointPublicKey(r.EndpointPublicKey)
		if err != nil {
			return nil, err
		}
		endpointID, err := identity.DeriveEndpointID(config.Network, r.AgentID, key)
		if err != nil {
			return nil, err
		}
		d := identity.Delegation{Network: config.Network, AgentID: r.AgentID, AuthorizationEpoch: r.Epoch,
			EndpointID: endpointID, IdentityPublicKey: key, ADNLID: r.ADNLID, AllowedProtocolVersions: r.ProtocolVersions,
			AllowedOutboundEventClasses: r.EventClasses, NotBeforeUnix: 1_800_000_000, ExpiresAtUnix: 1_800_000_000 + r.Lifetime,
			MaximumSessionLifetimeSeconds: r.MaxSessionSeconds, ContactDescriptorPolicyDigest: r.DescriptorPolicyDigest,
			InboxAdmissionPolicyDigest: r.InboxPolicyDigest}
		if err := confirm(ctx, nativewallet.Review{ActionHash: "tvm-cell-sha256:" + strings.Repeat("a", 64)}, d); err != nil {
			return nil, err
		}
		return identity.EncodeJSON(d)
	}
}

func TestEndpointDelegateWritesTheFinalizedBytes(t *testing.T) {
	f := newEndpointFixture(t)
	var calls int
	var request provision.EndpointRequest
	var output, review bytes.Buffer
	if err := endpointCommand(context.Background(), f.args(), strings.NewReader(""), &output, &review, fakeIssue(&calls, &request)); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(f.out)
	if err != nil {
		t.Fatal(err)
	}
	d, err := identity.DecodeJSON(raw)
	if err != nil {
		t.Fatal(err)
	}
	// The review shows what the digest commits next to the action.
	var shown struct {
		Action     nativewallet.Review `json:"action"`
		Delegation delegationReview    `json:"delegation"`
	}
	if err := json.NewDecoder(bytes.NewReader(review.Bytes())).Decode(&shown); err != nil {
		t.Fatalf("review output: %v", err)
	}
	wantDigest, _ := identity.Digest(d)
	if shown.Delegation.Digest != wantDigest || shown.Delegation.EndpointPublicKey != hex.EncodeToString(f.key) ||
		shown.Delegation.ADNLID != d.ADNLID || len(shown.Delegation.EventClasses) != 2 ||
		shown.Delegation.DescriptorPolicyDigest != d.ContactDescriptorPolicyDigest ||
		shown.Delegation.InboxPolicyDigest != d.InboxAdmissionPolicyDigest || shown.Action.ActionHash == "" {
		t.Fatalf("the review does not show the committed delegation: %+v", shown)
	}
	if canonical, _ := identity.EncodeJSON(d); !bytes.Equal(canonical, raw) {
		t.Fatal("the delegation file is not the exact canonical bytes")
	}
	info, _ := os.Stat(f.out)
	if info.Mode().Perm() != 0o600 {
		t.Fatalf("delegation mode %v", info.Mode())
	}
	// The command commits the digests of the inputs the daemon later
	// checks: the descriptor policy file and the inbox rule.
	policyRaw, _ := os.ReadFile(f.policy)
	policy, _ := directory.DecodeDescriptorPolicyJSON(policyRaw)
	policyDigest, _ := policy.Digest()
	inboxDigest, _ := admission.InboxPolicyDocument{Rule: admission.RuleAllowList, Unknown: admission.InviteOrAskOwner}.Digest()
	if d.ContactDescriptorPolicyDigest != policyDigest || d.InboxAdmissionPolicyDigest != inboxDigest {
		t.Fatal("the delegation does not commit the configured policies")
	}
	if strings.Join(request.EventClasses, ",") != "message.text,text" {
		t.Fatalf("event classes were not put in canonical order: %v", request.EventClasses)
	}
	var printed struct {
		EndpointID string `json:"endpoint_id"`
		Digest     string `json:"delegation_digest"`
	}
	if err := json.Unmarshal(output.Bytes(), &printed); err != nil {
		t.Fatal(err)
	}
	digest, _ := identity.Digest(d)
	if printed.EndpointID != d.EndpointID || printed.Digest != digest {
		t.Fatalf("printed result %s", output.String())
	}
}

func TestEndpointDelegateRefusals(t *testing.T) {
	cases := map[string]struct {
		mutate func(f endpointFixture, args []string) []string
		// issued reports whether the refusal may come only after issuance
		// started (the action hash is checked by the confirmation).
		issued bool
	}{
		"existing output path": {mutate: func(f endpointFixture, args []string) []string {
			if err := os.WriteFile(f.out, []byte("keep"), 0o600); err != nil {
				panic(err)
			}
			return args
		}},
		"missing purpose": {mutate: func(_ endpointFixture, args []string) []string { return replace(args, "-event-classes", "") }},
		"zero epoch":      {mutate: func(_ endpointFixture, args []string) []string { return replace(args, "-authorization-epoch", "0") }},
		"wrong Agent text": {mutate: func(_ endpointFixture, args []string) []string {
			return replace(args, "-agent", "agent_xyz")
		}},
		"no controller": {mutate: func(_ endpointFixture, args []string) []string { return drop(args, "-authority-controller") }},
		"open inbox with unknown rule": {mutate: func(_ endpointFixture, args []string) []string {
			return replace(args, "-inbox-rule", "open")
		}},
		"unknown network": {mutate: func(f endpointFixture, args []string) []string {
			network := &nativev1.NetworkDomain{NetworkId: "tos:global-id:9", GenesisRootHash: strings.Repeat("a", 64), GenesisFileHash: strings.Repeat("b", 64)}
			config, _ := json.Marshal(nativewallet.RegistryConfig{Network: network, RegistryCodeHash: nativecore.RegistryV2CodeHash})
			if err := os.WriteFile(f.config, config, 0o600); err != nil {
				panic(err)
			}
			return args
		}},
		"another action hash": {issued: true, mutate: func(_ endpointFixture, args []string) []string {
			return replace(args, "-action-hash", "tvm-cell-sha256:"+strings.Repeat("b", 64))
		}},
	}
	for name, test := range cases {
		f := newEndpointFixture(t)
		args := test.mutate(f, f.args())
		var calls int
		var request provision.EndpointRequest
		err := endpointCommand(context.Background(), args, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}, fakeIssue(&calls, &request))
		if err == nil {
			t.Fatalf("%s: accepted", name)
		}
		if !test.issued && calls != 0 {
			t.Fatalf("%s: issuance started before the refusal", name)
		}
		if raw, readErr := os.ReadFile(f.out); name != "existing output path" && !errors.Is(readErr, os.ErrNotExist) {
			t.Fatalf("%s: a delegation file was written", name)
		} else if name == "existing output path" && string(raw) != "keep" {
			t.Fatal("the existing output changed")
		}
	}
}

func replace(args []string, flag, value string) []string {
	result := append([]string(nil), args...)
	for i := range result {
		if result[i] == flag {
			result[i+1] = value
		}
	}
	return result
}

func drop(args []string, flag string) []string {
	var result []string
	for i := 0; i < len(args); i++ {
		if args[i] == flag {
			i++
			continue
		}
		result = append(result, args[i])
	}
	return result
}

func TestDeviceIDIsFreshAndWellFormed(t *testing.T) {
	var first, second bytes.Buffer
	if err := deviceIDCommand(nil, bytes.NewReader(bytes.Repeat([]byte{1}, 32)), &first); err != nil {
		t.Fatal(err)
	}
	if err := deviceIDCommand(nil, bytes.NewReader(bytes.Repeat([]byte{2}, 32)), &second); err != nil {
		t.Fatal(err)
	}
	var a, b struct {
		DeviceID string `json:"device_id"`
	}
	if json.Unmarshal(first.Bytes(), &a) != nil || json.Unmarshal(second.Bytes(), &b) != nil ||
		!ids.Device.MatchString(a.DeviceID) || a.DeviceID == b.DeviceID {
		t.Fatalf("device IDs %q %q", a.DeviceID, b.DeviceID)
	}
	if err := deviceIDCommand(nil, bytes.NewReader([]byte{1}), &bytes.Buffer{}); err == nil {
		t.Fatal("short entropy produced a device ID")
	}
}

func TestADNLKeygenPrintsTheKeyID(t *testing.T) {
	dir := privateDir(t)
	path := filepath.Join(dir, "adnl.seed")
	var output bytes.Buffer
	seed := bytes.Repeat([]byte{3}, 32)
	if err := adnlKeygenCommand([]string{"-key-out", path}, bytes.NewReader(seed), &output); err != nil {
		t.Fatal(err)
	}
	stored, err := os.ReadFile(path)
	if err != nil || !bytes.Equal(stored, seed) {
		t.Fatal("the seed file does not hold the seed")
	}
	id, _ := tl.Hash(keys.PublicKeyED25519{Key: ed25519.NewKeyFromSeed(seed).Public().(ed25519.PublicKey)})
	var printed struct {
		ADNLID string `json:"adnl_id"`
	}
	if err := json.Unmarshal(output.Bytes(), &printed); err != nil || printed.ADNLID != "adnl:"+hex.EncodeToString(id) ||
		!identity.ADNLPattern.MatchString(printed.ADNLID) {
		t.Fatalf("printed %s", output.String())
	}
	if err := adnlKeygenCommand([]string{"-key-out", path}, bytes.NewReader(seed), &bytes.Buffer{}); err == nil {
		t.Fatal("an existing ADNL seed was overwritten")
	}
}

func TestRunRefusesUnknownCommands(t *testing.T) {
	ctx, cancel := context.WithTimeout(context.Background(), time.Second)
	defer cancel()
	if err := run(ctx, []string{"keygen"}, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("an unknown command ran")
	}
	if err := run(ctx, nil, strings.NewReader(""), &bytes.Buffer{}, &bytes.Buffer{}); err == nil {
		t.Fatal("no command ran")
	}
}
