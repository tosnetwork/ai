// Package transport runs the Messenger chat lane in process: the daemon's
// `carrier: builtin` (MESSENGER_TRANSPORT_V2.md 13.1, 14.3). It carries relay
// frames (tos.messaging.relay-frame.v2) as signed, sealed Agent Packets over V2
// relays through protocol/pkg/agentcarrier, which owns keys, cards, the outbox,
// two-copy delivery, re-deposit generations, polling, hint publication and the
// contact credentials of the lane.
//
// The chat lane is its own: its delegation, transport key, HPKE keys, cards,
// hints and state directory are separate from any rail lane of the same Agent.
// The package gains no Messenger authority. It never sees plaintext, keys or
// session state; the daemon re-verifies every frame it is handed, and decides
// which peers are admitted.
package transport

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/binary"
	"errors"
	"sync"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/canon"
	"github.com/tosnetwork/ai/messenger/pkg/relayframe"
	"github.com/tosnetwork/ai/protocol/pkg/agentcarrier"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// Lifetimes of the packets the lane signs. A copy lives at most a day less
// five minutes (the relay retention ceiling, so the envelope never outlives
// what a relay may keep); an acknowledgement or evidence frame lives an hour,
// as the carriage deposits it once and recovers a lost one by the next
// generation of the copy it answers.
const (
	PacketLifetime     = 24*time.Hour - 5*time.Minute
	AckPacketLifetime  = time.Hour
	publishInterval    = 5 * time.Minute
	maintenanceEvery   = time.Hour
	waitSeconds        = 25
	maxTrackedDelivery = agentcarrier.MaxOutbox
)

// Inbound is the daemon half of the lane: it applies the frames the lane
// receives. It returns typed in-process outcomes; there is no external carrier API.
type Inbound interface {
	Deliver(ctx context.Context, sender string, frame []byte) Outcome
	DeliveryAck(ctx context.Context, sender string, frame []byte) Outcome
}

// Config wires the builtin lane. Lane is the agentcarrier lane configuration
// without its Kind, Credentials, VerifyPacket and Store, which this package
// sets. StateDir holds the lane's directories and this package's own.
type Config struct {
	Lane agentcarrier.Config
	// TransportKey is the lane's transport key, the one its delegation names.
	TransportKey ed25519.PrivateKey
	// VerifyPacket is the finalized sender verification of one Agent Packet
	// (agentpacket.VerifySender against finalized state). Only an error
	// wrapping agentcarrier.ErrRefused is permanent.
	VerifyPacket agentcarrier.PacketVerifier
	// SignPacket signs one packet with the Agent's controller, setting its
	// SenderKeyID: the daemon signs through the pinned tosctl helper.
	SignPacket func(context.Context, agentpacket.Packet) (agentpacket.Packet, error)
	// Admitted is business admission: whether the peer is a contact this
	// installation admitted. Only admitted peers are issued a contact
	// credential, and only their credentials are taken.
	Admitted agentcarrier.Admission
	// Roster reports whether the daemon's config roster names a peer. An
	// owner's revocation of a roster contact stands while the roster still
	// names it. Nil means no roster.
	Roster func(string) bool
	// RevocationLift reports whether the owner contact set lifts the
	// revocation of a peer with a given arm (Messenger Transport V2 sections
	// 6.3 and 13.3). Nil means nothing lifts a revocation.
	RevocationLift agentcarrier.RevocationLift
	Resolver       agentcarrier.ResolverConfig
	Publication    agentcarrier.PublicationConfig
	// CardPath receives the lane's current chat card packet, which the
	// daemon's relay evidence sink reads for the frames it builds.
	CardPath string
	// CarryBudgetBytes bounds the packet bytes the lane holds for this
	// installation's sends and acknowledgements; zero is
	// DefaultCarryBudgetBytes. A send past it is refused with peer-cap.
	CarryBudgetBytes int64
	// Evidence returns this installation's current relay identity evidence.
	// With Publication.PublicContact the hint discloses it and the chat card,
	// the owner's consent to first contact by Agent ID (MESSENGER_TRANSPORT_V2
	// 5.5); the publication follows the evidence as it is renewed.
	Evidence func() ([]byte, error)
	// Report receives background failures (publication, polling, deliveries
	// and acknowledgements), which have no caller to return them to.
	Report func(what string, err error)
}

// Fixed transport failures. Nothing a peer or relay sent is repeated in them.
var (
	ErrConfig      = errors.New("messenger transport configuration is invalid")
	ErrNotAttached = errors.New("messenger transport has no inbound handler yet")
	// ErrNoPublicContact: the peer's verified hint discloses no contact.
	ErrNoPublicContact = errors.New("the peer publishes no public contact")
)

