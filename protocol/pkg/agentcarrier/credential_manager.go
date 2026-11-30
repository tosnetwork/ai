package agentcarrier

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"slices"
	"sort"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

const ContactLifetime = 3 * 24 * time.Hour

// Admission is the lane's business admission decision, not a relay quota or a
// transport delegation. ErrRefused denies admission; other errors are transient.
// A refusal never creates a contact credential.
type Admission func(context.Context, string) error
type CredentialManager struct {
	config   Config
	store    *routingStore
	key      ed25519.PrivateKey
	admitted Admission
	// roster reports whether the installation's config roster names a peer;
	// nil means no roster. A revocation outlives its credentials only while
	// the roster still names the peer (an owner removal does not lapse).
	roster func(string) bool
	// notice reports an operator-visible condition; nil discards it.
	notice func(string)
	// lift reports whether the owner lifted the revocation of a peer with a
	// given arm (Messenger Transport V2 sections 6.3 and 13.3); nil means
	// nothing lifts a revocation.
	lift RevocationLift
}

// RevocationLift reports whether the owner contact set holds a lift of the
// revocation of peer that names arm. An error refuses the issue: it never
// counts as lifted.
type RevocationLift func(peer, arm string) (bool, error)

// SetRevocationLift installs the owner lift predicate. Call it before the
// manager is used.
func (m *CredentialManager) SetRevocationLift(lift RevocationLift) {
	m.lift = lift
}

// SetRoster installs the config-roster predicate and the notice sink. Call
// it before the manager is used.
func (m *CredentialManager) SetRoster(roster func(string) bool, notice func(string)) {
	m.roster, m.notice = roster, notice
}

func (m *CredentialManager) report(text string) {
	if m.notice != nil {
		m.notice(text)
	}
}

type authorityRecord struct {
	Delegation []byte `json:"delegation"`
	Seed       []byte `json:"seed"`
}

// The direct path reuses this lane's protected transport key. No key bytes
// cross the sidecar control socket or a new custody boundary.
func (m *CredentialManager) SignDirectHello(ctx context.Context, h agenttransport.Hello) (agenttransport.Hello, error) {
	if err := ctx.Err(); err != nil {
		return agenttransport.Hello{}, err
	}
	raw, err := h.Delegation.Encode()
	if err != nil || !bytes.Equal(raw, m.config.Delegation) {
		return agenttransport.Hello{}, ErrRefused
	}
	return agenttransport.SignHello(h, m.key)
}
func (m *CredentialManager) SignDirectReceipt(ctx context.Context, r agenttransport.Receipt) (agenttransport.Receipt, error) {
	if err := ctx.Err(); err != nil {
		return agenttransport.Receipt{}, err
	}
	d, err := agenttransport.DecodeDelegation(m.config.Delegation)
	if err != nil {
		return agenttransport.Receipt{}, ErrRefused
	}
	return agenttransport.SignReceipt(r, d, m.key)
}

type credentialRecord struct {
	Peer   string   `json:"peer"`
	Relays []string `json:"relays"`
	Wire   []byte   `json:"wire"`
	Seed   []byte   `json:"seed"`
	Issued uint64   `json:"issued"`
	Until  uint64   `json:"until"`
	// Previous lists the still-live contact credentials this one renewed,
	// so that a revocation names every credential the peer may still hold.
	Previous []supersededCredential `json:"previous,omitempty"`
	// Targets are the relays a revocation must reach (revoked records only).
	Targets []RelayTarget `json:"targets,omitempty"`
	// Arm identifies one journaling of a revocation (revoked records only):
	// drawn fresh at every owner removal, it is what an owner lift names.
	Arm string `json:"arm,omitempty"`
}

