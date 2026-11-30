package localapi

import (
	"context"
	"errors"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/eventlog"
	"github.com/tosnetwork/ai/messenger/pkg/fault"
)

// addContact is the owner's contacts.add (Messenger Transport V2 section
// 13.3). Under the contact lock it reads the arm of the chat lane's standing
// revocation of the Agent, which writes nothing, and then writes the owner
// contact record once: that write adds the contact and, naming the arm,
// lifts the revocation. A refusal before it writes nothing, so the contact
// is never added without its lift nor lifted without being added.
func (s *Server) addContact(ctx context.Context, request Request, now time.Time) Response {
	s.contacts.Lock()
	defer s.contacts.Unlock()
	agentID := request.ContactAgentID
	var standing StandingRevocation
	if s.config.ContactRevoker != nil {
		var err error
		if standing, err = s.config.ContactRevoker.StandingRevocation(ctx, agentID); err != nil {
			return refuse(fault.CodeInternal, err)
		}
	}
	if err := s.failpoint(stepAddArmRead); err != nil {
		return refuse(fault.CodeInternal, err)
	}
	arm := ""
	if standing.Standing {
		arm = standing.Arm
	}
	_, _, err := s.config.Journal.AddOwnerContact(agentID, arm, now)
	switch {
	case errors.Is(err, eventlog.ErrOwnerContactsFull):
		return refuse(fault.CodeQuotaExceeded, err)
	case err != nil:
		return refuse(fault.CodeInternal, err)
	}
	// The answer is the lane's own bar, read after the write: a lane that does
	// not read the owner contact set reports the revocation as still standing.
	// The add has committed, so a lane that cannot answer now is reported as
	// not lifted rather than as a refusal.
	lifted := false
	if arm != "" && s.config.ContactRevoker != nil {
		if answer, err := s.config.ContactRevoker.RevocationLifted(ctx, agentID); err == nil {
			lifted = answer
		}
	}
	return Response{OK: true, AgentID: agentID, RevocationLifted: lifted, RosterAdmitted: standing.RosterAdmitted}
}

// removeContact is the owner's contacts.remove. Under the contact lock it
// deletes the owner contact record (ending the owner admission and any
// lift), then the invited contact, and then has the chat lane journal the
// revocation under a fresh arm and post it to the relays. Every state a
// crash between the steps leaves bars a new contact credential, and a rerun
// with a fresh challenge completes the removal: it finds no contact but
// still revokes.
func (s *Server) removeContact(ctx context.Context, request Request) Response {
	s.contacts.Lock()
	defer s.contacts.Unlock()
	removed, err := s.config.Journal.RemoveContact(request.ContactAgentID)
	if err != nil {
		return refuse(fault.CodeInternal, err)
	}
	if err := s.failpoint(stepRemoveJournal); err != nil {
		return refuse(fault.CodeInternal, err)
	}
	// Removing a contact also revokes the relay contact credential the
	// transport issued it, at every relay of the hint (Messenger Transport
	// V2 section 6.3), whichever way the contact was admitted.
	var revocation ContactRevocation
	if s.config.ContactRevoker != nil {
		revocation, err = s.config.ContactRevoker.RevokeContact(ctx, request.ContactAgentID)
		if err != nil {
			return refuse(fault.CodeInternal, err)
		}
	}
	if !removed && !revocation.Revoked {
		return refuse(fault.CodePayloadMalformed, errors.New("no contact or contact credential for that Agent"))
	}
	return Response{OK: true, RevokedAtRelays: revocation.Confirmed, RevocationPending: revocation.Pending,
		RosterAdmitted: revocation.RosterAdmitted}
}