// Builtin is one open chat lane.
type Builtin struct {
	config      Config
	credentials *agentcarrier.CredentialManager
	lane        *agentcarrier.Lane
	resolver    *agentcarrier.Resolver
	scheduler   *agentcarrier.Scheduler
	publisher   *agentcarrier.Publisher
	journal     *journal

	cardsMu  sync.Mutex
	mu       sync.Mutex
	inbound  Inbound
	drivers  map[string]context.CancelFunc
	runCtx   context.Context
	lastCard []byte
	evidence []byte
	// taken counts the contact credentials this lane accepted and refused,
	// for the owner surface and tests.
	taken, refused int
	// replies tracks acknowledgements still being carried in the background.
	replies sync.WaitGroup
}

// Open opens the lane, its credential manager, resolver, scheduler and
// publisher, and the transport's own journal of carried packets.
func Open(ctx context.Context, c Config) (b *Builtin, err error) {
	if ctx == nil || c.VerifyPacket == nil || c.SignPacket == nil || c.Admitted == nil || c.CardPath == "" ||
		c.Lane.StateDir == "" || len(c.TransportKey) != ed25519.PrivateKeySize {
		return nil, ErrConfig
	}
	b = &Builtin{config: c, drivers: map[string]context.CancelFunc{}}
	budget := c.CarryBudgetBytes
	if budget == 0 {
		budget = DefaultCarryBudgetBytes
	}
	if b.journal, err = openJournal(c.Lane.StateDir, budget); err != nil {
		return nil, err
	}
	defer func() {
		if err != nil {
			err = errors.Join(err, b.Close())
			b = nil
		}
	}()
	lane := c.Lane
	lane.Kind = agentcarrier.Chat
	// The lane's outbox holds every key, settled ones included, for its
	// retention; it is as large as this journal, so the journal's bounds
	// (and the strangers' share in it) are the bounds of what the lane holds.
	lane.OutboxLimit = maxTrackedDelivery
	lane.VerifyPacket = b.verifyPacket
	lane.Store = b.store
	if b.credentials, err = agentcarrier.OpenCredentialManager(ctx, lane, c.TransportKey, c.Admitted); err != nil {
		return nil, err
	}
	b.credentials.SetRoster(c.Roster, func(text string) { b.report("contact credentials", errors.New(text)) })
	b.credentials.SetRevocationLift(c.RevocationLift)
	lane.Credentials = b.credentials
	if b.lane, err = agentcarrier.Open(ctx, lane); err != nil {
		return nil, err
	}
	if b.resolver, err = agentcarrier.OpenResolver(b.lane, c.Resolver); err != nil {
		return nil, err
	}
	if b.scheduler, err = agentcarrier.OpenScheduler(b.lane, b.resolver); err != nil {
		return nil, err
	}
	if err = b.openPublisher(); err != nil {
		return nil, err
	}
	return b, nil
}

// openPublisher opens the publisher with the current evidence when the hint
// discloses public contact objects.
func (b *Builtin) openPublisher() error {
	publication := b.config.Publication
	if publication.PublicContact {
		if b.config.Evidence == nil || publication.VerifyEvidence == nil {
			return ErrConfig
		}
		evidence, err := b.config.Evidence()
		if err != nil {
			return err
		}
		publication.Evidence = evidence
		b.evidence = bytes.Clone(evidence)
	}
	publisher, err := agentcarrier.OpenPublisher(b.lane, b.credentials, publication)
	if err != nil {
		return err
	}
	b.publisher = publisher
	return nil
}

// followEvidence reopens the publisher when the disclosed evidence was
// renewed, so the next publication carries the current evidence.
func (b *Builtin) followEvidence() error {
	if !b.config.Publication.PublicContact {
		return nil
	}
	evidence, err := b.config.Evidence()
	if err != nil {
		return err
	}
	if bytes.Equal(evidence, b.evidence) {
		return nil
	}
	if err := b.publisher.Close(); err != nil {
		return err
	}
	b.publisher = nil
	return b.openPublisher()
}

// ResolvePublicContact resolves a peer by Agent ID alone through the hint
// directories: the verified hint's disclosed chat card and relay identity
// evidence, when the peer published them; the evidence is the daemon's to
// verify and commit. With keep the verified route is remembered in the route
// cache; without it nothing is written, so a peer that is only looked at
// evicts no cached route. ErrNoPublicContact means the peer's hint discloses
// none.
func (b *Builtin) ResolvePublicContact(ctx context.Context, peer string, keep bool) (card, evidence []byte, err error) {
	resolve := b.resolver.Lookup
	if keep {
		resolve = b.resolver.Resolve
	}
	route, err := resolve(ctx, peer, b.contact(peer))
	if err != nil {
		return nil, nil, err
	}
	record, err := agenttransport.DecodeHintRecord(route.HintRecord)
	if err != nil {
		return nil, nil, agentcarrier.ErrRefused
	}
	for _, object := range record.Objects {
		switch object.Kind {
		case agenttransport.ChatCard:
			card = bytes.Clone(object.Bytes)
		case agenttransport.MessengerEvidence:
			evidence = bytes.Clone(object.Bytes)
		}
	}
	if len(evidence) == 0 {
		return nil, nil, ErrNoPublicContact
	}
	if len(card) == 0 {
		card = route.CardPacket
	}
	return card, evidence, nil
}

