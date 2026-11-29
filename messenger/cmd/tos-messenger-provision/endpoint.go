package main

import (
	"bufio"
	"context"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strconv"
	"strings"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/securefile"
	"github.com/tosnetwork/ai/messenger/pkg/admission"
	"github.com/tosnetwork/ai/messenger/pkg/directory"
	"github.com/tosnetwork/ai/messenger/pkg/identity"
	"github.com/tosnetwork/ai/messenger/pkg/provision"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44"
	"github.com/tosnetwork/ai/protocol/pkg/nativeclient"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
)

type namesFlag []string

func (p *namesFlag) String() string { return strings.Join(*p, ",") }
func (p *namesFlag) Set(value string) error {
	*p = append(*p, value)
	return nil
}

type tosctlOptions struct{ binary, pin, config string }

// endpointConfirm reviews one action and the delegation it commits.
type endpointConfirm = func(context.Context, nativewallet.Review, identity.Delegation) error

// endpointIssueCall runs one issuance; tests replace the chain and custody.
type endpointIssueCall func(ctx context.Context, config nativewallet.RegistryConfig, directory string,
	request provision.EndpointRequest, tosctl tosctlOptions, confirm endpointConfirm) ([]byte, error)

// delegationReview is what the reviewer reads next to the action: every
// field of the delegation whose digest the action commits.
type delegationReview struct {
	Digest                 string   `json:"delegation_digest"`
	AgentID                string   `json:"agent_id"`
	AuthorizationEpoch     uint64   `json:"authorization_epoch"`
	EndpointID             string   `json:"messaging_endpoint_id"`
	EndpointPublicKey      string   `json:"messaging_identity_public_key_hex"`
	ADNLID                 string   `json:"adnl_id,omitempty"`
	ProtocolVersions       []uint32 `json:"allowed_protocol_versions"`
	EventClasses           []string `json:"allowed_outbound_event_classes"`
	NotBeforeUnix          uint64   `json:"not_before_unix"`
	ExpiresAtUnix          uint64   `json:"expires_at_unix"`
	MaxSessionSeconds      uint64   `json:"maximum_session_lifetime_seconds"`
	DescriptorPolicyDigest string   `json:"contact_descriptor_policy_digest"`
	InboxPolicyDigest      string   `json:"inbox_admission_policy_digest"`
}

func reviewOf(d identity.Delegation) (delegationReview, error) {
	digest, err := identity.Digest(d)
	if err != nil {
		return delegationReview{}, err
	}
	return delegationReview{Digest: digest, AgentID: d.AgentID, AuthorizationEpoch: d.AuthorizationEpoch,
		EndpointID: d.EndpointID, EndpointPublicKey: hex.EncodeToString(d.IdentityPublicKey), ADNLID: d.ADNLID,
		ProtocolVersions: d.AllowedProtocolVersions, EventClasses: d.AllowedOutboundEventClasses,
		NotBeforeUnix: d.NotBeforeUnix, ExpiresAtUnix: d.ExpiresAtUnix, MaxSessionSeconds: d.MaximumSessionLifetimeSeconds,
		DescriptorPolicyDigest: d.ContactDescriptorPolicyDigest, InboxPolicyDigest: d.InboxAdmissionPolicyDigest}, nil
}