func (m *CredentialManager) Format(s fmt.State, _ rune) {
	if _, e := s.Write([]byte("[carrier credential manager]")); e != nil {
		return
	}
}
func (m *CredentialManager) MarshalJSON() ([]byte, error) { return nil, ErrRefused }
func OpenCredentialManager(ctx context.Context, c Config, key ed25519.PrivateKey, admitted Admission) (*CredentialManager, error) {
	if c.Verifier == nil || c.Verifier.NetworkIdentity() == ([3]string{}) || admitted == nil || !validRelays(c.Relays) || len(key) != ed25519.PrivateKeySize {
		return nil, ErrConfig
	}
	d, e := agenttransport.DecodeDelegation(c.Delegation)
	if e != nil || d.AgentID() != c.AgentID || !bytes.Equal(d.TransportKey[:], key[32:]) || !bytes.Equal(ed25519.NewKeyFromSeed(key[:32]), key) {
		return nil, ErrConfig
	}
	if c.Now == nil {
		c.Now = time.Now
	}
	id := identity{"tos.service.carrier.lane.v2", c.AgentID, c.Kind, c.Verifier.NetworkIdentity()}
	if c.Kind != Rail && c.Kind != Chat {
		return nil, ErrConfig
	}
	store, e := openRoutingStore(filepath.Join(c.StateDir, "credentials-"+string(c.Kind)), id)
	if e != nil {
		return nil, e
	}
	fail := func(err error) (*CredentialManager, error) { return nil, errors.Join(err, store.Close()) }
	var record authorityRecord
	e = store.read(routingName("authority"), &record)
	if errors.Is(e, os.ErrNotExist) {
		index, err := store.index()
		if err != nil || len(index.Names) != 0 {
			return fail(ErrStorage)
		}
		record = authorityRecord{bytes.Clone(c.Delegation), bytes.Clone(key[:32])}
		e = store.write(routingName("authority"), record)
	}
	if e != nil {
		clear(record.Seed)
		return fail(ErrStorage)
	}
	stored, decodeErr := agenttransport.DecodeDelegation(record.Delegation)
	if decodeErr != nil || stored.AgentID() != c.AgentID || len(record.Seed) != ed25519.SeedSize || !bytes.Equal(ed25519.NewKeyFromSeed(record.Seed)[32:], stored.TransportKey[:]) {
		clear(record.Seed)
		return fail(ErrStorage)
	}
	if !bytes.Equal(record.Delegation, c.Delegation) {
		// Rotation is authorized by a new finalized delegation, never merely by a
		// runtime key argument. Old peer grants remain independently verifiable.
		if _, _, err := c.Verifier.VerifyDelegationUntil(ctx, c.Delegation, agenttransport.Relay); err != nil {
			clear(record.Seed)
			return fail(ErrTransportRevoked)
		}
		clear(record.Seed)
		record = authorityRecord{bytes.Clone(c.Delegation), bytes.Clone(key[:32])}
		if err := store.write(routingName("authority"), record); err != nil {
			clear(record.Seed)
			return fail(err)
		}
	} else if !bytes.Equal(record.Seed, key[:32]) {
		clear(record.Seed)
		return fail(ErrStorage)
	}

	clear(record.Seed)
	c.Delegation = bytes.Clone(c.Delegation)
	c.Relays = append([]string(nil), c.Relays...)
	return &CredentialManager{config: c, store: store, key: bytes.Clone(key), admitted: admitted}, nil
}
func (m *CredentialManager) Close() error { clear(m.key); return m.store.Close() }
func (m *CredentialManager) authority(ctx context.Context) (agenttransport.Delegation, time.Time, error) {
	d, until, e := m.config.Verifier.VerifyDelegationUntil(ctx, m.config.Delegation, agenttransport.Relay)
	if e != nil {
		return d, until, ErrTransportRevoked
	}
	return d, until, nil
}
func (m *CredentialManager) current(record credentialRecord) (Credential, error) {
	if len(record.Seed) != ed25519.SeedSize {
		return Credential{}, ErrStorage
	}
	c, e := NewCredential(record.Wire, ed25519.NewKeyFromSeed(record.Seed))
	if e != nil {
		return c, ErrStorage
	}
	decoded, e := agenttransport.DecodeCredential(record.Wire)
	if e != nil {
		return c, ErrStorage
	}
	until, e := decoded.NotAfter()
	if e != nil || until != record.Until || record.Issued >= until {
		return c, ErrStorage
	}
	return c, nil
}

