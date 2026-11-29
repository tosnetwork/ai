package nativewallet

import (
	"bytes"
	"context"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"strings"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
	"google.golang.org/protobuf/encoding/protojson"
	"google.golang.org/protobuf/proto"
)

// DelegationDocument is one kind of off-chain delegation whose digest an
// Agent commits with DelegateAgentV1. The issuance journal, confirmation,
// controller signing, submission and finalized reconciliation are shared by
// every kind; a kind supplies only its own encoding and verifier.
type DelegationDocument interface {
	// Draft encodes the document for the finalized Agent read at issue time.
	// It must refuse an epoch other than the Agent's finalized one.
	Draft(ctx context.Context, snapshot agenttransport.Snapshot, agent *nativev1.AgentStateV1, now time.Time) ([]byte, error)
	// Bind decodes journalled bytes, checks them against the request and
	// returns what the delegation action commits.
	Bind(wire []byte) (DelegationBinding, error)
	// Recheck refuses to sign a draft the finalized Agent no longer accepts.
	Recheck(ctx context.Context, wire []byte) error
	// Committed returns nil once a fresh finalized read admits the document.
	Committed(ctx context.Context, wire []byte) error
}

// DelegationBinding is what one delegation commits on chain.
type DelegationBinding struct {
	AgentID  string
	Digest   [32]byte
	Epoch    uint64
	NotAfter uint64
	// PolicyHash is the finalized policy the document names; nil when the
	// kind binds the authorization epoch only.
	PolicyHash []byte
}

// DelegationJournal is the shared part of one issuance journal.
type DelegationJournal struct {
	Delegation []byte
	Submission json.RawMessage
	Phase      string
}

// Journal phases. "key" is the first phase: nothing is drafted yet.
const (
	PhaseKey         = "key"
	PhaseDrafted     = "drafted"
	PhasePrepared    = "prepared"
	PhaseDispatching = "dispatching"
	PhaseExpired     = "expired"
)

// DelegationRun holds the dependencies of one issuance.
type DelegationRun struct {
	Config      agenttransport.Config
	Resolver    agenttransport.FinalizedResolver
	Signer      mldsa44.Signer
	Submitter   ActionSubmitter
	Confirm     func(context.Context, Review) error
	Controllers []string
	AgentID     string
	// RequestPrefix names the submission's idempotency key family.
	RequestPrefix string
	Interval      time.Duration
	SubmitBudget  time.Duration
	// Save makes one journal state durable; it is called before every step
	// that crosses a boundary (signing, the dispatch mark).
	Save func(DelegationJournal) error
}

// ValidDelegationPhase reports whether a journal names a known phase.
func ValidDelegationPhase(phase string) bool {
	switch phase {
	case PhaseKey, PhaseDrafted, PhasePrepared, PhaseDispatching, PhaseExpired:
		return true
	}
	return false
}