// Close stops every driver and closes the lane's stores.
func (b *Builtin) Close() error {
	if b == nil {
		return nil
	}
	b.mu.Lock()
	for key, cancel := range b.drivers {
		cancel()
		delete(b.drivers, key)
	}
	b.mu.Unlock()
	var errs []error
	if b.publisher != nil {
		errs = append(errs, b.publisher.Close())
	}
	if b.scheduler != nil {
		errs = append(errs, b.scheduler.Close())
	}
	if b.resolver != nil {
		errs = append(errs, b.resolver.Close())
	}
	if b.lane != nil {
		errs = append(errs, b.lane.Close())
	}
	if b.credentials != nil {
		errs = append(errs, b.credentials.Close())
	}
	if b.journal != nil {
		errs = append(errs, b.journal.close())
	}
	return errors.Join(errs...)
}

// Attach installs the daemon's inbound handler. Until it is attached a
// received packet stays at its relay.
func (b *Builtin) Attach(inbound Inbound) {
	b.mu.Lock()
	defer b.mu.Unlock()
	b.inbound = inbound
}

func (b *Builtin) now() time.Time {
	if b.config.Lane.Now != nil {
		return b.config.Lane.Now()
	}
	return time.Now()
}

// Credentials reports how many contact credentials the lane took and refused.
func (b *Builtin) Credentials() (taken, refused int) {
	b.mu.Lock()
	defer b.mu.Unlock()
	return b.taken, b.refused
}

// verifyPacket is the lane's packet check in both directions: a chat packet
// carries the chat Capability and a v2 relay frame, nothing else (no rail
// packet travels inside a chat copy), and its sender verifies against
// finalized state.
func (b *Builtin) verifyPacket(ctx context.Context, packet agentpacket.Packet) error {
	if packet.CapabilityID != agentpacketseal.KeyCardCapability || packet.QuoteCommitment != "" ||
		!bytes.HasPrefix(packet.Payload, []byte(canon.DomainRelayFrame)) {
		return agentcarrier.ErrRefused
	}
	if _, err := relayframe.Decode(packet.Payload); err != nil {
		return agentcarrier.ErrRefused
	}
	return b.config.VerifyPacket(ctx, packet)
}

// Carry signs one frame into a packet to the recipient, journals and queues
// it, and answers carried once the first relay accepted its envelope, with
// the smallest relay TTL of the recipient's hint. A key is signed once and
// carries the same bytes on every retry, also across a restart: a retry whose
// frame differs from the journaled one is refused. withdrawKey, when set,
// names the previous generation, settled once this one is carried.
func (b *Builtin) Carry(ctx context.Context, recipient, key, withdrawKey string, expiresAtUnix uint64,
	raw []byte) (Outcome, error) {
	response, journaled, err := b.carry(ctx, recipient, key, withdrawKey, expiresAtUnix, raw, classOwn)
	if err == nil && journaled != nil && !bytes.Equal(journaled, raw) {
		return Refusal(CodeInvalidRequest), nil
	}
	return response, err
}

// CarryFrame is Carry for a caller that records what it sent: on a key
// already journaled it carries the journaled frame, whatever raw holds now,
// and returns that frame, so the caller records the card, credential and
// evidence actually sent. frame is nil when nothing was journaled.
func (b *Builtin) CarryFrame(ctx context.Context, recipient, key, withdrawKey string, expiresAtUnix uint64,
	raw []byte) (response Outcome, frame []byte, err error) {
	return b.carry(ctx, recipient, key, withdrawKey, expiresAtUnix, raw, classOwn)
}

