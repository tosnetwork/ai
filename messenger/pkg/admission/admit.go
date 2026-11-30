package admission

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/canon"
	"github.com/tosnetwork/ai/messenger/pkg/envelope"
	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
	"github.com/tosnetwork/ai/messenger/pkg/fault"
	"github.com/tosnetwork/ai/messenger/pkg/group"
	"github.com/tosnetwork/ai/messenger/pkg/identity"
	"github.com/tosnetwork/ai/messenger/pkg/payload"
	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
)

// RecordSchema is the strict schema of a decision record.
const RecordSchema = "tos.messaging.admission-record.v1"

// DefaultClockSkewSeconds bounds how far ahead of local time an event may be
// dated. Clocks differ; an event dated further ahead than this is not a clock
// difference.
const DefaultClockSkewSeconds = 300

// MinInstallSaltBytes bounds the salt that makes sender references local.
const MinInstallSaltBytes = 16

// Route is how an event arrived. It is recorded for diagnosis and has no
// bearing on the decision: a Relay path grants nothing a direct path does not.
type Route string

const (
	// RouteDirect is a direct session between endpoints.
	RouteDirect Route = "direct"
	// RouteTunnel is an approved proxy or tunnel.
	RouteTunnel Route = "tunnel"
	// RouteRelay is an encrypted offline Mailbox Relay.
	RouteRelay Route = "relay"
	// RouteHTTPS is the bounded bootstrap path.
	RouteHTTPS Route = "https"
)

var routes = map[Route]struct{}{RouteDirect: {}, RouteTunnel: {}, RouteRelay: {}, RouteHTTPS: {}}

// Outcome is what the caller should do with the event.
type Outcome string

const (
	// Accepted means the event is fresh and durably queued. It is what a
	// DeliveryAck reports.
	//
	// It does not mean the event has been handed to a runtime. Delivery is
	// driven from the journal, so that an event accepted just before a crash
	// is still delivered afterwards; a caller that treated this return value
	// as the delivery itself would lose exactly those events.
	Accepted Outcome = "accepted"
	// Duplicate means the event was already delivered. It is a successful
	// at-least-once delivery, not a failure: the peer is acknowledged and the
	// runtime is not told again.
	Duplicate Outcome = "duplicate"
	// Held means the event is waiting on an owner decision.
	Held Outcome = "held"
	// Rejected means the event does not enter.
	Rejected Outcome = "rejected"
)

// Record is the privacy-minimized decision record.
//
// It carries what an operator needs to diagnose a delivery and not what would
// reconstruct a social graph. The sender appears as a reference derived with a
// per-install salt, so the same sender is correlatable within one node's logs
// while the logs alone identify nobody.
type Record struct {
	Schema    string     `json:"schema"`
	EventID   string     `json:"event_id"`
	SenderRef string     `json:"sender_ref"`
	Class     string     `json:"class,omitempty"`
	Outcome   Outcome    `json:"outcome"`
	Code      fault.Code `json:"code,omitempty"`
	Route     Route      `json:"route"`
	AtUnix    uint64     `json:"at_unix"`
}

// Decision is the result of one admission run.
type Decision struct {
	Outcome    Outcome
	Code       fault.Code
	Response   fault.Response
	Delegation identity.Delegation
	Event      envelope.Event
	Record     Record
}

// Inbound is one decrypted event and the authority presented with it.
//
// The event is already decrypted, because decryption belongs to the session
// layer and its suite is not chosen. Everything here is about whether a
// decrypted event may proceed.
type Inbound struct {
	Event          envelope.Event
	DelegationJSON []byte
	// AdmissionToken is an optional recipient-issued one-time bearer. It is
	// transported outside the encrypted Event so the recipient can apply its
	// first-contact policy after authenticating the sender. A Relay sees only
	// random opaque bytes and cannot substitute them under deposit signing.
	AdmissionToken string
	Route          Route
	ReceivedAtUnix uint64
	// Room is set for an Event opened from a private room object (kind 3):
	// the context D11 judges it in. It is nil for every other Event.
	Room *RoomCarriage
}

// RoomCarriage is what the room route knows about an Event it opened.
type RoomCarriage struct {
	// RoomID and RoomEpoch are the room object's: the room and the room
	// epoch the Event was sealed in.
	RoomID    string
	RoomEpoch uint64
	// PacketSenderAgentID is the Agent whose controller signed the packet
	// that carried the object.
	PacketSenderAgentID string
	// SenderCredential is the leaf credential of the sending member's leaf:
	// the one its 128-byte leaf identity names by digest (section 11.2).
	SenderCredential group.LeafCredential
}