type authorizationDeadline struct {
	FreshUntil time.Time
	Until      uint64
}

func (a authorizationDeadline) check(now time.Time) error {
	if now.Unix() < 0 || !now.Before(a.FreshUntil) {
		return ErrUnavailable
	}
	if uint64(now.Unix()) >= a.Until {
		return ErrTransportRevoked
	}
	return nil
}
func (m *CredentialManager) liveCredential(ctx context.Context, c Credential, pass authorizationDeadline) (Credential, error) {
	now := m.config.Now()
	if e := pass.check(now); e != nil {
		return Credential{}, e
	}
	if ctx.Err() != nil {
		return Credential{}, ErrUnavailable
	}
	decoded, e := agenttransport.DecodeCredential(c.wire)
	if e != nil {
		return Credential{}, ErrStorage
	}
	until, e := decoded.NotAfter()
	if e != nil {
		return Credential{}, ErrStorage
	}
	if uint64(now.Unix()) >= until {
		return Credential{}, ErrUnavailable
	}
	return c, nil
}
func (m *CredentialManager) issue(ctx context.Context, peer string, owner bool, output *authorizationDeadline) (Credential, error) {
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	d, fresh, e := m.authority(ctx)
	if e != nil {
		return Credential{}, e
	}
	pass := authorizationDeadline{FreshUntil: fresh, Until: d.NotAfter}
	if output != nil {
		*output = pass
	}
	if !owner {
		if _, e = agentpacketseal.AgentDigest(peer); e != nil {
			return Credential{}, ErrRefused
		}
		if e = m.admitted(ctx, peer); e != nil {
			if errors.Is(e, ErrRefused) {
				return Credential{}, ErrRefused
			}
			return Credential{}, ErrUnavailable
		}
	}
	name := routingName("issued/" + peer)
	if owner {
		name = routingName("owner/" + peer)
		if !validRelays([]string{peer}) {
			return Credential{}, ErrConfig
		}
	}
	if e = m.store.lock(ctx); e != nil {
		return Credential{}, e
	}
	defer m.store.unlock()
	now := m.config.Now()
	if now.Unix() < 0 || !now.Before(fresh) || uint64(now.Unix()) >= d.NotAfter {
		return Credential{}, ErrTransportRevoked
	}
	seconds := uint64(now.Unix())
	if !owner {
		// A standing owner revocation (section 6.3) bars a new contact
		// credential until Prune retires the record, or while an owner lift
		// names its current arm and the config roster does not name the
		// peer.
		revoked, e := m.barredLocked(peer)
		if e != nil {
			return Credential{}, e
		}
		if revoked {
			return Credential{}, ErrRefused
		}
	}
	var previous credentialRecord
	e = m.store.read(name, &previous)
	if e == nil {
		credential, err := m.current(previous)
		clear(previous.Seed)
		if previous.Peer != peer || !bytes.Equal(credential.wire, previous.Wire) {
			return Credential{}, ErrStorage
		}
		decoded, decodeErr := agenttransport.DecodeCredential(previous.Wire)
		if decodeErr != nil {
			return Credential{}, ErrStorage
		}
		previousDelegation, decodeErr := decoded.DelegationBytes()
		if decodeErr != nil {
			return Credential{}, ErrStorage
		}
		oldAuthority, decodeErr := agenttransport.DecodeDelegation(previousDelegation)
		if decodeErr != nil || oldAuthority.AgentID() != m.config.AgentID {
			return Credential{}, ErrStorage
		}
		if err != nil {
			return Credential{}, err
		}
		threshold := (previous.Until - previous.Issued) / 2
		if owner {
			threshold = min(threshold, 60)
		}
		if bytes.Equal(previousDelegation, m.config.Delegation) && previous.Until > seconds && previous.Until-seconds > threshold {
			return m.liveCredential(ctx, credential, pass)
		}
		if !owner && bytes.Equal(previousDelegation, m.config.Delegation) && previous.Until > seconds &&
			liveSuperseded(previous, seconds) >= maxSuperseded {
			// Every live credential must stay revocable in one request, so a
			// renewal that would push one out is refused: the current
			// credential stays in use until older ones have expired.
			m.report("contact credential renewal refused: the superseded-credential bound is full")
			return m.liveCredential(ctx, credential, pass)
		}
	} else if !errors.Is(e, os.ErrNotExist) {
		return Credential{}, e
	}
	duration := uint64(ContactLifetime / time.Second)
	if owner {
		duration = 3600
	}
	duration = min(duration, uint64(d.MaxCredentialSeconds), d.NotAfter-seconds)
	if duration == 0 {
		return Credential{}, ErrTransportRevoked
	}
	public, holder, e := ed25519.GenerateKey(rand.Reader)
	if e != nil {
		return Credential{}, ErrUnavailable
	}
	defer clear(holder)
	caveats := []agenttransport.Caveat{agenttransport.NotBeforeCaveat(seconds), agenttransport.NotAfterCaveat(seconds + duration)}
	if owner {
		caveats = append(caveats, agenttransport.OperationsCaveat(agenttransport.OperationList|agenttransport.OperationFetch|agenttransport.OperationPublish|agenttransport.OperationRevoke), agenttransport.RelayCaveat(peer))
	} else {
		var lane [16]byte
		if len(previous.Wire) > 0 {
			old, e := agenttransport.DecodeCredential(previous.Wire)
			if e != nil {
				return Credential{}, ErrStorage
			}
			var explicit bool
			lane, explicit, e = old.Lane()
			if e != nil || !explicit {
				return Credential{}, ErrStorage
			}
		} else if _, e = rand.Read(lane[:]); e != nil || lane == ([16]byte{}) {
			return Credential{}, ErrUnavailable
		}
		caveats = append(caveats, agenttransport.OperationsCaveat(agenttransport.OperationDeposit), agenttransport.LaneCaveat(lane), agenttransport.MaxEnvelopesCaveat(64), agenttransport.MaxEnvelopeBytesCaveat(agenttransport.MaxEnvelopeBytes), agenttransport.MaxLaneBytesCaveat(16<<20))
	}
	raw, e := agenttransport.IssueCredential(m.config.Delegation, m.key, public, caveats)
	if e != nil {
		return Credential{}, ErrRefused
	}
	record := credentialRecord{Peer: peer, Relays: []string{}, Wire: raw, Seed: bytes.Clone(holder[:32]), Issued: seconds, Until: seconds + duration}
	defer clear(record.Seed)
	if !owner && len(previous.Wire) > 0 {
		// A renewal does not end the credential it replaces: that one stays
		// valid until its own expiry, so a revocation must still name it.
		superseded, e := supersede(previous, seconds)
		if e != nil {
			return Credential{}, e
		}
		record.Previous = superseded
	}
	if !m.config.Now().Before(fresh) {
		return Credential{}, ErrTransportRevoked
	}
	if e = m.writeCredential(ctx, name, record); e != nil {
		return Credential{}, e
	}
	credential, e := NewCredential(raw, holder)
	if e != nil {
		return Credential{}, e
	}
	return m.liveCredential(ctx, credential, pass)
}
func (m *CredentialManager) ownerAuthorization(ctx context.Context, relay string) (Credential, authorizationDeadline, error) {
	var pass authorizationDeadline
	c, e := m.issue(ctx, relay, true, &pass)
	return c, pass, e
}
func (m *CredentialManager) Owner(ctx context.Context, relay string) (Credential, error) {
	return m.issue(ctx, relay, true, nil)
}

