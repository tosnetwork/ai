package daemon

import (
	"context"
	"errors"
	"slices"

	"github.com/tosnetwork/ai/messenger/pkg/localapi"
)

// daemonContactRevoker hands an owner's contacts.remove to the in-process
// chat lane, which revokes every contact credential it issued the Agent at
// every relay of its hint (Messenger Transport V2 section 6.3), and answers
// contacts.add with the arm of the standing revocation it lifts (section
// 13.3). The lane is looked up at call time because it opens after the owner
// API is configured.
type daemonContactRevoker struct{ daemon *Daemon }

var errChatLaneClosed = errors.New("the relay chat lane is not open")

func (r daemonContactRevoker) RevokeContact(ctx context.Context, agentID string) (localapi.ContactRevocation, error) {
	d := r.daemon
	if d == nil || d.relay == nil || d.relay.builtin == nil {
		return localapi.ContactRevocation{}, errChatLaneClosed
	}
	confirmed, pending, ok, err := d.relay.builtin.RevokeContact(ctx, agentID)
	if err != nil {
		return localapi.ContactRevocation{}, err
	}
	return localapi.ContactRevocation{Revoked: ok, Confirmed: confirmed, Pending: pending,
		RosterAdmitted: ok && slices.Contains(d.config.Admission.KnownAgentIDs, agentID)}, nil
}

func (r daemonContactRevoker) StandingRevocation(ctx context.Context, agentID string) (localapi.StandingRevocation, error) {
	d := r.daemon
	if d == nil || d.relay == nil || d.relay.builtin == nil {
		return localapi.StandingRevocation{}, errChatLaneClosed
	}
	arm, standing, err := d.relay.builtin.StandingRevocation(ctx, agentID)
	if err != nil {
		return localapi.StandingRevocation{}, err
	}
	return localapi.StandingRevocation{Standing: standing, Arm: arm,
		RosterAdmitted: slices.Contains(d.config.Admission.KnownAgentIDs, agentID)}, nil
}

func (r daemonContactRevoker) RevocationLifted(ctx context.Context, agentID string) (bool, error) {
	d := r.daemon
	if d == nil || d.relay == nil || d.relay.builtin == nil {
		return false, errChatLaneClosed
	}
	return d.relay.builtin.RevocationLifted(ctx, agentID)
}