// Config wires one gate.
type Config struct {
	Network *nativev1.NetworkDomain
	// Chain is what this install accepts as finalized state: which registry
	// contract produced it, and how far back a checkpoint may be.
	Chain    identity.ChainPolicy
	Resolver identity.AgentResolver
	Journal  *eventlog.Journal
	Policy   ContactPolicy
	// Devices is the per-peer device ledger. It is the revocation overlay on
	// top of the delegation: the delegation says the endpoint may speak, and
	// the ledger says whether the specific sending device was retired from the
	// endpoint's published set. It is required, because a gate without it
	// cannot tell a revoked device from a current one, and a deployment that
	// silently ran without revocation defence would be worse than one that
	// refused to start.
	Devices *eventlog.DeviceLedger
	// Rooms is the per-room membership ledger. It is the membership overlay for
	// room-addressed events: an event naming a room whose sender this
	// installation does not hold as a member of that room is refused. It is
	// optional, because not every installation is in rooms and an event that
	// names none never consults it; when absent, room events pass the overlay
	// unchecked, which is the honest state of an installation that tracks no
	// rooms rather than a silent allow.
	Rooms *eventlog.RoomLedger
	// RoomMLS is the fused ledger of the private rooms this installation
	// joined. It is the D11 room-scoped admission: an Event that names a
	// joined private room, carried as a room object, is admitted without the
	// allow-list when its packet sender is a member of the committed
	// membership at the object's room epoch. Optional: without it no Event
	// is admitted that way.
	RoomMLS *eventlog.RoomMLSLedger
	// LocalDelegationJSON is this installation's own published delegation, as
	// it was published. It is verified against finalized state at start, and
	// it names the inbox policy digest this endpoint told the network it
	// enforces.
	LocalDelegationJSON []byte
	// LocalAgentID and LocalEndpointID are who this installation is. The
	// delegation has to be theirs: another endpoint's, however valid, would
	// bind this gate to somebody else's published policy.
	LocalAgentID    string
	LocalEndpointID string
	// Now is the clock the start-up checks use.
	Now                 func() time.Time
	MaxContentBytes     int
	MaxClockSkewSeconds uint64
	// ContactAdmitted is told, with the claim time, when a fresh invite claim
	// is about to make the sender a new known contact: the owner's invite is
	// a fresh admission, which lifts a standing revocation of that Agent's
	// relay contact credential that is older than the claim. Optional; an
	// error leaves the contact unadded and the Event uncommitted, so the
	// sender's retry repeats it.
	ContactAdmitted func(agentID string, claimedAt time.Time) error
	InstallSalt     []byte

	// beforeInviteClaim is a test seam: a package test sets it to run between
	// an invite's check and its claim, the window in which a racing Event can
	// spend the token first. Nothing outside the package can set it.
	beforeInviteClaim func()
}

// Gate admits inbound events.
type Gate struct {
	config Config
}

// New builds a gate. Every dependency is required: a gate missing its resolver
// would be deciding authority from the sender's own claims, and one missing
// its policy would be an open inbox nobody chose.
func New(config Config) (*Gate, error) {
	if config.Now == nil {
		config.Now = time.Now
	}
	if config.Network == nil || config.Network.NetworkId == "" ||
		!canon.HashPattern.MatchString(config.Network.GenesisRootHash) ||
		!canon.HashPattern.MatchString(config.Network.GenesisFileHash) {
		return nil, errors.New("invalid admission network domain")
	}
	if config.Resolver == nil {
		return nil, errors.New("admission requires a finalized state resolver")
	}
	if err := config.Chain.Validate(); err != nil {
		return nil, err
	}
	if config.Journal == nil {
		return nil, errors.New("admission requires a durable journal")
	}
	if config.Devices == nil {
		return nil, errors.New("admission requires a device ledger to detect revoked devices")
	}
	if !config.Policy.Configured() {
		return nil, errors.New("admission requires an inbox policy")
	}
	// This endpoint's own delegation is not taken on the caller's word. It is
	// resolved against finalized state the same way a sender's is, because an
	// installation enforcing a delegation the Agent no longer commits would be
	// enforcing a permission that was withdrawn.
	local, err := identity.Verify(config.Resolver, config.Network, config.Chain,
		config.LocalDelegationJSON, config.Now())
	if err != nil {
		return nil, errors.New("this endpoint's own delegation does not verify: " + err.Error())
	}
	// And it must be this installation's, not some other endpoint's.
	if local.AgentID != config.LocalAgentID || local.EndpointID != config.LocalEndpointID {
		return nil, errors.New("this endpoint's delegation belongs to another endpoint")
	}
	// A published policy digest that nothing checks is a claim, not a
	// commitment. An installation that advertises one policy and enforces
	// another must not start.
	if config.Policy.Digest() != local.InboxAdmissionPolicyDigest {
		return nil, errors.New("the inbox policy in use is not the one this endpoint published")
	}
	if len(config.InstallSalt) < MinInstallSaltBytes {
		return nil, errors.New("admission requires a per-install salt")
	}
	// The bound a recipient publishes in its descriptor may be smaller than the
	// protocol maximum, and it is the smaller one that applies. An event above
	// the protocol maximum cannot be constructed at all, so this check exists
	// for the recipient's own limit.
	if config.MaxContentBytes <= 0 || config.MaxContentBytes > envelope.MaxContentBytes {
		config.MaxContentBytes = envelope.MaxContentBytes
	}
	if config.MaxClockSkewSeconds == 0 {
		config.MaxClockSkewSeconds = DefaultClockSkewSeconds
	}
	return &Gate{config: config}, nil
}

