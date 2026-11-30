package daemon

import (
	"context"
	"errors"
)

// daemonContactRevoker hands an owner's contacts.remove to the in-process
// chat lane, which revokes the contact credential it issued at every relay of
// its hint (Messenger Transport V2 section 6.3). The lane is looked up at call
// time because it opens after the owner API is configured.
type daemonContactRevoker struct{ daemon *Daemon }

func (r daemonContactRevoker) RevokeContact(ctx context.Context, agentID string) (confirmed, pending []string, ok bool, err error) {
	d := r.daemon
	if d == nil || d.relay == nil || d.relay.builtin == nil {
		return nil, nil, false, errors.New("the relay chat lane is not open")
	}
	return d.relay.builtin.RevokeContact(ctx, agentID)
}
