package daemon

import (
	"context"
	"strings"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/admission"
	"github.com/tosnetwork/ai/messenger/pkg/localapi"
)

// The daemon hands the chat lane the journal's owner lifts and its config
// roster, and reports an owner contact as a contact; with the lane closed,
// contacts.add cannot read the arm and is refused rather than guessed.
func TestTheLaneReadsTheOwnerContactSetAndTheRoster(t *testing.T) {
	now := time.Unix(1_900_000_000, 0)
	nodes := newRelayNodesWith(t, now, func(c *Config) {
		c.Admission.Rule, c.Admission.Unknown = admission.RuleAllowList, admission.AskTheOwner
	}, [2]string{"2", "4"}, [2]string{"7", "9"})
	// A stranger to the node: neither its policy nor its roster admits it.
	d, peer := nodes[0].d, "agent_"+strings.Repeat("8", 64)
	arm := strings.Repeat("d", 32)
	if lifted, err := d.revocationLifted(peer, arm); err != nil || lifted {
		t.Fatal("lifted before any owner add", lifted, err)
	}
	before, err := d.ContactState(context.Background(), peer)
	if err != nil || before.State != localapi.ContactStranger {
		t.Fatalf("before the add: %+v %v", before, err)
	}
	if _, _, err := d.journal.AddOwnerContact(peer, arm, now); err != nil {
		t.Fatal(err)
	}
	if lifted, err := d.revocationLifted(peer, arm); err != nil || !lifted {
		t.Fatal("the lane does not read the owner lift", lifted, err)
	}
	if lifted, _ := d.revocationLifted(peer, strings.Repeat("e", 32)); lifted {
		t.Fatal("a lift answered for another arm")
	}
	if after, err := d.ContactState(context.Background(), peer); err != nil || after.State != localapi.ContactKnown {
		t.Fatalf("an owner contact is not reported as a contact: %+v %v", after, err)
	}
	if d.rosterNames(peer) {
		t.Fatal("a peer off the roster is named")
	}
	d.config.Admission.KnownAgentIDs = append(d.config.Admission.KnownAgentIDs, peer)
	if !d.rosterNames(peer) {
		t.Fatal("the roster does not name its peer")
	}
	if _, err := (daemonContactRevoker{daemon: d}).StandingRevocation(context.Background(), peer); err == nil {
		t.Fatal("a closed lane answered the standing revocation")
	}
}
