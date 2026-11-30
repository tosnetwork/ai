package daemon

import (
	"bytes"
	"context"
	"fmt"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/admission"
	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
	"github.com/tosnetwork/ai/messenger/pkg/fault"
	"github.com/tosnetwork/ai/messenger/pkg/identity"
	"github.com/tosnetwork/ai/messenger/pkg/transport"
)

// backlogScene is a sender A and a recipient B on one clock, B holding
// first contacts from unknown senders for its owner.
type backlogScene struct {
	t    *testing.T
	now  time.Time
	a, b *relayNode
	ids  []string
	next int
}

func newBacklogScene(t *testing.T) *backlogScene {
	t.Helper()
	s := &backlogScene{t: t, now: time.Unix(1_900_000_000, 0)}
	hold := func(config *Config) {
		config.Admission.Rule = admission.RuleAllowList
		config.Admission.Unknown = admission.AskTheOwner
	}
	nodes := newRelayNodesWith(t, s.now, hold, [2]string{"2", "4"}, [2]string{"7", "9"})
	s.a, s.b = nodes[0], nodes[1]
	clock := func() time.Time { return s.now }
	s.a.d.now, s.b.d.now = clock, clock
	importContact(t, s.a, s.b)
	return s
}

// send queues n texts from A to B.
func (s *backlogScene) send(n int) []string {
	s.t.Helper()
	ids := make([]string, 0, n)
	for range n {
		result, err := s.a.d.SendDirectMessage(context.Background(), s.b.d.config.AgentID, "text/plain; charset=utf-8",
			fmt.Sprintf("message %d", s.next), fmt.Sprintf("idem_%064x", s.next),
			uint64(s.now.Add(7*24*time.Hour).Unix()))
		if err != nil {
			s.t.Fatal(err)
		}
		s.next++
		ids = append(ids, result.EventID)
	}
	s.ids = append(s.ids, ids...)
	return ids
}

// sweep runs A's sweep and, when B is online, hands B every carried frame as
// its relay would and returns B's signed acks to A. It returns how many
// copies A deposited.
func (s *backlogScene) sweep(online bool) int {
	s.t.Helper()
	if _, err := s.a.d.dispatch.Sweep(context.Background(), 0); err != nil {
		s.t.Fatal(err)
	}
	frames := s.a.carrier.take()
	if !online {
		return len(frames)
	}
	for _, f := range frames {
		answer := s.b.d.relay.Deliver(context.Background(), s.a.d.config.AgentID, f.frame)
		if answer.Result != transport.ResultAck {
			s.t.Fatalf("recipient answered %+v", answer)
		}
		if applied := s.a.d.relay.DeliveryAck(context.Background(), s.b.d.config.AgentID, ackFrameOf(s.t, answer)); applied.Result != transport.ResultApplied {
			s.t.Fatalf("ack: %+v", applied)
		}
	}
	return len(frames)
}

func (s *backlogScene) state(eventID string) eventlog.Delivery {
	s.t.Helper()
	return copyState(s.t, s.a, eventID, s.b.d.config.EndpointID, s.b.d.config.DeviceID)
}

// inFlight is A's count of envelopes to B that a relay may still hold.
func (s *backlogScene) inFlight() int {
	s.t.Helper()
	index, err := s.a.d.relay.buildIndex(s.now)
	if err != nil {
		s.t.Fatal(err)
	}
	return index.envelopes[s.b.d.config.AgentID]
}