// Admit runs the ordered checks and returns a decision.
//
// An error is returned only for a local failure, never for a rejected event: a
// refusal is a result, and turning it into an error would tempt a caller into
// treating the two the same way.
func (g *Gate) Admit(inbound Inbound) (Decision, error) {
	return g.admit(inbound, nil)
}

// Committer lets the session layer replace the gate's ordinary event write
// with a recoverable event+ratchet transaction after every admission check has
// passed. It must preserve Journal.Accept's fresh/duplicate semantics.
type Committer func(eventlog.Entry) (bool, error)

// AdmitWithCommit applies exactly the ordinary admission policy but commits
// accepted plaintext through the caller's session transaction. This prevents
// a decrypted Event from becoming runtime-visible before its ratchet advance
// is durable.
func (g *Gate) AdmitWithCommit(inbound Inbound, commit Committer) (Decision, error) {
	if commit == nil {
		return Decision{}, errors.New("admission session committer is missing")
	}
	return g.admit(inbound, commit)
}

func (g *Gate) admit(inbound Inbound, commit Committer) (Decision, error) {
	if g == nil {
		return Decision{}, errors.New("no admission gate")
	}
	if _, known := routes[inbound.Route]; !known {
		return Decision{}, errors.New("invalid arrival route")
	}
	if inbound.ReceivedAtUnix == 0 {
		return Decision{}, errors.New("invalid arrival time")
	}

	// The caller decoded this event, but a gate that trusted its caller's
	// validation would be one bypass away from admitting anything.
	if err := envelope.ValidateEvent(inbound.Event); err != nil {
		return g.refuse(inbound, fault.CodeSenderMismatch, ""), nil
	}
	class, known := envelope.ClassOf(inbound.Event.Kind)
	if !known {
		return g.refuse(inbound, fault.CodeUnknownEventKind, ""), nil
	}
	// A local-only kind carries authority rather than information: it is this
	// owner authorising something here. Arriving from the network it is not a
	// request to evaluate, it is a kind that has no business being expressible
	// on the wire, and it is refused before anything else looks at it.
	if envelope.LocalOnly(inbound.Event.Kind) {
		return g.refuse(inbound, fault.CodeUnknownEventKind, class), nil
	}
	if !sameNetwork(inbound.Event.Network, g.config.Network) {
		return g.refuse(inbound, fault.CodeNetworkMismatch, class), nil
	}
	if !g.withinWindow(inbound) {
		return g.refuse(inbound, fault.CodeEventOutsideWindow, class), nil
	}
	if len(inbound.Event.Content) > g.config.MaxContentBytes {
		return g.refuse(inbound, fault.CodeContentTooLarge, class), nil
	}
	delegation, code := g.authority(inbound)
	if code != "" {
		return g.refuse(inbound, code, class), nil
	}
	if inbound.Event.SenderAgentID != delegation.AgentID ||
		inbound.Event.SenderEndpointID != delegation.EndpointID {
		return g.refuse(inbound, fault.CodeSenderMismatch, class), nil
	}
	// A device retired from the endpoint's published set is refused, and only
	// that: an unknown device is not revoked, and refusing it would cut off
	// every device the peer legitimately added since this installation last
	// fetched their set. The ledger is a revocation overlay, not an allow
	// list -- the delegation is the authority that the endpoint may speak.
	standing, err := g.config.Devices.Judge(delegation.EndpointID, inbound.Event.SenderDeviceID)
	if err != nil {
		return Decision{}, err
	}
	if standing == eventlog.DeviceRevoked {
		return g.refuse(inbound, fault.CodeDeviceRevoked, class), nil
	}
	// A room-addressed event whose sender this installation does not hold as a
	// member of that room is refused, and only that: an unknown room is not a
	// non-membership -- our view may simply be behind -- and refusing it would
	// cut off a room we have not yet caught up to. Like the device ledger, this
	// is an overlay on the delegation, keyed on the Agent because room members
	// are Agents, and it runs only when a room ledger is configured.
	if inbound.Event.RoomID != "" && g.config.Rooms != nil {
		roomStanding, err := g.config.Rooms.JudgeMember(inbound.Event.RoomID, inbound.Event.SenderAgentID)
		if err != nil {
			return Decision{}, err
		}
		if roomStanding == eventlog.RoomNotMember {
			return g.refuse(inbound, fault.CodeNotARoomMember, class), nil
		}
	}
	// D11: room-scoped admission, after the room overlay. It grants
	// admission only to an Event naming a joined private room, and never 1:1.
	roomGrant, code, err := g.judgeRoomCarriage(inbound, delegation)
	if err != nil {
		return Decision{}, err
	}
	if code != "" {
		return g.refuse(inbound, code, class), nil
	}
	if !identity.AllowsEventClass(delegation, class) {
		return g.refuse(inbound, fault.CodeClassNotDelegated, class), nil
	}

	// The inbox policy runs before anything is written down.
	//
	// A sender told to satisfy an admission policy will send the same event
	// again once they have. Event identifiers are content addressed, so that
	// resend is byte-identical, and a claim taken now would turn their
	// corrected attempt into a duplicate that is never delivered. Refusing
	// without claiming is what leaves the remedy usable. Denied senders are
	// not written down either, which keeps a stranger from filling the journal.
	admission := g.config.Policy.Admits(inbound.Event.SenderAgentID, inbound.Event.Kind)
	// Joining a room is the owner's consent to hear from its members there;
	// a blocked sender stays blocked.
	if roomGrant && admission != AdmitDeny {
		admission = AdmitAllow
	}
	// A sender a claimed invite made a contact is known like a configured
	// contact; blocked senders were already refused above it.
	if admission != AdmitAllow && admission != AdmitDeny {
		invited, err := g.config.Journal.IsInvitedContact(inbound.Event.SenderAgentID)
		if err != nil {
			return Decision{}, err
		}
		if invited {
			admission = AdmitAllow
		}
	}
	policyAdmission := admission
	usedInvite := false
	if (admission == AdmitRequireAdmission || admission == AdmitInviteOrHold) && inbound.AdmissionToken != "" {
		// Checking first prevents a stranger with a made-up token from using
		// payload validation as an oracle. The durable claim happens only after
		// the typed payload is valid, so a malformed event does not burn a real
		// invitation. Claim repeats these checks atomically before acceptance.
		if err := g.config.Journal.CheckAdmissionInvite(
			inbound.AdmissionToken, g.config.LocalEndpointID,
			inbound.Event.SenderAgentID, inbound.Event.EventID,
			time.Unix(int64(inbound.ReceivedAtUnix), 0),
		); err == nil {
			admission = AdmitAllow
			usedInvite = true
		}
	}
	admission = withoutInvite(admission)
	// Moderation changes presentation of an already accepted room message. It
	// cannot sit in the generic owner-hold queue, because approving that queue
	// only changes admission state and would bypass the role/revision ledger.
	// Operators must explicitly admit current moderators as contacts (or by a
	// valid one-time invite) before their decision can take effect.
	if inbound.Event.Kind == "room.moderation" && admission != AdmitAllow {
		decision := g.refuse(inbound, fault.CodeAdmissionRequired, class)
		decision.Delegation = delegation
		return decision, nil
	}
	if admission != AdmitAllow && admission != AdmitHoldForApproval {
		code, err := codeFor(admission)
		if err != nil {
			return Decision{}, err
		}
		decision := g.refuse(inbound, code, class)
		decision.Delegation = delegation
		return decision, nil
	}

	// The kind names a payload contract, and a body that does not meet it is
	// not a weakly-typed message: it is a message whose kind is wrong about
	// itself. Admitting it would hand the runtime bytes it would have to guess
	// at, which is the guessing this layer exists to remove.
	//
	// It runs after admission on purpose. A sender who was never admitted must
	// not learn whether their body parsed, because that answer is a probe the
	// recipient would be answering for a stranger.
	if err := payload.Validate(inbound.Event.Kind, inbound.Event.Content); err != nil {
		decision := g.refuse(inbound, fault.CodePayloadMalformed, class)
		decision.Delegation = delegation
		return decision, nil
	}
	// A room invite's lifetime is bounded by its own Event's time, which
	// the payload alone does not know.
	if inbound.Event.Kind == "room.invite" {
		decoded, err := payload.Decode(inbound.Event.Kind, inbound.Event.Content)
		invite, ok := decoded.(payload.RoomInvite)
		if err != nil || !ok || invite.ValidateLifetime(inbound.Event.CreatedAtUnix) != nil {
			decision := g.refuse(inbound, fault.CodePayloadMalformed, class)
			decision.Delegation = delegation
			return decision, nil
		}
		// The invite carries the authority's own leaf credential, which the
		// joiner later authenticates the Welcome's sender with (section
		// 11.6). One that is not the sender's, current, is refused before
		// anything is stored.
		if !g.authorityLeafCredentialHolds(inbound, delegation, invite.AuthorityLeafCredential) {
			decision := g.refuse(inbound, fault.CodeNotAuthentic, class)
			decision.Delegation = delegation
			return decision, nil
		}
	}
	// A moderation decision's authority is verified before an invite is
	// claimed for it, so an inauthentic one never spends a bearer.
	var liveAuthority identity.Delegation
	if inbound.Event.Kind == "room.moderation" {
		if g.config.Rooms == nil {
			decision := g.refuse(inbound, fault.CodeNotAuthentic, class)
			decision.Delegation = delegation
			return decision, nil
		}
		authority, found, err := g.config.Rooms.CurrentAuthorityDelegation(inbound.Event.RoomID)
		if err != nil {
			return Decision{}, err
		}
		if !found {
			decision := g.refuse(inbound, fault.CodeNotAuthentic, class)
			decision.Delegation = delegation
			return decision, nil
		}
		rawAuthority, err := identity.EncodeJSON(authority)
		if err != nil {
			return Decision{}, err
		}
		liveAuthority, err = identity.Verify(g.config.Resolver, g.config.Network, g.config.Chain,
			rawAuthority, time.Unix(int64(inbound.ReceivedAtUnix), 0))
		if err != nil {
			decision := g.refuse(inbound, fault.CodeNotAuthentic, class)
			decision.Delegation = delegation
			return decision, nil
		}
		// Every check the decision's Apply makes (role, role-policy revision,
		// target, revision order) runs read-only here, so a decision that
		// would be refused never claims an invite or makes a contact.
		moderation, err := g.config.Journal.OpenModeration()
		if err != nil {
			return Decision{}, err
		}
		if err := moderation.Check(inbound.Event, delegation, liveAuthority, time.Unix(int64(inbound.ReceivedAtUnix), 0)); err != nil {
			decision := g.refuse(inbound, fault.CodeNotAuthentic, class)
			decision.Delegation = delegation
			return decision, nil
		}
	}
	if usedInvite {
		if g.config.beforeInviteClaim != nil {
			g.config.beforeInviteClaim()
		}
		claimed, err := g.config.Journal.ClaimAdmissionInvite(
			inbound.AdmissionToken, g.config.LocalEndpointID,
			inbound.Event.SenderAgentID, inbound.Event.EventID,
			time.Unix(int64(inbound.ReceivedAtUnix), 0),
		)
		switch {
		case err == nil:
		case errors.Is(err, eventlog.ErrAdmissionInviteSpent):
			// Another Event won the claim between the check and here. The
			// policy is re-run without the token: the winner's claim may
			// already have made the sender a contact.
			usedInvite = false
			invited, err := g.config.Journal.IsInvitedContact(inbound.Event.SenderAgentID)
			if err != nil {
				return Decision{}, err
			}
			admission = withoutInvite(policyAdmission)
			if invited {
				admission = AdmitAllow
			}
			if inbound.Event.Kind == "room.moderation" && admission != AdmitAllow {
				decision := g.refuse(inbound, fault.CodeAdmissionRequired, class)
				decision.Delegation = delegation
				return decision, nil
			}
			if admission != AdmitAllow && admission != AdmitHoldForApproval {
				code, err := codeFor(admission)
				if err != nil {
					return Decision{}, err
				}
				decision := g.refuse(inbound, code, class)
				decision.Delegation = delegation
				return decision, nil
			}
		default:
			decision := g.refuse(inbound, fault.CodeAdmissionRequired, class)
			decision.Delegation = delegation
			return decision, nil
		}
		if usedInvite {
			// The claim makes the sender a contact, journaled before the Event
			// is committed. Only a fresh claim adds it, or the exact retry of
			// an Event not yet committed (a crash between claim and commit);
			// re-sending an already committed claimed Event never re-adds a
			// contact the owner removed.
			add := claimed
			if !claimed {
				_, committed, err := g.config.Journal.Lookup(inbound.Event.EventID)
				if err != nil {
					return Decision{}, err
				}
				add = !committed
			}
			if add {
				claimedAt := time.Unix(int64(inbound.ReceivedAtUnix), 0)
				// A claim that adds a new contact is the owner's fresh
				// admission of the sender (its invite). The transport is told
				// before the contact is added, so a failure leaves the
				// contact absent and the sender's retry repeats both; a
				// contact that exists or that the owner removed (tombstone)
				// is never re-announced.
				if g.config.ContactAdmitted != nil {
					addable, err := g.config.Journal.InvitedContactAddable(inbound.Event.SenderAgentID, inbound.AdmissionToken)
					if err != nil {
						return Decision{}, err
					}
					if addable {
						if err := g.config.ContactAdmitted(inbound.Event.SenderAgentID, claimedAt); err != nil {
							return Decision{}, err
						}
					}
				}
				_, err := g.config.Journal.AddInvitedContact(inbound.Event.SenderAgentID, inbound.Event.EventID,
					inbound.AdmissionToken, claimedAt)
				switch {
				case err == nil, errors.Is(err, eventlog.ErrInvitedContactRemoved):
				case errors.Is(err, eventlog.ErrInvitedContactsFull):
					decision := g.refuse(inbound, fault.CodeQuotaExceeded, class)
					decision.Delegation = delegation
					return decision, nil
				default:
					return Decision{}, err
				}
			}
		}
	}
	if inbound.Event.Kind == "room.moderation" {
		moderation, err := g.config.Journal.OpenModeration()
		if err != nil {
			return Decision{}, err
		}
		if _, _, err := moderation.Apply(inbound.Event, delegation, liveAuthority,
			time.Unix(int64(inbound.ReceivedAtUnix), 0)); err != nil {
			decision := g.refuse(inbound, fault.CodeNotAuthentic, class)
			decision.Delegation = delegation
			return decision, nil
		}
	}

	// The event itself is stored, not only its identity. A record that said
	// "seen" without saying what was seen would leave an event deduplicated
	// forever and delivered never, because the only copy was in the memory of
	// a process that may not survive the next second.
	stored, err := envelope.EncodeEventJSON(inbound.Event)
	if err != nil {
		return Decision{}, err
	}
	// A held event is stored as awaiting the owner, not as ordinary work with
	// a note attached. Recording the hold only in the return value left the
	// event queued, and a runtime draining its inbox would take it before the
	// owner ever saw the question.
	admitted := eventlog.AdmissionAdmitted
	if admission == AdmitHoldForApproval {
		admitted = eventlog.AdmissionPending
	}
	entry := eventlog.Entry{
		EventID:          inbound.Event.EventID,
		SenderEndpointID: inbound.Event.SenderEndpointID,
		ConversationID:   inbound.Event.ConversationID,
		Payload:          stored,
		Admission:        admitted,
		ReceivedAtUnix:   inbound.ReceivedAtUnix,
		ExpiresAtUnix:    inbound.Event.ExpiresAtUnix,
	}
	var fresh bool
	if commit == nil {
		fresh, _, err = g.config.Journal.Accept(entry)
	} else {
		fresh, err = commit(entry)
	}
	if err != nil {
		if errors.Is(err, eventlog.ErrConflict) {
			// The same content-addressed identifier arrived bound to a
			// different sender or conversation. That is not a retry.
			return g.refuse(inbound, fault.CodeReplayed, class), nil
		}
		// The owner's queue is full. The sender is told, rather than the event
		// being dropped, so their retry later can succeed and so the events
		// already waiting keep their place.
		if errors.Is(err, eventlog.ErrPendingFull) {
			return g.refuse(inbound, fault.CodeQuotaExceeded, class), nil
		}
		return Decision{}, err
	}

	// A hold is claimed like an accepted event so the owner is asked once. A
	// resend finds the existing claim and reports a duplicate, which is what
	// keeps a sender from raising the same question again by retrying.
	if admission == AdmitHoldForApproval && fresh {
		decision := Decision{
			Outcome:    Held,
			Code:       fault.CodeApprovalRequired,
			Response:   fault.PeerCode(fault.CodeApprovalRequired, 0),
			Delegation: delegation,
			Event:      inbound.Event,
		}
		decision.Record = g.record(inbound, class, decision.Outcome, decision.Code)
		return decision, nil
	}

	outcome := Accepted
	if !fresh {
		outcome = Duplicate
	}
	decision := Decision{
		Outcome:    outcome,
		Delegation: delegation,
		Event:      inbound.Event,
	}
	decision.Record = g.record(inbound, class, outcome, "")
	return decision, nil
}