// Issue runs one journalled issuance to finalized membership. Once the
// dispatch mark is durable a rerun only reconciles; it never signs or submits
// a second action, including when the first acknowledgement was lost.
func (run DelegationRun) Issue(ctx context.Context, doc DelegationDocument, j DelegationJournal) ([]byte, error) {
	if doc == nil || run.Resolver == nil || run.Signer == nil || run.Submitter == nil || run.Confirm == nil || run.Save == nil {
		return nil, errors.New("delegation issuer dependencies required")
	}
	if run.Interval < time.Millisecond || run.Interval > 30*time.Second || run.SubmitBudget < 0 || run.SubmitBudget > time.Minute {
		return nil, errors.New("invalid delegation issuer timing")
	}
	if !ValidDelegationPhase(j.Phase) {
		return nil, errors.New("invalid transport journal phase")
	}
	// An expired journal is terminal: nothing was dispatched, so a rerun must
	// neither reconcile it as in flight nor read, sign, or submit again.
	if j.Phase == PhaseExpired {
		return nil, errTransportExpired
	}
	if j.Phase == PhaseKey && (len(j.Delegation) != 0 || len(j.Submission) != 0) {
		return nil, errors.New("unexpected key-phase journal payload")
	}
	if j.Phase == PhaseKey {
		readCtx, readCancel := context.WithTimeout(ctx, 5*time.Second)
		snapshot, err := run.Resolver.ResolveFinalizedAgent(readCtx, run.AgentID)
		readCancel()
		if err != nil {
			return nil, err
		}
		agent, err := agenttransport.CheckState(run.Config.ChainPolicy, run.Config.Network, run.AgentID, snapshot.State)
		if err != nil {
			return nil, err
		}
		wire, err := doc.Draft(ctx, snapshot, agent, run.now())
		if err != nil {
			return nil, err
		}
		binding, err := doc.Bind(wire)
		if err != nil {
			return nil, err
		}
		if agent.Sequence == math.MaxUint64 {
			return nil, errors.New("Agent sequence exhausted")
		}
		nonce := make([]byte, 32)
		if _, err = rand.Read(nonce); err != nil {
			return nil, err
		}
		action := &nativev1.NativeActionV1{Protocol: nativecore.Protocol, Network: NativeTransportNetwork(run.Config.Network),
			TargetObjectId: run.AgentID, TargetContractCodeHash: snapshot.State.Reference.ContractCodeHash,
			Generation: agent.Generation, Sequence: agent.Sequence + 1, PredecessorTvmStateHash: snapshot.State.TvmStateHash,
			Nonce: nonce, Payload: &nativev1.NativeActionV1_DelegateAgent{DelegateAgent: &nativev1.DelegateAgentV1{
				DelegationDigest: "sha256:" + hex.EncodeToString(binding.Digest[:]), AuthorizationEpoch: binding.Epoch}}}
		submission, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(&nativev1.SignedNativeActionV1{Action: action})
		if err != nil {
			return nil, err
		}
		j.Delegation, j.Submission, j.Phase = wire, submission, PhaseDrafted
		if err = run.Save(j); err != nil {
			return nil, err
		}
	}
	binding, err := doc.Bind(j.Delegation)
	if err != nil {
		return nil, err
	}
	if binding.AgentID != run.AgentID {
		return nil, errors.New("transport journal key or delegation mismatch")
	}
	var signed nativev1.SignedNativeActionV1
	if err = (protojson.UnmarshalOptions{DiscardUnknown: false}).Unmarshal(j.Submission, &signed); err != nil {
		return nil, err
	}
	if err = validateDelegationSubmission(&signed, binding, run.Config.Network); err != nil {
		return nil, err
	}
	if j.Phase != PhaseDrafted && (len(signed.AuthoritySignatures) == 0 || len(signed.AuthoritySignatures) > nativecore.MaxSignatures) {
		return nil, errors.New("prepared journal has no bounded authority signatures")
	}
	if len(signed.CounterpartySignatures) != 0 || !run.Config.ChainPolicy.AcceptsRegistry(signed.Action.TargetContractCodeHash) {
		return nil, errors.New("unexpected transport journal authority or registry")
	}
	if j.Phase == PhaseDrafted {
		if err = doc.Recheck(ctx, j.Delegation); err != nil {
			return nil, err
		}
		review, built, err := ReviewAction(signed.Action)
		if err != nil {
			return nil, err
		}
		if err = run.Confirm(ctx, review); err != nil {
			return nil, err
		}
		if expiredAt(run.now(), binding.NotAfter) {
			return nil, run.refuseExpired(j)
		}
		if err = run.checkAction(ctx, signed.Action, binding); err != nil {
			return nil, err
		}
		signatures, err := Sign(ctx, run.Signer, built, run.Controllers)
		if err != nil {
			return nil, err
		}
		signed.AuthoritySignatures = signatures
		encoded, err := (protojson.MarshalOptions{UseProtoNames: true}).Marshal(&signed)
		if err != nil {
			return nil, err
		}
		j.Submission, j.Phase = encoded, PhasePrepared
		if err = run.Save(j); err != nil {
			return nil, err
		}
	}

	if j.Phase == PhasePrepared {
		if expiredAt(run.now(), binding.NotAfter) {
			return nil, run.refuseExpired(j)
		}
		if err = run.checkAction(ctx, signed.Action, binding); err != nil {
			return nil, err
		}
		// The finalized read above can outlast a short delegation. Check again
		// immediately before the dispatch mark so relay fees are never spent on
		// a delegation that can no longer be used.
		if expiredAt(run.now(), binding.NotAfter) {
			return nil, run.refuseExpired(j)
		}
		// The marker makes every rerun reconcile only, so cross it only while the
		// call after it can still be made. Short of that, the phase stays
		// "prepared" and nothing was sent: a rerun dispatches normally.
		if err = transportSubmitReady(ctx, run.SubmitBudget); err != nil {
			return nil, err
		}
		// Persist before crossing the existing relay action boundary. A crash here
		// is intentionally ambiguous, and a retry may only reconcile.
		j.Phase = PhaseDispatching
		if err = run.Save(j); err != nil {
			return nil, err
		}
		built, err := nativecore.BuildAction(signed.Action)
		if err != nil {
			return nil, err
		}
		deadline, ok := ctx.Deadline()
		if !ok {
			return nil, errors.New("transport submission deadline required")
		}
		requestID := run.RequestPrefix + "-" + strings.TrimPrefix(built.HashString, "tvm-cell-sha256:")
		if _, err = run.Submitter.SubmitNativeAction(ctx, &nativev1.SubmitNativeActionRequest{Submission: &signed,
			Context: &nativev1.RequestContext{RequestId: requestID, IdempotencyKey: requestID, CallerId: run.AgentID,
				DeadlineUnixMillis: deadline.UnixMilli()}}); err != nil {
			return nil, errors.New("delegation outcome unknown; keep this journal and rerun to reconcile")
		}
	}

	for {
		// Never trust a relay acknowledgement: only a fresh finalized read
		// that admits the document ends the operation.
		if err = doc.Committed(ctx, j.Delegation); err == nil {
			return bytes.Clone(j.Delegation), nil
		}
		timer := time.NewTimer(run.Interval)
		select {
		case <-ctx.Done():
			timer.Stop()
			return nil, fmt.Errorf("delegation not confirmed; keep the journal and rerun: %w", ctx.Err())
		case <-timer.C:
		}
	}
}

