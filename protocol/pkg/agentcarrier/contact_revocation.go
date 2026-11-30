package agentcarrier

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"errors"
	"os"
	"slices"
	"sort"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// contactRevoker is the relay capability a contact revocation needs (Messenger
// Transport V2 section 6.3).
type contactRevoker interface {
	Revoke(context.Context, string, []agentpacketrelay.Revocation, []byte, ed25519.PrivateKey) error
}

var _ contactRevoker = (*agentpacketrelay.V2Client)(nil)

const (
	// maxRevocationSeconds is how far ahead a relay accepts a revocation
	// entry's until_unix (section 6.3: at most now + 604,800 + 300).
	maxRevocationSeconds = 604800 + 300
	// maxRevocationEntries is the most entries one revocation request carries.
	maxRevocationEntries = 32
	// maxSuperseded bounds the renewed credentials a contact record keeps. A
	// renewal happens past half the 3-day lifetime, so at most two are live.
	maxSuperseded = maxRevocationEntries - 1
	// maxRevocationTargets bounds the relays one revocation tracks.
	maxRevocationTargets = MaxPollRelays + 8
)

// supersededCredential is a renewed contact credential still valid until its
// own expiry: the chain value a revocation names, and that expiry.
type supersededCredential struct {
	Chain [32]byte `json:"chain"`
	Until uint64   `json:"until"`
}

// RelayTarget is a relay a revocation must reach and how long that matters:
// the lane's live hint relays and its retired ones under section 9.4, each
// until its retention window ends.
type RelayTarget struct {
	URL   string `json:"url"`
	Until uint64 `json:"until"`
}

// RevocationView reports one contact revocation: the relays that confirmed it
// with 204 and those still to be told. Pending relays are retried by
// RetryRevocations until each answers or its window ends.
type RevocationView struct {
	Peer      string
	Entries   int
	Confirmed []string
	Pending   []string
}

// liveSuperseded counts the still-live credentials a record already names.
func liveSuperseded(record credentialRecord, now uint64) int {
	n := 0
	for _, old := range record.Previous {
		if old.Until > now {
			n++
		}
	}
	return n
}

// supersede returns the still-live credentials a renewal of previous keeps
// naming: previous itself and what it superseded, newest first. It refuses
// (ErrCapacity) rather than drop a live one; issue checks the bound first.
func supersede(previous credentialRecord, now uint64) ([]supersededCredential, error) {
	out := make([]supersededCredential, 0, len(previous.Previous)+1)
	if previous.Until > now {
		entry, e := contactChain(previous)
		if e != nil {
			return nil, e
		}
		out = append(out, entry)
	}
	for _, old := range previous.Previous {
		if old.Until > now {
			out = append(out, old)
		}
	}
	if len(out) > maxSuperseded {
		return nil, ErrCapacity
	}
	return out, nil
}

// contactChain is the chain value after block 0 of a contact credential, which
// revokes it and everything its holder appended (section 6.3).
func contactChain(record credentialRecord) (supersededCredential, error) {
	credential, e := agenttransport.DecodeCredential(record.Wire)
	if e != nil {
		return supersededCredential{}, ErrStorage
	}
	chains, e := credential.ChainValues()
	if e != nil || len(chains) < 2 {
		return supersededCredential{}, ErrStorage
	}
	until, e := credential.NotAfter()
	if e != nil || until != record.Until {
		return supersededCredential{}, ErrStorage
	}
	return supersededCredential{Chain: chains[1], Until: until}, nil
}

// foldSuperseded joins the credentials record names with kept, the ones an
// earlier revocation still names, so each chain value appears once: a chain
// equal to record's own credential or already listed is not added again (the
// same credential folded twice, as after a revocation interrupted between
// journaling and removing the issued record). A duplicate keeps the later
// expiry. It refuses (ErrCapacity) when the distinct credentials exceed the
// bound rather than drop a live one.
func foldSuperseded(record credentialRecord, kept []supersededCredential) ([]supersededCredential, error) {
	current, e := contactChain(record)
	if e != nil {
		return nil, e
	}
	out := make([]supersededCredential, 0, len(record.Previous)+len(kept))
	at := map[[32]byte]int{}
	for _, c := range append(slices.Clone(record.Previous), kept...) {
		if c.Chain == current.Chain {
			continue
		}
		if i, seen := at[c.Chain]; seen {
			out[i].Until = max(out[i].Until, c.Until)
			continue
		}
		at[c.Chain] = len(out)
		out = append(out, c)
	}
	if len(out) > maxSuperseded {
		return nil, ErrCapacity
	}
	return out, nil
}