// judgeRoomCarriage applies D11 to an Event. It reports whether the room
// grants admission, or the code that refuses the Event:
//
//   - a room object whose Event names no room, or another room, is
//     refused payload-malformed;
//   - one for a private room this installation has not joined is refused
//     not-a-room-member;
//   - its packet sender must be the Event's sender Agent;
//   - the sender's leaf credential must be the sender's Endpoint and
//     device, of this network, signed by that Endpoint, not outliving its
//     delegation and inside its validity window, or the object is refused
//     not-authentic (D15);
//   - the packet sender must be in the committed membership of the room
//     epoch the Event was sealed in, the current one or the two before it,
//     or it is refused not-a-room-member;
//   - only room content (room.message, artifact.encrypted) is granted;
//     another kind from a member meets the normal policy.
//
// An Event naming a room without room carriage gains nothing here and meets
// the normal policy.
func (g *Gate) judgeRoomCarriage(inbound Inbound, delegation identity.Delegation) (bool, fault.Code, error) {
	carriage := inbound.Room
	if carriage == nil {
		return false, "", nil
	}
	if inbound.Event.RoomID == "" || carriage.RoomID != inbound.Event.RoomID || carriage.RoomEpoch == 0 {
		return false, fault.CodePayloadMalformed, nil
	}
	if g.config.RoomMLS == nil {
		return false, fault.CodeNotARoomMember, nil
	}
	record, joined, err := g.config.RoomMLS.Current(carriage.RoomID)
	if err != nil {
		return false, "", err
	}
	if !joined {
		return false, fault.CodeNotARoomMember, nil
	}
	// D18: at end + skew the room has ended for every member.
	if roomEnded(record.RoomEndsAtUnix, g.config.MaxClockSkewSeconds, inbound.ReceivedAtUnix) {
		return false, fault.CodeRoomEnded, nil
	}
	// A room whose credential list cannot be read (for example one a crash
	// left half retired) admits nothing.
	if _, _, err := g.config.RoomMLS.RoomCredential(carriage.RoomID, carriage.PacketSenderAgentID); err != nil {
		return false, "", err
	}
	if carriage.PacketSenderAgentID != inbound.Event.SenderAgentID {
		return false, fault.CodeSenderMismatch, nil
	}
	if !g.leafCredentialHolds(inbound, delegation, carriage.SenderCredential) {
		return false, fault.CodeNotAuthentic, nil
	}
	// The membership is judged at the Event's own epoch: a message sealed
	// just before a Commit is judged by the membership it was sealed for.
	if carriage.RoomEpoch > record.RoomEpoch {
		return false, fault.CodeNotARoomMember, nil
	}
	membership, found, err := g.config.RoomMLS.MembershipAt(carriage.RoomID, carriage.RoomEpoch)
	if err != nil {
		return false, "", err
	}
	if !found || !membership.Contains(carriage.PacketSenderAgentID) {
		return false, fault.CodeNotARoomMember, nil
	}
	// Only room content is granted: what a room's application object
	// carries. Any other kind meets the normal policy, even from a member.
	if _, content := roomContentKinds[inbound.Event.Kind]; !content {
		return false, "", nil
	}
	return true, "", nil
}