// IssueContact returns secret material only in an opaque value. The lane exports
// it solely into its signed, sealed business packet and repeats until admitted.
func (m *CredentialManager) IssueContact(ctx context.Context, peer string) (Credential, error) {
	return m.issue(ctx, peer, false, nil)
}
func (c Credential) ExportForSealedPacket() ([]byte, []byte, error) {
	if len(c.holder) != 64 {
		return nil, nil, ErrRefused
	}
	return bytes.Clone(c.wire), bytes.Clone(c.holder[:32]), nil
}

// ExtractContact must decode only the credential fields of this verified packet.
// It cannot provide a route: routing still runs the resolver's steps 1..3.
type ExtractContact func(agentpacket.Packet) (wire, holderSeed []byte, err error)

func (m *CredentialManager) ReceiveContact(ctx context.Context, packetBytes []byte, extract ExtractContact, routes *Resolver) error {
	if extract == nil || routes == nil || m.config.VerifyPacket == nil {
		return ErrConfig
	}
	p, e := packet(packetBytes)
	if e != nil || p.RecipientAgentID != m.config.AgentID {
		return ErrRefused
	}
	if e = m.config.VerifyPacket(ctx, p); e != nil {
		if errors.Is(e, ErrRefused) {
			return ErrRefused
		}
		return ErrUnavailable
	}
	if e = m.admitted(ctx, p.SenderAgentID); e != nil {
		if errors.Is(e, ErrRefused) {
			return ErrRefused
		}
		return ErrUnavailable
	}
	raw, seed, e := extract(p)
	if e != nil || len(seed) != ed25519.SeedSize {
		return ErrRefused
	}
	defer clear(seed)
	credential, e := NewCredential(raw, ed25519.NewKeyFromSeed(seed))
	if e != nil {
		return ErrRefused
	}
	c, e := agenttransport.DecodeCredential(raw)
	if e != nil {
		return ErrRefused
	}
	d, e := c.Delegation()
	if e != nil || d.AgentID() != p.SenderAgentID {
		return ErrRefused
	}
	wire, e := c.DelegationBytes()
	if e != nil {
		return ErrRefused
	}
	_, fresh, e := m.config.Verifier.VerifyDelegationUntil(ctx, wire, agenttransport.Relay)
	if e != nil {
		if errors.Is(e, agenttransport.ErrDelegationRevoked) {
			return ErrRefused
		}
		return ErrUnavailable
	}
	route, e := routes.Resolve(ctx, p.SenderAgentID, Route{})
	if e != nil {
		return e
	}
	h, e := agenttransport.DecodeHintRecord(route.HintRecord)
	if e != nil {
		return ErrRefused
	}
	now := m.config.Now()
	if now.Unix() < 0 || !now.Before(fresh) {
		return ErrUnavailable
	}
	for _, url := range h.Hint.Relays {
		if c.CheckScope(uint64(now.Unix()), url, agenttransport.OperationDeposit) != nil {
			return ErrRefused
		}
	}
	until, e := c.NotAfter()
	if e != nil {
		return ErrRefused
	}
	relays := append([]string(nil), h.Hint.Relays...)
	sort.Strings(relays)
	record := credentialRecord{Peer: p.SenderAgentID, Relays: relays, Wire: bytes.Clone(credential.wire), Seed: bytes.Clone(credential.holder[:32]), Issued: uint64(now.Unix()), Until: until}
	defer clear(record.Seed)
	if e = m.store.lock(ctx); e != nil {
		return e
	}
	defer m.store.unlock()
	now = m.config.Now()
	if now.Unix() < 0 || !now.Before(fresh) {
		return ErrUnavailable
	}
	if uint64(now.Unix()) >= until {
		return ErrRefused
	}
	// A frame the peer signed before it revoked this credential still carries
	// it; a relay already refused it, so it is not taken again.
	if refused, e := m.refusedLocked(record); e != nil {
		return e
	} else if refused {
		return ErrRefused
	}
	return m.writeCredential(ctx, routingName("held/"+p.SenderAgentID), record)
}
func (m *CredentialManager) Contact(ctx context.Context, peer, relay string) (Credential, bool, error) {
	if e := m.store.lock(ctx); e != nil {
		return Credential{}, false, e
	}
	var record credentialRecord
	e := m.store.read(routingName("held/"+peer), &record)
	m.store.unlock()
	if errors.Is(e, os.ErrNotExist) {
		return Credential{}, false, nil
	}
	if e != nil {
		return Credential{}, false, e
	}
	defer clear(record.Seed)
	if record.Peer != peer || !validRelays(record.Relays) || !slices.IsSorted(record.Relays) {
		return Credential{}, false, ErrStorage
	}
	credential, e := m.current(record)
	if e != nil {
		return Credential{}, false, e
	}
	if !slices.Contains(record.Relays, relay) {
		return Credential{}, false, nil
	}
	c, e := agenttransport.DecodeCredential(credential.wire)
	if e != nil {
		return Credential{}, false, ErrStorage
	}
	d, e := c.DelegationBytes()
	if e != nil {
		return Credential{}, false, ErrStorage
	}
	if _, e = m.config.Verifier.VerifyDelegation(ctx, d, agenttransport.Relay); e != nil {
		return Credential{}, false, nil
	}
	now := m.config.Now()
	if now.Unix() < 0 || c.CheckScope(uint64(now.Unix()), relay, agenttransport.OperationDeposit) != nil {
		return Credential{}, false, nil
	}
	raw, e := agenttransport.AppendCredentialBlock(credential.wire, credential.holder, ed25519.PublicKey(credential.holder[32:]), []agenttransport.Caveat{agenttransport.RelayCaveat(relay)})
	if e != nil {
		return Credential{}, false, nil
	}
	out, e := NewCredential(raw, credential.holder)
	return out, e == nil, e
}