// admitSender puts A on B's known roster, as the owner editing its config and
// restarting does: B's admission gate is rebuilt from the new policy.
func (s *backlogScene) admitSender() {
	s.t.Helper()
	d := s.b.d
	d.config.Admission.KnownAgentIDs = []string{s.a.d.config.AgentID}
	policy, err := d.config.AdmissionPolicy()
	if err != nil {
		s.t.Fatal(err)
	}
	localRaw, _ := identity.EncodeJSON(d.prekeys.planner.delegation)
	roomMLS, err := d.journal.OpenRoomMLS()
	if err != nil {
		s.t.Fatal(err)
	}
	gate, err := admission.New(admission.Config{Network: d.config.Network(), Chain: d.discovery.chain,
		Resolver: d.discovery.resolver, Journal: d.journal, Devices: d.discovery.devices, Policy: policy,
		RoomMLS: roomMLS, MaxClockSkewSeconds: d.config.Admission.MaxClockSkewSeconds, LocalDelegationJSON: localRaw,
		LocalAgentID: d.config.AgentID, LocalEndpointID: d.config.EndpointID, Now: d.clock,
		InstallSalt: bytes.Repeat([]byte{0x5a}, admission.MinInstallSaltBytes)})
	if err != nil {
		s.t.Fatal(err)
	}
	d.admission = gate
}

// fillHoldQuota sends B the per-sender number of first contacts it holds for
// its owner; each is acknowledged held, which settles it at A.
func (s *backlogScene) fillHoldQuota() {
	s.t.Helper()
	held := s.send(eventlog.DefaultMaxPendingPerSender)
	if n := s.sweep(true); n != len(held) {
		s.t.Fatalf("deposited %d of %d", n, len(held))
	}
	for _, id := range held {
		if state := s.state(id); state.State != eventlog.StateDelivered || state.RecipientOutcome != eventlog.RecipientHeld {
			s.t.Fatalf("a first contact inside the hold quota: %+v", state)
		}
	}
}

// A recipient whose hold quota for the sender is full answers every further
// copy with a signed quota-exceeded rejection and relay-acknowledges it. Those
// copies must not keep filling the sender's per-peer in-flight cap: before
// the fix they counted as stored for the 24 h retention window, their own
// retries were deferred by the cap they filled, and the backlog stayed
// rate-limited after the recipient admitted the sender. Now the refused
// copies leave the count, retry on their backoff, and once the recipient puts
// the sender on its roster the refused copies and 41 new messages drain
// within a few sweeps.
func TestRefusedCopiesStopBlockingThePeerCapAndTheBacklogDrains(t *testing.T) {
	s := newBacklogScene(t)
	s.fillHoldQuota()
	refused := s.send(MaxRelayPeerEnvelopes)
	if n := s.sweep(true); n != MaxRelayPeerEnvelopes {
		t.Fatalf("deposited %d of %d", n, MaxRelayPeerEnvelopes)
	}
	for _, id := range refused {
		state := s.state(id)
		if state.State != eventlog.StatePending || state.LastCode != fault.CodeQuotaExceeded ||
			state.Generation != 1 || state.RejectedGeneration != 1 {
			t.Fatalf("a copy past the hold quota: %+v", state)
		}
	}
	// The recipient relay-acknowledged all 24: none counts against the cap.
	if n := s.inFlight(); n != 0 {
		t.Errorf("refused copies still count %d envelopes in flight", n)
	}
	// The owner puts the sender on the roster; the sender queues 41 more.
	s.admitSender()
	fresh := s.send(41)
	start := s.now
	for round := 0; round < 10 && s.undelivered() > 0; round++ {
		s.now = s.now.Add(relayCapRetry + time.Second)
		s.sweep(true)
	}
	if left := s.undelivered(); left != 0 {
		t.Fatalf("%d copies still undelivered %v after the recipient admitted the sender", left, s.now.Sub(start))
	}
	if took := s.now.Sub(start); took > 3*time.Minute {
		t.Fatalf("the backlog took %v to drain", took)
	}
	for _, id := range append(refused, fresh...) {
		if state := s.state(id); state.RecipientOutcome != eventlog.RecipientAccepted {
			t.Fatalf("copy after admission: %+v", state)
		}
	}
}

func (s *backlogScene) undelivered() int {
	s.t.Helper()
	left := 0
	for _, id := range s.ids {
		if s.state(id).State != eventlog.StateDelivered {
			left++
		}
	}
	return left
}