// endpointCommand commits one Messaging Endpoint delegation. Like
// tos-service-wallet transport-delegate it reviews the complete action,
// requires its full hash (typed, or --action-hash), journals every step and
// writes the delegation only after a finalized read admits its digest.
func endpointCommand(ctx context.Context, args []string, input io.Reader, output, review io.Writer, issue endpointIssueCall) error {
	set := commandFlags("endpoint-delegate")
	set.SetOutput(review)
	configPath := set.String("transport-config", "", "owner-private network/registry/read/gateway JSON (the tos-service-wallet --transport-config file)")
	journal := set.String("journal", "", "absolute owner-private operation directory; reuse it after a crash")
	agent := set.String("agent", "", "Agent identifier")
	epoch := set.Uint64("authorization-epoch", 0, "positive current finalized authorization epoch")
	endpointKey := set.String("endpoint-public-key", "", "Endpoint public key printed by tos-endpoint-signer keygen")
	adnlID := set.String("adnl-id", "", "ADNL ID the descriptor advertises (adnl-keygen); required for relay publication")
	versionsText := set.String("protocol-versions", "", "comma-separated messaging protocol versions, for example 1")
	classesText := set.String("event-classes", "", "comma-separated outbound event classes this Endpoint may send")
	lifetime := set.Uint64("lifetime-seconds", 7*86400, "delegation lifetime, at most 31536000 seconds")
	session := set.Uint64("max-session-seconds", 86400, "longest session, 60 s to 30 days and within the lifetime")
	policyPath := set.String("descriptor-policy", "", "the descriptor policy JSON the publication operator config names")
	inboxRule := set.String("inbox-rule", "", "the daemon's admission.rule (open or allow-list)")
	inboxUnknown := set.String("inbox-unknown", "", "the daemon's admission.unknown (allow lists only)")
	actionHash := set.String("action-hash", "", "reviewed journal-bound action hash; confirms without reading stdin")
	delegationOut := set.String("delegation-out", "", "new owner-private raw delegation file, written only after finalization")
	binary := set.String("tosctl", "", "pinned tosctl custody helper")
	pin := set.String("tosctl-sha256", "", "tosctl SHA-256")
	walletConfig := set.String("tosctl-config", "", "tosctl configuration path")
	timeout := set.Duration("timeout", 10*time.Minute, "overall operation timeout, at most 30m")
	var controllers namesFlag
	set.Var(&controllers, "authority-controller", "delegation-purpose controller; repeat for multisig")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 || *timeout <= 0 || *timeout > 30*time.Minute {
		return errors.New("invalid endpoint-delegate limits")
	}
	specified := map[string]bool{}
	set.Visit(func(f *flag.Flag) { specified[f.Name] = true })
	if specified["action-hash"] && *actionHash == "" {
		return errors.New("--action-hash must name the complete reviewed action hash")
	}
	if *delegationOut == "" {
		return errors.New("--delegation-out names the new delegation file")
	}
	if err := securefile.CheckNew(*delegationOut); err != nil {
		return fmt.Errorf("--delegation-out: %w", err)
	}
	versions, err := parseVersions(*versionsText)
	if err != nil {
		return err
	}
	classes, err := parseClasses(*classesText)
	if err != nil {
		return err
	}
	policyDigest, err := descriptorPolicyDigest(*policyPath)
	if err != nil {
		return err
	}
	inboxDigest, err := (admission.InboxPolicyDocument{Rule: admission.InboxRule(*inboxRule),
		Unknown: admission.UnknownSenderRule(*inboxUnknown)}).Digest()
	if err != nil {
		return fmt.Errorf("inbox policy: %w", err)
	}
	config, err := nativewallet.LoadRegistryConfig(*configPath)
	if err != nil {
		return err
	}
	if err := agenttransport.ValidateApprovedTestNetwork(config.Network); err != nil {
		return err
	}
	request := provision.EndpointRequest{AgentID: *agent, Epoch: *epoch, EndpointPublicKey: *endpointKey, ADNLID: *adnlID,
		ProtocolVersions: versions, EventClasses: classes, Lifetime: *lifetime, MaxSessionSeconds: *session,
		DescriptorPolicyDigest: policyDigest, InboxPolicyDigest: inboxDigest, Controllers: controllers}
	if err := request.Validate(config.Network); err != nil {
		return err
	}
	if !filepath.IsAbs(*journal) || filepath.Clean(*journal) != *journal {
		return errors.New("--journal must be an absolute clean path")
	}
	ctx, cancel := context.WithTimeout(ctx, *timeout)
	defer cancel()
	confirm := func(ctx context.Context, r nativewallet.Review, d identity.Delegation) error {
		committed, err := reviewOf(d)
		if err != nil {
			return err
		}
		raw, err := json.MarshalIndent(struct {
			Action     nativewallet.Review `json:"action"`
			Delegation delegationReview    `json:"delegation"`
		}{r, committed}, "", "  ")
		if err != nil {
			return err
		}
		if _, err = fmt.Fprintf(review, "%s\n", raw); err != nil {
			return err
		}
		if specified["action-hash"] {
			if *actionHash != r.ActionHash {
				return errors.New("--action-hash does not match the journalled action; review it again")
			}
			return ctx.Err()
		}
		if _, err = fmt.Fprint(review, "Type the complete action hash to sign: "); err != nil {
			return err
		}
		return confirmHash(ctx, input, r.ActionHash)
	}
	wire, err := issue(ctx, config, *journal, request, tosctlOptions{*binary, *pin, *walletConfig}, confirm)
	if err != nil {
		return err
	}
	delegation, err := identity.DecodeJSON(wire)
	if err != nil {
		return err
	}
	digest, err := identity.Digest(delegation)
	if err != nil {
		return err
	}
	if err := securefile.WriteNew(*delegationOut, wire); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(struct {
		Version          string `json:"version"`
		AgentID          string `json:"agent_id"`
		EndpointID       string `json:"endpoint_id"`
		Digest           string `json:"delegation_digest"`
		ExpiresAtUnix    uint64 `json:"expires_at_unix"`
		DelegationOutput string `json:"delegation_path"`
	}{"tos-messaging-endpoint-delegation-result.v1", delegation.AgentID, delegation.EndpointID, digest,
		delegation.ExpiresAtUnix, *delegationOut})
}