func (b *Builtin) carry(ctx context.Context, recipient, key, withdrawKey string, expiresAtUnix uint64,
	raw []byte, class string) (Outcome, []byte, error) {
	if ctx == nil || b == nil {
		return Retry(), nil, ErrConfig
	}
	frame, err := relayframe.Decode(raw)
	if err != nil {
		return Refusal(CodeFrameMalformed), nil, nil
	}
	if _, err := agentpacketseal.AgentDigest(recipient); err != nil || recipient == b.config.Lane.AgentID ||
		key == "" || len(key) > 128 || len(withdrawKey) > 128 || withdrawKey == key {
		return Refusal(CodeInvalidRequest), nil, nil
	}
	now := uint64(b.now().Unix())
	if expiresAtUnix <= now {
		return Refusal(CodeInvalidRequest), nil, nil
	}
	record, refusal := b.journaled(ctx, recipient, key, withdrawKey, expiresAtUnix, raw, frame.Kind, class, now)
	if refusal != nil {
		return *refusal, nil, nil
	}
	journaledFrame, err := packetPayload(record.Packet)
	if err != nil {
		return Retry(), nil, nil
	}
	_, err = b.lane.Queue(ctx, key, record.Packet, record.Deadline)
	if err == nil && record.InFile {
		// The lane holds the packet now: the journal keeps only its header.
		if dropErr := b.journal.dropPacket(key); dropErr != nil {
			b.report("drop a queued packet from the journal", dropErr)
		}
	}
	if err != nil {
		switch {
		case errors.Is(err, agentcarrier.ErrExpired), errors.Is(err, agentcarrier.ErrConflict),
			errors.Is(err, agentcarrier.ErrRefused):
			return Refusal(CodeInvalidRequest), journaledFrame, nil
		case errors.Is(err, agentcarrier.ErrCapacity):
			return Refusal(CodePeerCap), journaledFrame, nil
		default:
			return Retry(), journaledFrame, nil
		}
	}
	view, err := b.scheduler.Advance(ctx, key, b.contact(recipient))
	if err != nil {
		return Retry(), journaledFrame, nil
	}
	b.drive(key, recipient)
	switch {
	case view.Copies > 0:
	case view.State == "abandoned":
		return Refusal(CodeInvalidRequest), journaledFrame, nil
	default:
		return Retry(), journaledFrame, nil
	}
	if record.Withdraw != "" {
		if err := b.settle(ctx, record.Withdraw); err != nil {
			return Retry(), journaledFrame, nil
		}
	}
	ttl := view.TTLSeconds
	if ttl == 0 || ttl > MaxRelayTTLSeconds {
		ttl = MaxRelayTTLSeconds
	}
	return Outcome{Result: ResultCarried,
		RelayTTLSeconds: ttl}, journaledFrame, nil
}

// journaled returns the record of a key, signing and creating it if there is
// none. The key's lock spans the read, the signature and the exclusive
// create, so two callers of one key never sign it twice; a create that finds
// a record another process wrote keeps that record.
func (b *Builtin) journaled(ctx context.Context, recipient, key, withdrawKey string, expiresAtUnix uint64,
	raw []byte, kind uint8, class string, now uint64) (carried, *Outcome) {
	unlock := b.journal.keys.lock(key)
	defer unlock()
	record, found, err := b.journal.get(key)
	if err != nil {
		retry := Retry()
		return carried{}, &retry
	}
	if !found {
		lifetime := PacketLifetime
		if kind == relayframe.KindDeliveryAck || kind == relayframe.KindEvidence {
			lifetime = AckPacketLifetime
		}
		deadline := min(expiresAtUnix, now+uint64(lifetime/time.Second))
		packet, err := b.sign(ctx, recipient, raw, now)
		if err != nil {
			b.report("sign a packet", err)
			retry := Retry()
			return carried{}, &retry
		}
		// The signed bytes are journaled before the lane sees them, so a retry
		// after a crash queues these bytes again instead of a new signature.
		record, err = b.journal.create(carried{Key: key, Recipient: recipient, Packet: packet, Deadline: deadline,
			Withdraw: withdrawKey, Class: class}, now)
		if err != nil {
			if errors.Is(err, errJournalFull) {
				refusal := Refusal(CodePeerCap)
				return carried{}, &refusal
			}
			retry := Retry()
			return carried{}, &retry
		}
	}
	if record.Recipient != recipient {
		refusal := Refusal(CodeInvalidRequest)
		return carried{}, &refusal
	}
	if record.Packet == nil {
		packet, err := b.journaledPacket(ctx, record)
		if err != nil {
			b.report("load a journaled packet", err)
			retry := Retry()
			return carried{}, &retry
		}
		record.Packet = packet
	}
	return record, nil
}

// journaledPacket loads the signed packet of a record: from the record file
// while it holds it, else from the lane, which then holds the only copy. The
// bytes must be the ones the header names.
func (b *Builtin) journaledPacket(ctx context.Context, record carried) ([]byte, error) {
	if record.InFile {
		return b.journal.packet(record.Key)
	}
	packet, err := b.lane.Packet(ctx, record.Key)
	if err != nil {
		return nil, err
	}
	if len(packet) != record.PacketBytes || packetDigest(packet) != record.PacketSHA256 {
		return nil, errors.New("the lane's packet is not the journaled one")
	}
	return packet, nil
}

func packetPayload(raw []byte) ([]byte, error) {
	packet, err := agentpacket.DecodeJSON(raw)
	if err != nil {
		return nil, err
	}
	return packet.Payload, nil
}