// roomEnded reports whether a receive time is at or past a room's end plus
// the clock-skew bound, with checked arithmetic.
func roomEnded(endsAtUnix, skewSeconds, receivedAtUnix uint64) bool {
	if endsAtUnix == 0 || skewSeconds > ^uint64(0)-endsAtUnix {
		return true
	}
	return receivedAtUnix >= endsAtUnix+skewSeconds
}

// leafCredentialHolds reports whether a leaf credential is the Event
// sender's: its Agent, Endpoint and device, this installation's network, and
// verified against the sender's finalized delegation at the receive time.
func (g *Gate) leafCredentialHolds(inbound Inbound, delegation identity.Delegation, credential group.LeafCredential) bool {
	if credential.DeviceID != inbound.Event.SenderDeviceID || !sameNetwork(credential.Network, g.config.Network) {
		return false
	}
	if inbound.ReceivedAtUnix == 0 || inbound.ReceivedAtUnix > maxUnixSeconds {
		return false
	}
	return group.VerifyLeafCredential(delegation, credential, time.Unix(int64(inbound.ReceivedAtUnix), 0)) == nil
}

// authorityLeafCredentialHolds decodes a room.invite's authority leaf
// credential strictly and requires it to be the inviting sender's.
func (g *Gate) authorityLeafCredentialHolds(inbound Inbound, delegation identity.Delegation, raw []byte) bool {
	credential, err := group.DecodeLeafCredential(raw)
	if err != nil {
		return false
	}
	return g.leafCredentialHolds(inbound, delegation, credential)
}