func issueEndpoint(ctx context.Context, config nativewallet.RegistryConfig, journal string, request provision.EndpointRequest,
	tosctl tosctlOptions, confirm endpointConfirm) ([]byte, error) {
	if err := os.MkdirAll(journal, 0o700); err != nil {
		return nil, err
	}
	resolver, locator, err := nativewallet.OpenRegistry(config, filepath.Join(journal, "registry.checkpoint"))
	if err != nil {
		return nil, err
	}
	registry, err := agenttransport.NewRegistryResolver(config.Network, resolver)
	if err != nil {
		return nil, err
	}
	// The vault URL carries custody credentials, so it comes from the
	// environment tosctl itself reads rather than from a flag.
	signer, err := mldsa44.NewTosctl(mldsa44.TosctlConfig{Binary: tosctl.binary, SHA256: tosctl.pin, ConfigPath: tosctl.config,
		VaultURL: os.Getenv("VAULT_URL")})
	if err != nil {
		return nil, err
	}
	gateway, err := nativeclient.New(nativeclient.Config{BaseURL: config.RelayURL, BearerToken: os.Getenv("TOS_SERVICE_RELAY_TOKEN"),
		Insecure: config.InsecureRelay})
	if err != nil {
		return nil, err
	}
	defer gateway.Close()
	issuer := provision.EndpointIssuer{Config: agenttransport.Config{Network: config.Network, ChainPolicy: config.ChainPolicy(locator)},
		Resolver: registry, Signer: signer, Submitter: gateway, Confirm: confirm}
	return issuer.IssueEndpoint(ctx, journal, request)
}

func parseVersions(text string) ([]uint32, error) {
	if text == "" {
		return nil, errors.New("--protocol-versions names at least one messaging protocol version")
	}
	var versions []uint32
	for _, part := range strings.Split(text, ",") {
		value, err := strconv.ParseUint(part, 10, 32)
		if err != nil || value == 0 || strconv.FormatUint(value, 10) != part {
			return nil, errors.New("--protocol-versions must list positive integers")
		}
		versions = append(versions, uint32(value))
	}
	sort.Slice(versions, func(i, j int) bool { return versions[i] < versions[j] })
	for i := 1; i < len(versions); i++ {
		if versions[i] == versions[i-1] {
			return nil, errors.New("--protocol-versions repeats a version")
		}
	}
	return versions, nil
}

func parseClasses(text string) ([]string, error) {
	if text == "" {
		return nil, errors.New("--event-classes names at least one outbound event class: a delegation that may send nothing has no purpose")
	}
	classes := strings.Split(text, ",")
	sort.Strings(classes)
	for i := 1; i < len(classes); i++ {
		if classes[i] == classes[i-1] {
			return nil, errors.New("--event-classes repeats a class")
		}
	}
	return classes, nil
}

func descriptorPolicyDigest(path string) (string, error) {
	if path == "" {
		return "", errors.New("--descriptor-policy names the descriptor policy file")
	}
	raw, err := securefile.ReadBoundedRegular(path, directory.MaxDescriptorPolicyWireBytes)
	if err != nil {
		return "", fmt.Errorf("descriptor policy: %w", err)
	}
	policy, err := directory.DecodeDescriptorPolicyJSON(raw)
	if err != nil {
		return "", fmt.Errorf("descriptor policy: %w", err)
	}
	return policy.Digest()
}

// confirmHash reads one bounded line and compares it with the action hash.
func confirmHash(ctx context.Context, input io.Reader, expected string) error {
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
			result <- errors.New("confirmation line exceeds 256 bytes")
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