// sign builds and signs the chat packet that carries one frame. Its sequence
// is above every sequence the lane signed before.
func (b *Builtin) sign(ctx context.Context, recipient string, frame []byte, now uint64) ([]byte, error) {
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return nil, err
	}
	nano := b.now().UnixNano()
	if nano < 0 {
		nano = 0
	}
	sequence, err := b.journal.nextSequence(uint64(nano))
	if err != nil {
		return nil, err
	}
	signed, err := b.config.SignPacket(ctx, agentpacket.Packet{SenderAgentID: b.config.Lane.AgentID,
		RecipientAgentID: recipient, CapabilityID: agentpacketseal.KeyCardCapability, Sequence: sequence,
		Nonce: nonce, Payload: bytes.Clone(frame), CreatedAtUnix: now})
	if err != nil {
		return nil, err
	}
	if signed.SenderAgentID != b.config.Lane.AgentID || signed.RecipientAgentID != recipient ||
		!bytes.Equal(signed.Payload, frame) {
		return nil, ErrConfig
	}
	return agentpacket.EncodeJSON(signed)
}

// report hands a background failure to the daemon's report hook.
func (b *Builtin) report(what string, err error) {
	if err == nil || b.config.Report == nil {
		return
	}
	b.config.Report("messenger transport: "+what, err)
}

// Withdraw settles a carried generation: the lane stops depositing it and
// withdraws its stored envelopes from every relay that holds them.
func (b *Builtin) Withdraw(ctx context.Context, recipient, key string) (Outcome, error) {
	if ctx == nil || b == nil {
		return Retry(), ErrConfig
	}
	record, found, err := b.journal.get(key)
	if err != nil {
		return Retry(), nil
	}
	if !found {
		return Outcome{Result: ResultWithdrawn}, nil
	}
	if record.Recipient != recipient {
		return Refusal(CodeInvalidRequest), nil
	}
	if err := b.settle(ctx, key); err != nil {
		return Retry(), nil
	}
	return Outcome{Result: ResultWithdrawn}, nil
}

// Settled is called once the recipient acknowledged a delivery: every
// generation of it is settled, so no relay receives it again.
func (b *Builtin) Settled(ctx context.Context, recipient string, keys []string) error {
	var errs []error
	for _, key := range keys {
		record, found, err := b.journal.get(key)
		if err != nil {
			errs = append(errs, err)
			continue
		}
		if !found || record.Recipient != recipient {
			continue
		}
		errs = append(errs, b.settle(ctx, key))
	}
	return errors.Join(errs...)
}

// settle completes one delivery, lets the scheduler withdraw its envelopes and
// stops its driver.
func (b *Builtin) settle(ctx context.Context, key string) error {
	record, found, err := b.journal.get(key)
	if err != nil || !found {
		return err
	}
	if !record.Settled {
		if err := b.lane.Complete(ctx, key); err != nil {
			return err
		}
		record.Settled = true
		if err := b.journal.update(record); err != nil {
			return err
		}
	}
	b.mu.Lock()
	if cancel, ok := b.drivers[key]; ok {
		cancel()
		delete(b.drivers, key)
	}
	b.mu.Unlock()
	_, err = b.scheduler.Advance(ctx, key, b.contact(record.Recipient))
	return err
}

// RoomCards keeps the cards a room's roster taught, each only once it
// verifies as its Agent's chat card. A card is what a delivery is sealed to,
// never a route; the route still comes from the member's hint.
func (b *Builtin) RoomCards(ctx context.Context, _ string, _ uint64, cards []RoomCard) (Outcome, error) {
	var refused []string
	for _, card := range cards {
		if b.LearnCard(ctx, card.AgentID, card.Card) != nil {
			refused = append(refused, card.AgentID)
		}
	}
	return Outcome{Result: ResultApplied,
		RefusedAgentIDs: refused}, nil
}

// ForgetRoomCards keeps the cards: a kept card grants nothing, and another
// admission of the member may still need it.
func (b *Builtin) ForgetRoomCards(context.Context, string, []string) (Outcome, error) {
	return Outcome{Result: ResultApplied}, nil
}

// ContactCredential returns the contact credential this lane issues to an
// admitted peer, with its holder seed, for the credential field of the frames
// the daemon builds (9.3). ok is false for a peer that is not admitted.
func (b *Builtin) ContactCredential(ctx context.Context, peer string) (wire []byte,
	seed [relayframe.HolderSeedBytes]byte, ok bool, err error) {
	if err := b.config.Admitted(ctx, peer); err != nil {
		if errors.Is(err, agentcarrier.ErrRefused) {
			return nil, seed, false, nil
		}
		return nil, seed, false, err
	}
	credential, err := b.credentials.IssueContact(ctx, peer)
	if err != nil {
		if errors.Is(err, agentcarrier.ErrRefused) {
			return nil, seed, false, nil
		}
		return nil, seed, false, err
	}
	wire, holder, err := credential.ExportForSealedPacket()
	if err != nil || len(holder) != relayframe.HolderSeedBytes || len(wire) > relayframe.MaxCredentialBytes {
		return nil, seed, false, agentcarrier.ErrRefused
	}
	copy(seed[:], holder)
	clear(holder)
	return wire, seed, true, nil
}

