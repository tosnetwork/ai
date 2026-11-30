package daemon

import (
	"context"
	"errors"
	"slices"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/localapi"
)

// daemonContactRevoker hands an owner's contacts.remove to the in-process
// chat lane, which revokes every contact credential it issued the Agent at
// every relay of its hint (Messenger Transport V2 section 6.3). The lane is
// looked up at call time because it opens after the owner API is configured.
type daemonContactRevoker struct{ daemon *Daemon }

func (r daemonContactRevoker) RevokeContact(ctx context.Context, agentID string) (localapi.ContactRevocation, error) {
	d := r.daemon
	if d == nil || d.relay == nil || d.relay.builtin == nil {
		return localapi.ContactRevocation{}, errors.New("the relay chat lane is not open")
	}
	confirmed, pending, ok, err := d.relay.builtin.RevokeContact(ctx, agentID)
	if err != nil {
		return localapi.ContactRevocation{}, err
	}
	return localapi.ContactRevocation{Revoked: ok, Confirmed: confirmed, Pending: pending,
		RosterAdmitted: ok && slices.Contains(d.config.Admission.KnownAgentIDs, agentID)}, nil
}

// LiftRevocation is called after the owner admitted agentID afresh at
// admittedAt (an approved Event); without a relay lane there is nothing to
// lift.
func (r daemonContactRevoker) LiftRevocation(ctx context.Context, agentID string, admittedAt time.Time) error {
	return r.daemon.liftContactRevocation(ctx, agentID, admittedAt)
}

// liftContactRevocation ends a standing contact revocation's bar on new
// credentials for agentID because its owner admitted it afresh at
// admittedAt, after the revocation: an approved Event or a fresh invite claim.
func (d *Daemon) liftContactRevocation(ctx context.Context, agentID string, admittedAt time.Time) error {
	if d == nil || d.relay == nil || d.relay.builtin == nil {
		return nil
	}
	return d.relay.builtin.LiftRevocation(ctx, agentID, admittedAt)
}
