// Package provision issues the Messaging Endpoint delegation of one
// tos-messengerd installation. The document is the existing
// tos.messaging.endpoint-delegation.v3 (messenger/pkg/identity); its digest is
// committed with the registry's DelegateAgentV1 action through the same
// journalled issuance the transport delegation uses
// (protocol/pkg/nativewallet), so one operation is drafted, confirmed by its
// full action hash, signed by the Agent's delegation controllers, dispatched
// once and reconciled only against finalized state.
package provision

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"os"
	"path/filepath"
	"strings"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/canon"
	"github.com/tosnetwork/ai/messenger/pkg/identity"
	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
	"google.golang.org/protobuf/proto"
)

// JournalVersion names the endpoint issuance journal.
const JournalVersion = "tos-messaging-endpoint-delegation-operation.v1"

// JournalFile is the journal's name inside the operation directory.
const JournalFile = "endpoint.json"

// EndpointRequest is everything one Endpoint delegation commits that is not
// read from finalized state or the clock. It is journalled, and a rerun with
// a different request is refused.
type EndpointRequest struct {
	AgentID           string `json:"agent_id"`
	Epoch             uint64 `json:"authorization_epoch"`
	EndpointPublicKey string `json:"endpoint_public_key"`
	// ADNLID is the route a relay-only descriptor advertises; the relay
	// publication mode requires one.
	ADNLID                 string   `json:"adnl_id,omitempty"`
	ProtocolVersions       []uint32 `json:"allowed_protocol_versions"`
	EventClasses           []string `json:"allowed_outbound_event_classes"`
	Lifetime               uint64   `json:"lifetime_seconds"`
	MaxSessionSeconds      uint64   `json:"maximum_session_lifetime_seconds"`
	DescriptorPolicyDigest string   `json:"contact_descriptor_policy_digest"`
	InboxPolicyDigest      string   `json:"inbox_admission_policy_digest"`
	Controllers            []string `json:"controllers"`
}

// EndpointIssuer commits one Endpoint delegation.
type EndpointIssuer struct {
	Config    agenttransport.Config
	Resolver  agenttransport.FinalizedResolver
	Signer    mldsa44.Signer
	Submitter nativewallet.ActionSubmitter
	// Confirm is the full-action-hash confirmation, called before signing
	// with the action and the exact journalled delegation whose digest the
	// action commits, so the reviewer sees what is being committed.
	Confirm      func(context.Context, nativewallet.Review, identity.Delegation) error
	PollInterval time.Duration
	SubmitBudget time.Duration
}

type endpointRecord struct {
	Version        string                  `json:"version"`
	Request        EndpointRequest         `json:"request"`
	Network        *nativev1.NetworkDomain `json:"network"`
	RegistryHashes []string                `json:"registry_hashes"`
	Delegation     []byte                  `json:"delegation,omitempty"`
	Submission     json.RawMessage         `json:"submission,omitempty"`
	Phase          string                  `json:"phase"`
}

// Validate refuses a request that could not produce a valid delegation,
// before any journal, read or signature.
func (r EndpointRequest) Validate(network *nativev1.NetworkDomain) error {
	if r.Epoch == 0 {
		return errors.New("endpoint delegation requires a positive current authorization epoch")
	}
	if len(r.Controllers) == 0 || len(r.Controllers) > nativecore.MaxSignatures {
		return errors.New("endpoint delegation needs one to the Registry's maximum of authority controllers")
	}
	if len(r.EventClasses) == 0 {
		return errors.New("endpoint delegation must name at least one outbound event class")
	}
	if r.Lifetime == 0 || r.Lifetime > identity.MaxDelegationLifetimeSeconds {
		return errors.New("endpoint delegation lifetime is outside its bound")
	}
	_, err := r.delegation(network, time.Unix(1, 0))
	return err
}

// delegation builds the document this request commits at issue time now.
func (r EndpointRequest) delegation(network *nativev1.NetworkDomain, now time.Time) (identity.Delegation, error) {
	key, err := EndpointPublicKey(r.EndpointPublicKey)
	if err != nil {
		return identity.Delegation{}, err
	}
	if now.Unix() <= 0 || uint64(now.Unix()) > math.MaxUint64-r.Lifetime {
		return identity.Delegation{}, errors.New("invalid endpoint issuance clock")
	}
	endpointID, err := identity.DeriveEndpointID(network, r.AgentID, key)
	if err != nil {
		return identity.Delegation{}, err
	}
	d := identity.Delegation{Network: proto.Clone(network).(*nativev1.NetworkDomain), AgentID: r.AgentID,
		AuthorizationEpoch: r.Epoch, EndpointID: endpointID, IdentityPublicKey: key, ADNLID: r.ADNLID,
		AllowedProtocolVersions: append([]uint32(nil), r.ProtocolVersions...), AllowedOutboundEventClasses: append([]string(nil), r.EventClasses...),
		NotBeforeUnix: uint64(now.Unix()), ExpiresAtUnix: uint64(now.Unix()) + r.Lifetime,
		MaximumSessionLifetimeSeconds: r.MaxSessionSeconds, ContactDescriptorPolicyDigest: r.DescriptorPolicyDigest,
		InboxAdmissionPolicyDigest: r.InboxPolicyDigest}
	if err := identity.Validate(d); err != nil {
		return identity.Delegation{}, err
	}
	return d, nil
}