// refuseOne fills B's hold quota, sends one more copy, deposits it with B
// offline and returns it with B's signed answer, not yet applied at A.
func (s *backlogScene) refuseOne() (string, []byte) {
	s.t.Helper()
	s.fillHoldQuota()
	id := s.send(1)[0]
	if _, err := s.a.d.dispatch.Sweep(context.Background(), 0); err != nil {
		s.t.Fatal(err)
	}
	frames := s.a.carrier.take()
	if len(frames) != 1 {
		s.t.Fatalf("deposited %d", len(frames))
	}
	answer := s.b.d.relay.Deliver(context.Background(), s.a.d.config.AgentID, frames[0].frame)
	return id, ackFrameOf(s.t, answer)
}

func (s *backlogScene) applyAck(ack []byte) {
	s.t.Helper()
	if applied := s.a.d.relay.DeliveryAck(context.Background(), s.b.d.config.AgentID, ack); applied.Result != transport.ResultApplied {
		s.t.Fatalf("ack: %+v", applied)
	}
}

// A signed rejection names the ciphertext, which every generation shares,
// not the generation. A rejection signed before the latest generation was
// deposited, whether it arrives late or a relay replays it, answers only the
// earlier generation: the latest still counts while a relay may hold it.
func TestARejectionAnswersOnlyGenerationsDepositedBeforeIt(t *testing.T) {
	t.Run("late ack", func(t *testing.T) {
		s := newBacklogScene(t)
		id, ack := s.refuseOne()
		// The answer to generation 1 is delayed past the re-deposit of
		// generation 2.
		s.now = s.now.Add(MinRelayRedepositInterval + time.Minute)
		if n := s.sweep(false); n != 1 {
			t.Fatalf("re-deposit: %d", n)
		}
		if state := s.state(id); state.State != eventlog.StateCarried || state.Generation != 2 {
			t.Fatalf("before the late ack: %+v", state)
		}
		s.applyAck(ack)
		if state := s.state(id); state.Generation != 2 || state.RejectedGeneration != 1 {
			t.Fatalf("after the late ack: %+v", state)
		}
		if n := s.inFlight(); n != 1 {
			t.Fatalf("a late rejection of generation 1 left %d in flight, want generation 2 counted", n)
		}
	})
	t.Run("replayed ack", func(t *testing.T) {
		s := newBacklogScene(t)
		id, ack := s.refuseOne()
		s.applyAck(ack)
		if state := s.state(id); state.State != eventlog.StatePending || state.RejectedGeneration != 1 || s.inFlight() != 0 {
			t.Fatalf("after the rejection: %+v, %d in flight", state, s.inFlight())
		}
		// The retry waits out the ack skew, then deposits generation 2. It
		// counts once: the answered generation 1 is not counted beside it.
		s.now = s.now.Add(eventlog.RelayAckDepositSkew)
		if n := s.sweep(false); n != 0 {
			t.Fatalf("retried %d inside the ack skew", n)
		}
		s.now = s.now.Add(2 * time.Second)
		if n := s.sweep(false); n != 1 {
			t.Fatalf("retry: %d", n)
		}
		if state := s.state(id); state.State != eventlog.StateCarried || state.Generation != 2 {
			t.Fatalf("after the retry: %+v", state)
		}
		if n := s.inFlight(); n != 1 {
			t.Fatalf("a re-deposit after a rejection counts %d, want 1", n)
		}
		// A relay replays the old signed ack after generation 2 was
		// deposited: generation 2 keeps counting.
		s.now = s.now.Add(time.Minute)
		s.applyAck(ack)
		if state := s.state(id); state.Generation != 2 || state.RejectedGeneration != 1 {
			t.Fatalf("after the replay: %+v", state)
		}
		if n := s.inFlight(); n != 1 {
			t.Fatalf("a replayed rejection left %d in flight, want generation 2 counted", n)
		}
	})
}