// revocationEntries lists every still-live credential of a revoked record as
// a section 6.3 entry, each chain value once and kept no longer than a relay
// accepts.
func revocationEntries(record credentialRecord, now uint64) ([]agentpacketrelay.Revocation, error) {
	current, e := contactChain(record)
	if e != nil {
		return nil, e
	}
	var out []agentpacketrelay.Revocation
	seen := map[[32]byte]bool{}
	for _, c := range append([]supersededCredential{current}, record.Previous...) {
		if c.Until <= now || seen[c.Chain] || len(out) == maxRevocationEntries {
			continue
		}
		seen[c.Chain] = true
		out = append(out, agentpacketrelay.Revocation{Chain: c.Chain, Until: min(c.Until, now+maxRevocationSeconds)})
	}
	return out, nil
}

// RevokeContact revokes, at every relay in relays and every relay of the
// lane, each contact credential this lane issued to peer that is still live:
// the current one and those it renewed (section 6.3). The revocation is
// journaled before any relay is contacted, under a fresh arm that voids any
// earlier owner lift, and peer is issued no new contact credential while the
// record stands (until its credentials expire, and beyond that while the
// config roster still names peer) unless an owner lift names the new arm.
// Envelopes peer already deposited stay until acknowledged or expired. ok is
// false when this lane holds no live credential for peer and no revocation of
// it.
func (m *CredentialManager) RevokeContact(ctx context.Context, peer string, relays []RelayTarget) (view RevocationView, ok bool, err error) {
	if _, e := agentpacketseal.AgentDigest(peer); e != nil {
		return RevocationView{}, false, ErrRefused
	}
	if e := m.store.lock(ctx); e != nil {
		return RevocationView{}, false, e
	}
	recorded, e := m.journalRevocationLocked(peer, relays)
	m.store.unlock()
	if e != nil || !recorded {
		return RevocationView{}, false, e
	}
	view, e = m.retryRevocation(ctx, peer, relays)
	return view, true, e
}

// mergeTargets joins the targets a record holds with relays and the lane's
// configured relays, keeping each relay's latest window, dropping ended ones.
func (m *CredentialManager) mergeTargets(held, relays []RelayTarget, until, now uint64) ([]RelayTarget, error) {
	merged := map[string]uint64{}
	for _, list := range [][]RelayTarget{held, relays} {
		for _, t := range list {
			if agentpacketseal.CheckRelayURL(t.URL) != nil {
				return nil, ErrConfig
			}
			if t.Until > now {
				merged[t.URL] = max(merged[t.URL], t.Until)
			}
		}
	}
	for _, url := range m.config.Relays {
		merged[url] = max(merged[url], until)
	}
	if len(merged) > maxRevocationTargets {
		return nil, ErrCapacity
	}
	out := make([]RelayTarget, 0, len(merged))
	for url, t := range merged {
		out = append(out, RelayTarget{URL: url, Until: t})
	}
	sort.Slice(out, func(i, j int) bool { return out[i].URL < out[j].URL })
	return out, nil
}

// revocationJournaled is a test failpoint between the revocation record's
// write and the issued record's removal; an error stops the journaling there,
// as a crash would.
var revocationJournaled func() error

// newRevocationArm draws the identifier of one journaling of a revocation.
func newRevocationArm() (string, error) {
	var raw [16]byte
	if _, e := rand.Read(raw[:]); e != nil {
		return "", ErrUnavailable
	}
	return hex.EncodeToString(raw[:]), nil
}