// store is the lane's durable inbox: it hands the frame to the daemon and
// returns nil only once the daemon holds a durable result. A permanent
// refusal is reported as agentcarrier.ErrRefused, so the lane settles the
// envelope; anything else leaves it at its relay for the next pass.
func (b *Builtin) store(ctx context.Context, raw []byte) error {
	b.mu.Lock()
	inbound := b.inbound
	b.mu.Unlock()
	if inbound == nil {
		return ErrNotAttached
	}
	packet, err := agentpacket.DecodeJSON(raw)
	if err != nil {
		return agentcarrier.ErrRefused
	}
	frame, err := relayframe.Decode(packet.Payload)
	if err != nil {
		return agentcarrier.ErrRefused
	}
	var response Outcome
	if frame.Kind == relayframe.KindDeliveryAck {
		response = inbound.DeliveryAck(ctx, packet.SenderAgentID, packet.Payload)
	} else {
		response = inbound.Deliver(ctx, packet.SenderAgentID, packet.Payload)
	}
	switch response.Result {
	case ResultRetry:
		return errors.New("the Messenger daemon asked for a retry")
	case ResultRefused:
		return agentcarrier.ErrRefused
	}
	admitted := admittedFrame(frame.Kind, response)
	if admitted && len(frame.Card) > 0 {
		if err := b.LearnCard(ctx, packet.SenderAgentID, frame.Card); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			b.report("learn a peer card", err)
		}
		// The resolver keeps the verified card beside the peer's hint, so the
		// reply and the credential below route to it. A failure leaves the
		// route to the next delivery's resolution.
		if _, err := b.resolver.Resolve(ctx, packet.SenderAgentID, b.contact(packet.SenderAgentID)); err != nil {
			if ctx.Err() != nil {
				return ctx.Err()
			}
			b.report("resolve a peer", err)
		}
	}
	if len(frame.Credential) > 0 {
		b.takeCredential(ctx, raw, admitted)
	}
	if response.Result == ResultAck && len(response.AckFrameData) > 0 {
		b.reply(ctx, packet, response.AckFrameData)
	}
	return nil
}

// takeCredential accepts a contact credential only from a frame the daemon
// admitted (a copy it accepted, holds or already had, or an admitted
// evidence frame), and only through the credential manager, which verifies
// the packet again, requires business admission and that the credential's
// delegation names the packet's sender. Anything else is refused and not
// stored; the frame itself stands.
func (b *Builtin) takeCredential(ctx context.Context, raw []byte, admitted bool) {
	err := agentcarrier.ErrRefused
	if admitted {
		err = b.credentials.ReceiveContact(ctx, raw, extractCredential, b.resolver)
	}
	b.mu.Lock()
	defer b.mu.Unlock()
	if err == nil {
		b.taken++
	} else {
		b.refused++
	}
}

// admittedFrame reports whether the daemon admitted the frame's sender for
// it: a copy it accepted, holds or already had, an admitted evidence frame,
// or a delivery acknowledgement it verified and applied. An acknowledgement
// is how a peer that only receives returns its credential; the credential
// manager still requires business admission of the peer.
func admittedFrame(kind uint8, response Outcome) bool {
	if kind == relayframe.KindDeliveryAck {
		return response.Result == ResultApplied
	}
	return response.Result == ResultAdmitted ||
		response.Result == ResultAck && (response.AckOutcome == "accepted" ||
			response.AckOutcome == "duplicate" || response.AckOutcome == "held")
}

// extractCredential decodes only the credential field of a verified packet.
func extractCredential(packet agentpacket.Packet) ([]byte, []byte, error) {
	frame, err := relayframe.Decode(packet.Payload)
	if err != nil || len(frame.Credential) == 0 {
		return nil, nil, agentcarrier.ErrRefused
	}
	seed := bytes.Clone(frame.HolderSeed[:])
	return frame.Credential, seed, nil
}