// DropContact forgets the contact credential held for peer. When a relay
// refused it as revoked, the credential is also remembered as refused, so the
// same credential arriving again on a frame the peer signed before revoking
// it is never taken back; only a credential the peer issues afterwards is.
func (m *CredentialManager) DropContact(ctx context.Context, peer, _ string, revoked bool) error {
	if e := m.store.lock(ctx); e != nil {
		return e
	}
	defer m.store.unlock()
	if revoked {
		if e := m.refuseHeldLocked(ctx, peer); e != nil {
			return e
		}
	}
	return m.store.remove(routingName("held/" + peer))
}

// maxRefusedContacts bounds the revoked credentials of one peer a holder
// remembers: the newest is the record's own, the rest its Previous.
const maxRefusedContacts = maxSuperseded

// refuseHeldLocked records peer's held contact credential as revoked: the
// record "refused/<peer>" names its chain value and those of earlier refused
// credentials of peer that are still live, newest first, at most
// maxRefusedContacts besides its own. It keeps no holder seed. A peer with no
// held credential has nothing to record.
func (m *CredentialManager) refuseHeldLocked(ctx context.Context, peer string) error {
	var held credentialRecord
	e := m.store.read(routingName("held/"+peer), &held)
	if errors.Is(e, os.ErrNotExist) {
		return nil
	}
	if e != nil {
		return e
	}
	clear(held.Seed)
	now := m.config.Now()
	if now.Unix() < 0 {
		return ErrConfig
	}
	current, e := contactChain(held)
	if e != nil {
		return e
	}
	var kept []supersededCredential
	var refused credentialRecord
	e = m.store.read(routingName("refused/"+peer), &refused)
	switch {
	case e == nil:
		clear(refused.Seed)
		own, chainErr := contactChain(refused)
		if chainErr != nil {
			return chainErr
		}
		kept = append(append(kept, own), refused.Previous...)
	case !errors.Is(e, os.ErrNotExist):
		return e
	}
	previous := make([]supersededCredential, 0, maxRefusedContacts)
	for _, old := range kept {
		duplicate := slices.ContainsFunc(previous, func(c supersededCredential) bool { return c.Chain == old.Chain })
		if old.Until > uint64(now.Unix()) && old.Chain != current.Chain && !duplicate && len(previous) < maxRefusedContacts {
			previous = append(previous, old)
		}
	}
	record := credentialRecord{Peer: peer, Relays: held.Relays, Wire: held.Wire, Seed: make([]byte, ed25519.SeedSize),
		Issued: held.Issued, Until: held.Until, Previous: previous}
	return m.writeCredential(ctx, routingName("refused/"+peer), record)
}