// maxUnixSeconds is the largest receive time a time.Time conversion keeps.
const maxUnixSeconds = uint64(1<<63 - 1)

// roomContentKinds are the Event kinds a private room's application object
// carries (section 11.1): a room message and an encrypted attachment
// reference. D11 grants admission to these and nothing else.
var roomContentKinds = map[string]struct{}{"room.message": {}, "artifact.encrypted": {}}

// withoutInvite is the policy answer when no invite satisfies first contact:
// invite-or-hold holds for the owner, every other answer stands.
func withoutInvite(admission Admission) Admission {
	if admission == AdmitInviteOrHold {
		return AdmitHoldForApproval
	}
	return admission
}

// authority resolves the sender's delegation from finalized state.
//
// The window is checked before the finalized read so that an expired
// delegation reports its own expiry, which the sender can fix, rather than the
// generic authority failure that a chain lookup would produce.
func (g *Gate) authority(inbound Inbound) (identity.Delegation, fault.Code) {
	delegation, err := identity.DecodeJSON(inbound.DelegationJSON)
	if err != nil {
		return identity.Delegation{}, fault.CodeDelegationUncommitted
	}
	now := time.Unix(int64(inbound.ReceivedAtUnix), 0)
	if err := identity.CheckWindow(delegation, now); err != nil {
		return identity.Delegation{}, fault.CodeDelegationExpired
	}
	verified, err := identity.Verify(g.config.Resolver, g.config.Network, g.config.Chain, inbound.DelegationJSON, now)
	if err != nil {
		return identity.Delegation{}, fault.CodeDelegationUncommitted
	}
	return verified, ""
}