// reply carries the daemon's acknowledgement frame back to the packet's
// sender. Its key derives from the answered packet's nonce, so a delivery
// repeated while the first acknowledgement lives gets that acknowledgement
// again, not a second signature.
//
// Every generation of a copy carries the same packet, so its nonce does not
// change. Once the first acknowledgement has expired (an hour, while a copy
// is re-deposited at 80 % of the relay TTL), its key names a record the lane
// can no longer queue. The next generation is how the sender recovers a lost
// acknowledgement, so that delivery is answered under a key of the current
// acknowledgement window instead: one fresh acknowledgement per window.
//
// An acknowledgement to a peer that is not admitted is a stranger's record:
// it takes the strangers' bounded share of the journal, never the capacity
// of this installation's own sends.
func (b *Builtin) reply(ctx context.Context, packet agentpacket.Packet, frame []byte) {
	class := classOwn
	if err := b.config.Admitted(ctx, packet.SenderAgentID); err != nil {
		class = classStrangerAck
	}
	now := b.now()
	key := b.ackKey(packet.Nonce, now)
	expires := uint64(now.Add(AckPacketLifetime).Unix())
	background := b.background()
	b.replies.Add(1)
	go func() {
		defer b.replies.Done()
		call, cancel := context.WithTimeout(background, agentcarrier.CallTimeout)
		defer cancel()
		// A second delivery of one packet answers under the same key; the
		// acknowledgement journaled first is the one carried.
		response, _, err := b.carry(call, packet.SenderAgentID, key, "", expires, frame, class)
		if err != nil {
			b.report("carry an acknowledgement", err)
		} else if response.Result == ResultRefused {
			b.report("carry an acknowledgement", errors.New("refused: "+string(response.Code)))
		}
	}()
}

// ackKey returns the journal key of the acknowledgement answering a packet
// with this nonce at now: the nonce's own key while no record of it exists or
// its record is still live, else the key of now's acknowledgement window. A
// record whose state cannot be read keeps the nonce's key, so the carry
// reports that failure instead of signing past it.
func (b *Builtin) ackKey(nonce [32]byte, now time.Time) string {
	seed := append([]byte(canon.DomainBuiltinAckKey), nonce[:]...)
	key := "ack-" + canon.Digest(seed)[len("sha256:"):]
	record, found, err := b.journal.get(key)
	if err != nil || !found || now.Unix() < 0 || record.Deadline > uint64(now.Unix()) {
		return key
	}
	window := uint64(now.Unix()) / uint64(AckPacketLifetime/time.Second)
	seed = binary.BigEndian.AppendUint64(seed, window)
	return "ack-" + canon.Digest(seed)[len("sha256:"):]
}

func (b *Builtin) background() context.Context {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runCtx != nil {
		return b.runCtx
	}
	return context.Background()
}

// drive runs the scheduler for one delivery until it is complete, abandoned
// or settled: the second copy and later generations are its, not the
// daemon's call.
func (b *Builtin) drive(key, recipient string) {
	b.mu.Lock()
	defer b.mu.Unlock()
	if b.runCtx == nil {
		return
	}
	if _, running := b.drivers[key]; running || len(b.drivers) >= maxTrackedDelivery {
		return
	}
	ctx, cancel := context.WithCancel(b.runCtx)
	b.drivers[key] = cancel
	go func() {
		defer func() {
			b.mu.Lock()
			delete(b.drivers, key)
			b.mu.Unlock()
			cancel()
		}()
		contact := func(context.Context) (agentcarrier.Route, error) { return b.contact(recipient), nil }
		if _, err := b.scheduler.RunDelivery(ctx, key, contact); err != nil && ctx.Err() == nil {
			b.report("drive a delivery", err)
		}
	}()
}

// Run polls the lane's relays, publishes its hint, refreshes its card file,
// resumes the drivers of journaled deliveries and prunes, until ctx ends.
func (b *Builtin) Run(ctx context.Context) error {
	b.mu.Lock()
	b.runCtx = ctx
	b.mu.Unlock()
	records, err := b.journal.list()
	if err != nil {
		return err
	}
	for _, record := range records {
		if !record.Settled && record.Deadline > uint64(b.now().Unix()) {
			b.drive(record.Key, record.Recipient)
		}
	}
	var group sync.WaitGroup
	group.Add(1)
	go func() {
		defer group.Done()
		b.waitLoop(ctx)
	}()
	b.refresh(ctx)
	poll := time.NewTicker(agentcarrier.PollInterval)
	publish := time.NewTicker(publishInterval)
	maintain := time.NewTicker(maintenanceEvery)
	defer poll.Stop()
	defer publish.Stop()
	defer maintain.Stop()
	for {
		select {
		case <-ctx.Done():
			group.Wait()
			return ctx.Err()
		case <-poll.C:
			if _, err := b.lane.Poll(ctx); err != nil && ctx.Err() == nil {
				b.report("poll the relays", err)
			}
		case <-publish.C:
			b.refresh(ctx)
		case <-maintain.C:
			b.prune(ctx)
		}
	}
}