// journalRevocationLocked records the owner's revocation of peer: a live
// issued credential, with the renewed credentials it still names, moves to
// the revocation record, keeping anything a standing record still names. A
// repeated removal is told to every relay again. Every journaling draws a
// fresh arm, so a lift of an earlier one no longer applies. It reports false
// when there is nothing to revoke.
func (m *CredentialManager) journalRevocationLocked(peer string, relays []RelayTarget) (bool, error) {
	now := m.config.Now()
	if now.Unix() < 0 {
		return false, ErrConfig
	}
	seconds := uint64(now.Unix())
	name := routingName("revoked/" + peer)
	var existing credentialRecord
	e := m.store.read(name, &existing)
	exists := e == nil
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return false, e
	}
	defer clear(existing.Seed)
	var issued credentialRecord
	e = m.store.read(routingName("issued/"+peer), &issued)
	if e != nil && !errors.Is(e, os.ErrNotExist) {
		return false, e
	}
	defer clear(issued.Seed)
	live := e == nil && issued.Peer == peer && issued.Until > seconds
	if !exists && !live {
		return false, nil
	}
	record := existing
	if live {
		if _, e = revocationEntries(issued, seconds); e != nil {
			return false, e
		}
		record = issued
		if exists {
			// Credentials an earlier revocation names stay named, each once.
			kept, e := supersede(existing, seconds)
			if e != nil {
				return false, e
			}
			if record.Previous, e = foldSuperseded(issued, kept); e != nil {
				return false, e
			}
		}
	}
	if record.Arm, e = newRevocationArm(); e != nil {
		return false, e
	}
	record.Relays = []string{}
	horizon := record.Until
	for _, old := range record.Previous {
		horizon = max(horizon, old.Until)
	}
	if record.Targets, e = m.mergeTargets(existing.Targets, relays, horizon, seconds); e != nil {
		return false, e
	}
	if e = m.store.write(name, record); e != nil {
		return false, e
	}
	if revocationJournaled != nil {
		if e = revocationJournaled(); e != nil {
			return false, e
		}
	}
	if live {
		if e = m.store.remove(routingName("issued/" + peer)); e != nil {
			return false, e
		}
	}
	return true, nil
}

// RetryRevocations tells every relay that has not yet confirmed a standing
// contact revocation, including relays in relays the lane has started using
// since. Each relay is tried once per call; the caller repeats it on its
// refresh schedule.
func (m *CredentialManager) RetryRevocations(ctx context.Context, relays []RelayTarget) error {
	// Record names are hashes, so a revocation is recognised by reading each
	// record and checking that its name is the revocation name of its peer.
	if e := m.store.lock(ctx); e != nil {
		return e
	}
	index, e := m.store.index()
	var peers []string
	if e == nil {
		for _, name := range index.Names {
			if name == routingName("authority") {
				continue
			}
			var record credentialRecord
			if e = m.store.read(name, &record); e != nil {
				break
			}
			clear(record.Seed)
			if name == routingName("revoked/"+record.Peer) {
				peers = append(peers, record.Peer)
			}
		}
	}
	m.store.unlock()
	if e != nil {
		return e
	}
	var first error
	for _, peer := range peers {
		if _, e := m.retryRevocation(ctx, peer, relays); e != nil && first == nil {
			first = e
		}
	}
	return first
}

// retryRevocation posts one standing revocation to its targets that have not
// confirmed it, recording each 204 as it arrives. A relay not reached in this
// pass, for whatever reason, is reported pending.
func (m *CredentialManager) retryRevocation(ctx context.Context, peer string, relays []RelayTarget) (RevocationView, error) {
	name := routingName("revoked/" + peer)
	now := m.config.Now()
	if now.Unix() < 0 {
		return RevocationView{}, ErrConfig
	}
	seconds := uint64(now.Unix())
	if e := m.store.lock(ctx); e != nil {
		return RevocationView{}, e
	}
	var record credentialRecord
	e := m.store.read(name, &record)
	if e == nil {
		clear(record.Seed)
		if record.Targets, e = m.mergeTargets(record.Targets, relays, record.Until, seconds); e == nil {
			e = m.store.write(name, record)
		}
	}
	m.store.unlock()
	if e != nil {
		return RevocationView{}, e
	}
	view := RevocationView{Peer: peer, Confirmed: slices.Clone(record.Relays)}
	entries, e := revocationEntries(record, seconds)
	if e != nil {
		return view, e
	}
	view.Entries = len(entries)
	if len(entries) == 0 {
		return view, nil
	}
	var first error
	for _, target := range record.Targets {
		if slices.Contains(view.Confirmed, target.URL) || target.Until <= seconds {
			continue
		}
		if ctx.Err() != nil {
			view.Pending = append(view.Pending, target.URL)
			continue
		}
		if e := m.postRevocation(ctx, target.URL, entries); e != nil {
			view.Pending = append(view.Pending, target.URL)
			if first == nil {
				first = e
			}
			continue
		}
		if e := m.confirmRevocation(ctx, name, target.URL); e != nil {
			view.Pending = append(view.Pending, target.URL)
			if first == nil {
				first = e
			}
			continue
		}
		view.Confirmed = append(view.Confirmed, target.URL)
	}
	if first == nil && ctx.Err() != nil && len(view.Pending) > 0 {
		first = ErrUnavailable
	}
	return view, first
}