func (run DelegationRun) now() time.Time {
	if run.Config.Clock != nil {
		return run.Config.Clock.Now()
	}
	return time.Now()
}

// refuseExpired records a pre-dispatch expiry so that a rerun reports the
// refusal instead of treating the operation as in flight. If the record
// cannot be written the journal stays prepared, and a rerun refuses again on
// its own expiry check.
func (run DelegationRun) refuseExpired(j DelegationJournal) error {
	j.Phase = PhaseExpired
	if err := run.Save(j); err != nil {
		return errors.Join(errTransportExpired, err)
	}
	return errTransportExpired
}

func (run DelegationRun) checkAction(ctx context.Context, action *nativev1.NativeActionV1, binding DelegationBinding) error {
	readCtx, cancel := context.WithTimeout(ctx, 5*time.Second)
	defer cancel()
	snapshot, err := run.Resolver.ResolveFinalizedAgent(readCtx, action.TargetObjectId)
	if err != nil {
		return err
	}
	agent, err := agenttransport.CheckState(run.Config.ChainPolicy, run.Config.Network, action.TargetObjectId, snapshot.State)
	if err != nil {
		return err
	}
	if snapshot.CurrentEpoch == nil || *snapshot.CurrentEpoch != binding.Epoch ||
		snapshot.EpochCheckpoint != snapshot.State.Reference.FinalizedCheckpoint {
		return errors.New("transport delegation action epoch differs from the finalized checkpoint")
	}
	if binding.PolicyHash != nil {
		policy, err := nativecore.PolicyCell(agent.Policy)
		if err != nil {
			return err
		}
		if !bytes.Equal(policy.Hash(), binding.PolicyHash) {
			return errors.New("transport delegation action policy changed")
		}
	}
	return CheckDelegationAction(action, snapshot.State)
}

func expiredAt(now time.Time, notAfter uint64) bool {
	return now.Unix() < 0 || uint64(now.Unix()) >= notAfter
}

func validateDelegationSubmission(s *nativev1.SignedNativeActionV1, binding DelegationBinding, network *nativev1.NetworkDomain) error {
	if s.Action == nil || !proto.Equal(s.Action.Network, NativeTransportNetwork(network)) || s.Action.TargetObjectId != binding.AgentID ||
		s.Action.GetDelegateAgent() == nil || s.Action.GetDelegateAgent().DelegationDigest != "sha256:"+hex.EncodeToString(binding.Digest[:]) ||
		s.Action.GetDelegateAgent().AuthorizationEpoch != binding.Epoch {
		return errors.New("journal action differs from transport delegation")
	}
	_, err := nativecore.BuildAction(s.Action)
	return err
}