// For the builtin lane the daemon's count is the per-peer bound (carriage
// section 7): with a carrier that would accept every deposit, the 25th
// unanswered copy to one peer is not handed to it.
func TestTheDaemonRefusesThe25thUnansweredCopy(t *testing.T) {
	s := newBacklogScene(t)
	ids := s.send(MaxRelayPeerEnvelopes + 1)
	if n := s.sweep(false); n != MaxRelayPeerEnvelopes {
		t.Fatalf("handed %d copies to a carrier that accepts all", n)
	}
	limited := 0
	for _, id := range ids {
		if state := s.state(id); state.State == eventlog.StatePending && state.Generation == 0 &&
			state.LastCode == fault.CodeRateLimited {
			limited++
		}
	}
	if limited != 1 {
		t.Fatalf("%d copies deferred, want 1", limited)
	}
}

// Control: the cap still bounds what is in flight. To a recipient that never
// answers, A deposits 24 copies and defers the rest, also on later sweeps; a
// refused copy that is deposited again counts again, so rejections mint no
// extra capacity: after B refuses 24 copies and goes silent, their 24
// re-deposits fill the cap and new copies wait.
func TestThePeerCapStillBoundsAFlood(t *testing.T) {
	t.Run("silent recipient", func(t *testing.T) {
		s := newBacklogScene(t)
		ids := s.send(2 * MaxRelayPeerEnvelopes)
		for sweep := 0; sweep < 4; sweep++ {
			deposited := s.sweep(false)
			if sweep == 0 && deposited != MaxRelayPeerEnvelopes || sweep > 0 && deposited != 0 {
				t.Fatalf("sweep %d deposited %d", sweep, deposited)
			}
			if n := s.inFlight(); n != MaxRelayPeerEnvelopes {
				t.Fatalf("sweep %d: %d in flight", sweep, n)
			}
			s.now = s.now.Add(relayCapRetry + time.Second)
		}
		carried, limited := 0, 0
		for _, id := range ids {
			switch state := s.state(id); {
			case state.State == eventlog.StateCarried:
				carried++
			case state.State == eventlog.StatePending && state.LastCode == fault.CodeRateLimited:
				limited++
			}
		}
		if carried != MaxRelayPeerEnvelopes || limited != MaxRelayPeerEnvelopes {
			t.Fatalf("carried %d, rate-limited %d", carried, limited)
		}
	})
	t.Run("refused then silent", func(t *testing.T) {
		s := newBacklogScene(t)
		s.fillHoldQuota()
		refused := s.send(MaxRelayPeerEnvelopes)
		if n := s.sweep(true); n != MaxRelayPeerEnvelopes || s.inFlight() != 0 {
			t.Fatalf("refusal round deposited %d, %d in flight", n, s.inFlight())
		}
		later := s.send(MaxRelayPeerEnvelopes)
		// B is offline now: the refused copies' retries and the new copies
		// compete for the same 24.
		s.now = s.now.Add(eventlog.RelayAckDepositSkew + 2*time.Second)
		if n := s.sweep(false); n != MaxRelayPeerEnvelopes {
			t.Fatalf("deposited %d with the cap at %d", n, MaxRelayPeerEnvelopes)
		}
		if n := s.inFlight(); n != MaxRelayPeerEnvelopes {
			t.Fatalf("%d in flight after the re-deposits", n)
		}
		s.now = s.now.Add(relayCapRetry + time.Second)
		if n := s.sweep(false); n != 0 {
			t.Fatalf("deposited %d past the cap", n)
		}
		carried := 0
		for _, id := range append(refused, later...) {
			if state := s.state(id); state.State == eventlog.StateCarried {
				carried++
				if state.Generation > 1 && state.RejectedGeneration != state.Generation-1 {
					t.Fatalf("a re-deposited refused copy: %+v", state)
				}
			}
		}
		if carried != MaxRelayPeerEnvelopes {
			t.Fatalf("%d carried", carried)
		}
	})
}