// waitLoop keeps one long poll at the lane's first relay.
func (b *Builtin) waitLoop(ctx context.Context) {
	relays := b.config.Lane.Relays
	if len(relays) == 0 {
		return
	}
	for ctx.Err() == nil {
		if _, err := b.lane.Wait(ctx, relays[0], waitSeconds); err != nil {
			if ctx.Err() == nil {
				b.report("wait at the first relay", err)
			}
			timer := time.NewTimer(agentcarrier.PollInterval)
			select {
			case <-ctx.Done():
				timer.Stop()
				return
			case <-timer.C:
			}
		}
	}
}

// refresh republishes the hint when due and writes the current card for the
// daemon's frames.
func (b *Builtin) refresh(ctx context.Context) {
	if err := b.followEvidence(); err != nil {
		b.report("follow the relay evidence", err)
		return
	}
	if _, err := b.publisher.Publish(ctx); err != nil {
		if ctx.Err() != nil {
			return
		}
		b.report("publish the hint", err)
	}
	// A relay that was unavailable when the owner revoked a contact learns
	// the revocation on a later pass, and so does a relay the lane has
	// started or stopped using since, within its section 9.4 window (6.3).
	if targets, err := b.lane.RevocationTargets(ctx); err != nil {
		b.report("read the revocation relays", err)
	} else if err := b.credentials.RetryRevocations(ctx, targets); err != nil && ctx.Err() == nil {
		b.report("retry contact revocations", err)
	}
	card, err := b.lane.CurrentCard(ctx)
	if err != nil {
		b.report("read the current card", err)
		return
	}
	b.mu.Lock()
	same := bytes.Equal(card.Packet, b.lastCard)
	b.mu.Unlock()
	if same {
		return
	}
	if err := writePrivate(b.config.CardPath, card.Packet); err != nil {
		b.report("write the card file", err)
		return
	}
	b.mu.Lock()
	b.lastCard = bytes.Clone(card.Packet)
	b.mu.Unlock()
}

// Refresh runs one publication and card refresh now.
func (b *Builtin) Refresh(ctx context.Context) { b.refresh(ctx) }

// RevokeContact revokes every live contact credential this lane issued to
// peer, at every relay of its live hints and of its retired ones within their
// section 9.4 window, on the owner's decision (Messenger Transport V2 section
// 6.3). It reports the relays that confirmed it and those that will be
// retried on the refresh schedule; ok is false when the lane holds no live
// contact credential for peer and no revocation of it. The peer is issued no
// new one while the revocation stands; its stored envelopes stay until
// acknowledged.
func (b *Builtin) RevokeContact(ctx context.Context, peer string) (confirmed, pending []string, ok bool, err error) {
	targets, err := b.lane.RevocationTargets(ctx)
	if err != nil {
		return nil, nil, false, err
	}
	view, ok, err := b.credentials.RevokeContact(ctx, peer, targets)
	if !ok {
		return nil, nil, false, err
	}
	// A relay that did not answer is retried; the journaled revocation is
	// what the owner decided, so a partial pass is not an error here.
	if err != nil && len(view.Confirmed)+len(view.Pending) == 0 {
		return nil, nil, true, err
	}
	return view.Confirmed, view.Pending, true, nil
}

// StandingRevocation reports the arm of the lane's standing revocation of
// peer, which an owner contacts.add lifts by naming it (Messenger Transport
// V2 section 13.3). It only reads. standing is false when none stands.
func (b *Builtin) StandingRevocation(ctx context.Context, peer string) (arm string, standing bool, err error) {
	return b.credentials.StandingRevocation(ctx, peer)
}

// RevocationLifted reports whether the lane's standing revocation of peer is
// lifted now, by the bar it applies when it issues a contact credential. It
// only reads; it is false when no revocation stands.
func (b *Builtin) RevocationLifted(ctx context.Context, peer string) (bool, error) {
	return b.credentials.RevocationLifted(ctx, peer)
}

// CurrentCard returns the lane's current chat card packet, issuing one
// through the lane's card signer when none covers now. It publishes nothing.
func (b *Builtin) CurrentCard(ctx context.Context) ([]byte, error) {
	card, err := b.lane.CurrentCard(ctx)
	if err != nil {
		return nil, err
	}
	return bytes.Clone(card.Packet), nil
}

// prune drops settled or expired records of every store.
func (b *Builtin) prune(ctx context.Context) {
	now := uint64(b.now().Unix())
	if records, err := b.journal.list(); err == nil {
		for _, record := range records {
			// Every record is kept as long as the lane keeps its key, so the
			// strangers' share bounds what the lane holds for strangers too.
			if record.Deadline+uint64(agentcarrier.KeyRetention/time.Second) <= now {
				if err := b.journal.remove(record.Key); err != nil {
					continue
				}
			}
		}
	}
	for _, prune := range []func(context.Context) error{b.scheduler.Prune, b.lane.Prune, b.credentials.Prune} {
		if err := prune(ctx); err != nil && ctx.Err() != nil {
			return
		}
	}
}
