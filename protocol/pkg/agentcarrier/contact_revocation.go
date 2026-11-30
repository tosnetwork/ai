package agentcarrier

import (
	"context"
	"crypto/ed25519"
	"errors"
	"os"
	"slices"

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

// maxRevocationSeconds is how far ahead a relay accepts a revocation entry's
// until_unix (section 6.3: at most now + 604,800 + 300).
const maxRevocationSeconds = 604800 + 300

// RevocationView reports one contact revocation: the relays that confirmed it
// with 204 and those still to be told. Pending relays are retried by
// RetryRevocations until each answers or the revoked credential expires.
type RevocationView struct {
	Peer      string
	Until     uint64
	Confirmed []string
	Pending   []string
}

// RevokeContact revokes the contact credential this lane issued to peer at
// every relay of the lane (section 6.3). The revocation is journaled before
// any relay is contacted, the issued credential is retired, and no new
// contact credential is issued to peer while the revocation stands, so a
// later frame cannot hand the peer a fresh one. Envelopes the peer already
// deposited stay until acknowledged or expired. ok is false when this lane
// never issued peer a credential that is still live.
func (m *CredentialManager) RevokeContact(ctx context.Context, peer string) (view RevocationView, ok bool, err error) {
	if _, e := agentpacketseal.AgentDigest(peer); e != nil {
		return RevocationView{}, false, ErrRefused
	}
	if e := m.store.lock(ctx); e != nil {
		return RevocationView{}, false, e
	}
	recorded, e := m.journalRevocationLocked(peer)
	m.store.unlock()
	if e != nil {
		return RevocationView{}, false, e
	}
	if !recorded {
		return RevocationView{}, false, nil
	}
	view, e = m.retryRevocation(ctx, peer)
	return view, true, e
}

// journalRevocationLocked moves a live issued credential to its revocation
// record. It reports false when there is nothing live to revoke; an existing
// revocation record is kept as it is.
func (m *CredentialManager) journalRevocationLocked(peer string) (bool, error) {
	now := m.config.Now()
	if now.Unix() < 0 {
		return false, ErrConfig
	}
	var existing credentialRecord
	if e := m.store.read(routingName("revoked/"+peer), &existing); e == nil {
		clear(existing.Seed)
		return existing.Until > uint64(now.Unix()), nil
	} else if !errors.Is(e, os.ErrNotExist) {
		return false, e
	}
	var issued credentialRecord
	e := m.store.read(routingName("issued/"+peer), &issued)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	defer clear(issued.Seed)
	if issued.Peer != peer || issued.Until <= uint64(now.Unix()) {
		return false, nil
	}
	if _, e = revocationEntry(issued, uint64(now.Unix())); e != nil {
		return false, e
	}
	record := issued
	record.Relays = []string{}
	if e = m.store.write(routingName("revoked/"+peer), record); e != nil {
		return false, e
	}
	if e = m.store.remove(routingName("issued/" + peer)); e != nil {
		return false, e
	}
	return true, nil
}

// revocationEntry is the section 6.3 entry for a contact credential: the
// chain value after block 0, kept until the credential's own expiry.
func revocationEntry(record credentialRecord, now uint64) (agentpacketrelay.Revocation, error) {
	credential, e := agenttransport.DecodeCredential(record.Wire)
	if e != nil {
		return agentpacketrelay.Revocation{}, ErrStorage
	}
	chains, e := credential.ChainValues()
	if e != nil || len(chains) < 2 {
		return agentpacketrelay.Revocation{}, ErrStorage
	}
	until, e := credential.NotAfter()
	if e != nil || until != record.Until {
		return agentpacketrelay.Revocation{}, ErrStorage
	}
	if until > now+maxRevocationSeconds {
		until = now + maxRevocationSeconds
	}
	return agentpacketrelay.Revocation{Chain: chains[1], Until: until}, nil
}

// RetryRevocations tells every relay that has not yet confirmed a standing
// contact revocation. Each relay is tried once per call; the caller repeats
// it on its refresh schedule.
func (m *CredentialManager) RetryRevocations(ctx context.Context) error {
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
		if _, e := m.retryRevocation(ctx, peer); e != nil && first == nil {
			first = e
		}
	}
	return first
}

// retryRevocation posts one standing revocation to the lane's relays that have
// not confirmed it, recording each 204 as it arrives.
func (m *CredentialManager) retryRevocation(ctx context.Context, peer string) (RevocationView, error) {
	name := routingName("revoked/" + peer)
	if e := m.store.lock(ctx); e != nil {
		return RevocationView{}, e
	}
	var record credentialRecord
	e := m.store.read(name, &record)
	m.store.unlock()
	if e != nil {
		return RevocationView{}, e
	}
	clear(record.Seed)
	now := m.config.Now()
	if now.Unix() < 0 {
		return RevocationView{}, ErrConfig
	}
	view := RevocationView{Peer: peer, Until: record.Until, Confirmed: slices.Clone(record.Relays)}
	if record.Until <= uint64(now.Unix()) {
		return view, nil
	}
	entry, e := revocationEntry(record, uint64(now.Unix()))
	if e != nil {
		return view, e
	}
	var first error
	for _, url := range m.config.Relays {
		if slices.Contains(view.Confirmed, url) {
			continue
		}
		if e := m.postRevocation(ctx, url, entry); e != nil {
			view.Pending = append(view.Pending, url)
			if first == nil {
				first = e
			}
			continue
		}
		if e := m.confirmRevocation(ctx, name, url); e != nil {
			return view, e
		}
		view.Confirmed = append(view.Confirmed, url)
	}
	return view, first
}

func (m *CredentialManager) postRevocation(ctx context.Context, url string, entry agentpacketrelay.Revocation) error {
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
	if e := revoker.Revoke(ctx, m.config.AgentID, []agentpacketrelay.Revocation{entry}, owner.wire, owner.holder); e != nil {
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

// revokedLocked reports whether a standing revocation forbids issuing peer a
// new contact credential.
func (m *CredentialManager) revokedLocked(peer string, now uint64) (bool, error) {
	var record credentialRecord
	e := m.store.read(routingName("revoked/"+peer), &record)
	if errors.Is(e, os.ErrNotExist) {
		return false, nil
	}
	if e != nil {
		return false, e
	}
	clear(record.Seed)
	return record.Until > now, nil
}