// EndpointPublicKey decodes 64 lowercase hex digits of a nonzero key.
func EndpointPublicKey(value string) (ed25519.PublicKey, error) {
	raw, err := hex.DecodeString(value)
	if err != nil || len(raw) != ed25519.PublicKeySize || value != hex.EncodeToString(raw) || bytes.Equal(raw, make([]byte, ed25519.PublicKeySize)) {
		return nil, errors.New("Endpoint public key must be 64 lowercase hex digits of a nonzero key")
	}
	return ed25519.PublicKey(raw), nil
}

// IssueEndpoint holds the journal lock throughout and returns the exact
// delegation bytes once a fresh finalized read admits their digest.
func (w *EndpointIssuer) IssueEndpoint(ctx context.Context, directory string, request EndpointRequest) ([]byte, error) {
	if ctx == nil || w == nil || w.Resolver == nil || w.Signer == nil || w.Submitter == nil || w.Confirm == nil {
		return nil, errors.New("endpoint issuer dependencies required")
	}
	ctx, cancel := context.WithTimeout(ctx, 30*time.Minute)
	defer cancel()
	interval := w.PollInterval
	if interval == 0 {
		interval = time.Second
	}
	budget := w.SubmitBudget
	if budget == 0 {
		budget = nativewallet.DefaultTransportSubmitBudget
	}
	if err := agenttransport.ValidateApprovedTestNetwork(w.Config.Network); err != nil {
		return nil, err
	}
	if err := request.Validate(w.Config.Network); err != nil {
		return nil, err
	}
	release, err := nativewallet.LockDelegationJournal(directory)
	if err != nil {
		return nil, err
	}
	defer release()
	path := filepath.Join(directory, JournalFile)
	record := endpointRecord{Version: JournalVersion, Request: request, Network: w.Config.Network,
		RegistryHashes: w.Config.ChainPolicy.RegistryCodeHashes, Phase: nativewallet.PhaseKey}
	raw, err := nativewallet.ReadDelegationJournal(path)
	switch {
	case err == nil:
		var stored endpointRecord
		decoder := json.NewDecoder(bytes.NewReader(raw))
		decoder.DisallowUnknownFields()
		if err := decoder.Decode(&stored); err != nil {
			return nil, errors.New("invalid endpoint operation journal")
		}
		expected, err := json.Marshal(request)
		if err != nil {
			return nil, fmt.Errorf("encode the endpoint request: %w", err)
		}
		actual, err := json.Marshal(stored.Request)
		if err != nil {
			return nil, fmt.Errorf("encode the journalled endpoint request: %w", err)
		}
		if stored.Version != JournalVersion || !bytes.Equal(expected, actual) || !proto.Equal(stored.Network, w.Config.Network) ||
			strings.Join(stored.RegistryHashes, ",") != strings.Join(w.Config.ChainPolicy.RegistryCodeHashes, ",") {
			return nil, errors.New("endpoint journal belongs to another request or network")
		}
		record = stored
	case errors.Is(err, os.ErrNotExist):
		if err := saveEndpoint(path, record); err != nil {
			return nil, err
		}
	default:
		return nil, err
	}
	doc := endpointDocument{config: w.Config, resolver: w.Resolver, request: request}
	// The run saves the draft before it asks for confirmation, so the record
	// holds the exact delegation the reviewed action commits.
	confirm := func(ctx context.Context, review nativewallet.Review) error {
		delegation, err := identity.DecodeJSON(record.Delegation)
		if err != nil {
			return fmt.Errorf("decode the journalled endpoint delegation: %w", err)
		}
		return w.Confirm(ctx, review, delegation)
	}
	run := nativewallet.DelegationRun{Config: w.Config, Resolver: w.Resolver, Signer: w.Signer, Submitter: w.Submitter,
		Confirm: confirm, Controllers: request.Controllers, AgentID: request.AgentID, RequestPrefix: "endpoint",
		Interval: interval, SubmitBudget: budget, Save: func(j nativewallet.DelegationJournal) error {
			record.Delegation, record.Submission, record.Phase = j.Delegation, j.Submission, j.Phase
			return saveEndpoint(path, record)
		}}
	return run.Issue(ctx, doc, nativewallet.DelegationJournal{Delegation: record.Delegation, Submission: record.Submission, Phase: record.Phase})
}