func (g *Gate) withinWindow(inbound Inbound) bool {
	created := inbound.Event.CreatedAtUnix
	expires := inbound.Event.ExpiresAtUnix
	received := inbound.ReceivedAtUnix
	if created > received+g.config.MaxClockSkewSeconds {
		return false
	}
	if expires != 0 && expires <= received {
		return false
	}
	return true
}

func (g *Gate) refuse(inbound Inbound, code fault.Code, class string) Decision {
	decision := Decision{
		Outcome:  Rejected,
		Code:     code,
		Response: fault.PeerCode(code, 0),
	}
	decision.Record = g.record(inbound, class, Rejected, code)
	return decision
}

func (g *Gate) record(inbound Inbound, class string, outcome Outcome, code fault.Code) Record {
	return Record{
		Schema:    RecordSchema,
		EventID:   inbound.Event.EventID,
		SenderRef: g.senderRef(inbound.Event.SenderAgentID),
		Class:     class,
		Outcome:   outcome,
		Code:      code,
		Route:     inbound.Route,
		AtUnix:    inbound.ReceivedAtUnix,
	}
}

// senderRef derives a local reference to a sender.
//
// Logs outlive the incident they were kept for, and a log of Agent identifiers
// is a contact graph. Salting with a per-install value keeps the reference
// useful for correlating one node's own records and useless to anyone reading
// them elsewhere.
func (g *Gate) senderRef(agentID string) string {
	if agentID == "" {
		return ""
	}
	buffer := bytes.NewBuffer(nil)
	canon.Bytes(buffer, g.config.InstallSalt)
	canon.Text(buffer, agentID)
	sum := sha256.Sum256(buffer.Bytes())
	return "ref_" + hex.EncodeToString(sum[:8])
}

func sameNetwork(first, second *nativev1.NetworkDomain) bool {
	return first != nil && second != nil &&
		first.NetworkId == second.NetworkId &&
		first.GenesisRootHash == second.GenesisRootHash &&
		first.GenesisFileHash == second.GenesisFileHash
}

// EncodeRecordJSON returns the record as one log line.
func EncodeRecordJSON(record Record) ([]byte, error) {
	if record.Schema != RecordSchema || record.EventID == "" || record.SenderRef == "" {
		return nil, errors.New("invalid admission record")
	}
	if _, known := routes[record.Route]; !known {
		return nil, errors.New("invalid admission record route")
	}
	return json.Marshal(record)
}