func (m *CredentialManager) postRevocation(ctx context.Context, url string, entries []agentpacketrelay.Revocation) error {
	ctx, cancel := context.WithTimeout(ctx, CallTimeout)
	defer cancel()
	owner, e := m.Owner(ctx, url)
	if e != nil {
		return e
	}
	defer clear(owner.holder)
	client, e := m.config.Relay(url)
	if e != nil {
		return ErrUnavailable
	}
	revoker, ok := client.(contactRevoker)
	if !ok {
		return ErrConfig
	}
	if e := revoker.Revoke(ctx, m.config.AgentID, entries, owner.wire, owner.holder); e != nil {
		return ErrUnavailable
	}
	return nil
}

func (m *CredentialManager) confirmRevocation(ctx context.Context, name, url string) error {
	if e := m.store.lock(ctx); e != nil {
		return e
	}
	defer m.store.unlock()
	var record credentialRecord
	if e := m.store.read(name, &record); e != nil {
		return e
	}
	defer clear(record.Seed)
	if slices.Contains(record.Relays, url) {
		return nil
	}
	record.Relays = append(record.Relays, url)
	return m.store.write(name, record)
}

// barredLocked reports whether a standing revocation forbids issuing peer a
// new contact credential. The record stands until Prune retires it; it bars
// unless the owner lifted it (section 6.3): an owner lift names its current
// arm and the config roster does not name peer. An error reading the lift
// refuses the issue rather than count as lifted.
func (m *CredentialManager) barredLocked(peer string) (bool, error) {
	var record credentialRecord
	e := m.store.read(routingName("revoked/"+peer), &record)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	clear(record.Seed)
	if m.lift == nil || record.Arm == "" || m.roster != nil && m.roster(peer) {
		return true, nil
	}
	lifted, e := m.lift(peer, record.Arm)
	if e != nil {
		return true, ErrUnavailable
	}
	return !lifted, nil
}

// StandingRevocation reports the arm of peer's standing revocation, which an
// owner contacts.add lifts by naming it (section 13.3). It only reads.
// standing is false when no revocation of peer stands; arm is empty for a
// record that cannot be lifted.
func (m *CredentialManager) StandingRevocation(ctx context.Context, peer string) (arm string, standing bool, err error) {
	if _, e := agentpacketseal.AgentDigest(peer); e != nil {
		return "", false, ErrRefused
	}
	if e := m.store.lock(ctx); e != nil {
		return "", false, e
	}
	defer m.store.unlock()
	var record credentialRecord
	e := m.store.read(routingName("revoked/"+peer), &record)
	if errors.Is(e, os.ErrNotExist) {
		return "", false, nil
	}
	if e != nil {
		return "", false, e
	}
	clear(record.Seed)
	return record.Arm, true, nil
}

// RevocationLifted reports whether a standing revocation of peer is lifted
// now, by the same bar issuance applies: what an owner is told after
// contacts.add, taken from the lane rather than from the owner's own write.
// It only reads, and is false when no revocation stands.
func (m *CredentialManager) RevocationLifted(ctx context.Context, peer string) (bool, error) {
	if _, e := agentpacketseal.AgentDigest(peer); e != nil {
		return false, ErrRefused
	}
	if e := m.store.lock(ctx); e != nil {
		return false, e
	}
	defer m.store.unlock()
	var record credentialRecord
	e := m.store.read(routingName("revoked/"+peer), &record)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	clear(record.Seed)
	barred, e := m.barredLocked(peer)
	if e != nil {
		return false, e
	}
	return !barred, nil
}