func saveEndpoint(path string, record endpointRecord) error {
	raw, err := json.Marshal(record)
	if err != nil {
		return err
	}
	return nativewallet.WriteDelegationJournal(path, raw)
}

// endpointDocument is the Messaging Endpoint delegation kind.
type endpointDocument struct {
	config   agenttransport.Config
	resolver agenttransport.FinalizedResolver
	request  EndpointRequest
}

func (e endpointDocument) Draft(ctx context.Context, snapshot agenttransport.Snapshot, _ *nativev1.AgentStateV1, now time.Time) ([]byte, error) {
	d, err := e.request.delegation(e.config.Network, now)
	if err != nil {
		return nil, err
	}
	// The builder reads the Agent itself and refuses any epoch but the
	// finalized one; it reads the snapshot the run already holds.
	return identity.BuildDelegation(snapshotResolver{snapshot}, e.config.ChainPolicy, d)
}

func (e endpointDocument) Bind(wire []byte) (nativewallet.DelegationBinding, error) {
	d, err := identity.DecodeJSON(wire)
	if err != nil {
		return nativewallet.DelegationBinding{}, err
	}
	canonical, err := identity.EncodeJSON(d)
	if err != nil || !bytes.Equal(canonical, wire) {
		return nativewallet.DelegationBinding{}, errors.New("journalled endpoint delegation is not canonical")
	}
	expected, err := e.request.delegation(e.config.Network, time.Unix(int64(d.NotBeforeUnix), 0))
	if err != nil {
		return nativewallet.DelegationBinding{}, err
	}
	want, err := identity.EncodeJSON(expected)
	if err != nil {
		return nativewallet.DelegationBinding{}, fmt.Errorf("encode the requested endpoint delegation: %w", err)
	}
	if !bytes.Equal(want, wire) {
		return nativewallet.DelegationBinding{}, errors.New("endpoint journal key or delegation mismatch")
	}
	digest, err := identity.Digest(d)
	if err != nil {
		return nativewallet.DelegationBinding{}, err
	}
	raw, err := hex.DecodeString(strings.TrimPrefix(digest, "sha256:"))
	if err != nil || len(raw) != 32 || !canon.ValidDigest(digest) {
		return nativewallet.DelegationBinding{}, errors.New("invalid endpoint delegation digest")
	}
	return nativewallet.DelegationBinding{AgentID: d.AgentID, Digest: [32]byte(raw), Epoch: d.AuthorizationEpoch,
		NotAfter: d.ExpiresAtUnix}, nil
}

func (e endpointDocument) Recheck(ctx context.Context, wire []byte) error {
	d, err := identity.DecodeJSON(wire)
	if err != nil {
		return err
	}
	_, err = identity.BuildDelegation(finalizedResolver{ctx, e.resolver}, e.config.ChainPolicy, d)
	return err
}

func (e endpointDocument) Committed(ctx context.Context, wire []byte) error {
	now := time.Now()
	if e.config.Clock != nil {
		now = e.config.Clock.Now()
	}
	_, err := identity.Verify(finalizedResolver{ctx, e.resolver}, e.config.Network, e.config.ChainPolicy, wire, now)
	return err
}

// snapshotResolver answers the one Agent read the run already made.
type snapshotResolver struct{ snapshot agenttransport.Snapshot }

func (s snapshotResolver) ResolveAgent(agentID string) (*nativev1.NativeStateV1, bool, error) {
	if s.snapshot.State == nil || s.snapshot.State.GetAgent().GetAgentId() != agentID {
		return nil, false, nil
	}
	return s.snapshot.State, true, nil
}

// finalizedResolver makes a fresh bounded finalized read.
type finalizedResolver struct {
	ctx      context.Context
	resolver agenttransport.FinalizedResolver
}

func (f finalizedResolver) ResolveAgent(agentID string) (*nativev1.NativeStateV1, bool, error) {
	ctx, cancel := context.WithTimeout(f.ctx, 5*time.Second)
	defer cancel()
	snapshot, err := f.resolver.ResolveFinalizedAgent(ctx, agentID)
	if err != nil {
		return nil, false, err
	}
	if snapshot.State == nil {
		return nil, false, nil
	}
	return snapshot.State, true, nil
}