// refusedLocked reports whether record's credential is one a relay refused
// as revoked while this lane held it.
func (m *CredentialManager) refusedLocked(record credentialRecord) (bool, error) {
	var refused credentialRecord
	e := m.store.read(routingName("refused/"+record.Peer), &refused)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	clear(refused.Seed)
	incoming, e := contactChain(record)
	if e != nil {
		return false, ErrRefused
	}
	own, e := contactChain(refused)
	if e != nil {
		return false, e
	}
	if own.Chain == incoming.Chain {
		return true, nil
	}
	return slices.ContainsFunc(refused.Previous, func(c supersededCredential) bool { return c.Chain == incoming.Chain }), nil
}

var _ Credentials = (*CredentialManager)(nil)
var _ json.Marshaler = (*CredentialManager)(nil)

func (m *CredentialManager) writeCredential(ctx context.Context, name string, record credentialRecord) error {
	e := m.store.write(name, record)
	if errors.Is(e, ErrCapacity) {
		if e = m.pruneLocked(ctx); e != nil {
			return e
		}
		return m.store.write(name, record)
	}
	return e
}
func (m *CredentialManager) pruneLocked(ctx context.Context) error {
	now := m.config.Now()
	if now.Unix() < 0 {
		return ErrConfig
	}
	index, e := m.store.index()
	if e != nil {
		return e
	}
	for _, name := range index.Names {
		if e := ctx.Err(); e != nil {
			return ErrUnavailable
		}
		if name == routingName("authority") {
			continue
		}
		var record credentialRecord
		if e = m.store.read(name, &record); e != nil {
			return e
		}
		credential, e := agenttransport.DecodeCredential(record.Wire)
		if e != nil {
			return ErrStorage
		}
		until, e := credential.NotAfter()
		if e != nil || until != record.Until || until > ^uint64(0)-86400-300 || record.Issued >= until || len(record.Seed) != 32 {
			return ErrStorage
		}
		clear(record.Seed)
		retire := until
		switch name {
		case routingName("issued/" + record.Peer):
			retire += 86400 + 300
		case routingName("owner/" + record.Peer), routingName("held/" + record.Peer):
		case routingName("refused/" + record.Peer):
			// Kept until the last credential it names expires: a relay
			// refuses an expired one anyway.
			for _, old := range record.Previous {
				retire = max(retire, old.Until)
			}
		case routingName("revoked/" + record.Peer):
			// A revocation is retried until the last revoked credential
			// expires; a relay keeps the entries no longer. The record, which
			// bars a new credential, outlives that only while the config
			// roster still names the peer, so an owner's removal of a roster
			// contact does not lapse. An owner lift never edits the record:
			// it is retried and retired as if it had not been lifted.
			for _, old := range record.Previous {
				retire = max(retire, old.Until)
			}
			if uint64(now.Unix()) >= retire && m.roster != nil && m.roster(record.Peer) {
				continue
			}
		default:
			return ErrStorage
		}
		if uint64(now.Unix()) >= retire {
			if e = m.store.remove(name); e != nil {
				return e
			}
		}
	}
	return nil
}

// Prune keeps issued lane IDs through the last possible relay retention after
// credential expiry, then allows the bounded store to admit new counterparties.
func (m *CredentialManager) Prune(ctx context.Context) error {
	if e := m.store.lock(ctx); e != nil {
		return e
	}
	defer m.store.unlock()
	return m.pruneLocked(ctx)
}
