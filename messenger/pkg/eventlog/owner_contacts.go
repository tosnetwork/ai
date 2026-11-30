package eventlog

// The owner contact set (Messenger Transport V2 section 13.3).
//
// An owner-signed contacts.add makes an Agent a contact: its record is
// journaled here, never swept, and only contacts.remove deletes it. The
// admission gate reads the set beside the config roster and the invited
// contacts; nothing on the peer's side writes it.
//
// A record may carry a lift of the chat lane's standing revocation of that
// Agent, naming the revocation's arm (section 6.3). The lane consults the
// lift when it issues a contact credential. Adding the contact and lifting
// the revocation are therefore one atomic record write: a crash leaves either
// the old record or the new one, and there is nothing to recover.

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/ids"
)

const (
	ownerContactDir    = "owner-contacts"
	ownerContactSchema = "tos.messaging.owner-contact.v1"
	// MaxOwnerContacts bounds the owner contact set.
	MaxOwnerContacts = 4096
)

// ownerContactCap is the bound the set enforces: MaxOwnerContacts, lowered by
// tests to fill the set cheaply.
var ownerContactCap = MaxOwnerContacts

// revocationArmPattern is a revocation arm: 16 bytes in lowercase hex.
var revocationArmPattern = regexp.MustCompile(`^[0-9a-f]{32}$`)

// Contact steps a failpoint can stop at, as a crash would.
const (
	StepAddBeforeCommit  = "add.before-commit"
	StepAddCommitted     = "add.committed"
	StepRemoveOwner      = "remove.owner-deleted"
	StepRemoveTombstoned = "remove.tombstoned"
)

// contactFailpointHook is a test failpoint: an error stops the contact
// operation at that step and is returned, as a crash would leave it.
var contactFailpointHook func(step string) error

func contactFailpoint(step string) error {
	if contactFailpointHook == nil {
		return nil
	}
	return contactFailpointHook(step)
}

var (
	// ErrOwnerContactsFull reports a full owner contact set.
	ErrOwnerContactsFull = errors.New("owner contact set is full")
	// ErrInvalidOwnerContact reports an invalid Agent, arm or time.
	ErrInvalidOwnerContact = errors.New("invalid owner contact")
)

// ContactLift is an owner's lift of one journaling of a revocation.
type ContactLift struct {
	RevocationArm string `json:"revocation_arm"`
	LiftedAtUnix  uint64 `json:"lifted_at_unix"`
}

// OwnerContact is one Agent the owner made a contact.
type OwnerContact struct {
	Schema      string       `json:"schema"`
	AgentID     string       `json:"agent_id"`
	AddedAtUnix uint64       `json:"added_at_unix"`
	Lift        *ContactLift `json:"lift,omitempty"`
}

// AddOwnerContact makes agentID a contact. A non-empty arm also lifts the
// standing revocation that arm names, in the same record write. It reports
// the record and whether anything was written.
//
// It is idempotent: an Agent already in the set with the same lift (or with
// no arm given) is left unchanged, keeping its times. A different arm
// replaces only the lift. A new Agent is refused with ErrOwnerContactsFull
// when the set is full, before anything is written, so a refused add never
// lifts.
func (j *Journal) AddOwnerContact(agentID, arm string, now time.Time) (OwnerContact, bool, error) {
	if err := j.usable(); err != nil {
		return OwnerContact{}, false, err
	}
	if !ids.Agent.MatchString(agentID) || arm != "" && !revocationArmPattern.MatchString(arm) || now.IsZero() || now.Unix() <= 0 {
		return OwnerContact{}, false, ErrInvalidOwnerContact
	}
	seconds := uint64(now.Unix())
	j.mutex.Lock()
	defer j.mutex.Unlock()
	path := j.agentRecordPath(ownerContactDir, agentID)
	record, found, err := readOwnerContact(path, agentID)
	if err != nil {
		return OwnerContact{}, false, err
	}
	if found {
		if arm == "" || record.Lift != nil && record.Lift.RevocationArm == arm {
			return record, false, nil
		}
	} else {
		count, err := countEntries(filepath.Join(j.root, ownerContactDir))
		if err != nil {
			return OwnerContact{}, false, err
		}
		if count >= ownerContactCap {
			return OwnerContact{}, false, ErrOwnerContactsFull
		}
		record = OwnerContact{Schema: ownerContactSchema, AgentID: agentID, AddedAtUnix: seconds}
	}
	if arm != "" {
		record.Lift = &ContactLift{RevocationArm: arm, LiftedAtUnix: seconds}
	}
	encoded, err := json.Marshal(record)
	if err != nil {
		return OwnerContact{}, false, err
	}
	if err := contactFailpoint(StepAddBeforeCommit); err != nil {
		return OwnerContact{}, false, err
	}
	if err := j.replace(path, encoded); err != nil {
		return OwnerContact{}, false, err
	}
	if err := contactFailpoint(StepAddCommitted); err != nil {
		return OwnerContact{}, false, err
	}
	return record, true, nil
}

// OwnerContactFor returns an Agent's owner contact record.
func (j *Journal) OwnerContactFor(agentID string) (OwnerContact, bool, error) {
	if err := j.usable(); err != nil {
		return OwnerContact{}, false, err
	}
	if !ids.Agent.MatchString(agentID) {
		return OwnerContact{}, false, ErrInvalidOwnerContact
	}
	j.mutex.Lock()
	defer j.mutex.Unlock()
	return readOwnerContact(j.agentRecordPath(ownerContactDir, agentID), agentID)
}

// OwnerContactLifts reports whether the owner lifted the revocation of
// agentID that arm names. An empty arm is never lifted, and an unreadable
// record fails the lookup, so a damaged set never lifts.
func (j *Journal) OwnerContactLifts(agentID, arm string) (bool, error) {
	if !revocationArmPattern.MatchString(arm) {
		return false, nil
	}
	record, found, err := j.OwnerContactFor(agentID)
	if err != nil || !found {
		return false, err
	}
	return record.Lift != nil && record.Lift.RevocationArm == arm, nil
}

// IsKnownContact reports whether the owner or a claimed invite made an Agent
// a contact. An unreadable record fails the lookup, so a damaged list never
// admits.
func (j *Journal) IsKnownContact(agentID string) (bool, error) {
	if err := j.usable(); err != nil {
		return false, err
	}
	if !ids.Agent.MatchString(agentID) {
		return false, ErrInvalidOwnerContact
	}
	j.mutex.Lock()
	defer j.mutex.Unlock()
	if _, found, err := readOwnerContact(j.agentRecordPath(ownerContactDir, agentID), agentID); err != nil || found {
		return found, err
	}
	_, found, err := readInvitedContact(j.agentRecordPath(invitedContactDir, agentID), agentID)
	return found, err
}

// RemoveContact is the journal half of contacts.remove: it deletes the
// Agent's owner contact record, which ends both the owner admission and any
// lift, and then the invited contact a claimed invite made (tombstone first).
// It reports whether either was removed. A crash between the steps leaves
// the owner record gone and the invited one in place; a rerun finishes it.
func (j *Journal) RemoveContact(agentID string) (bool, error) {
	if err := j.usable(); err != nil {
		return false, err
	}
	if !ids.Agent.MatchString(agentID) {
		return false, ErrInvalidOwnerContact
	}
	j.mutex.Lock()
	defer j.mutex.Unlock()
	path := j.agentRecordPath(ownerContactDir, agentID)
	_, owned, err := readOwnerContact(path, agentID)
	if err != nil {
		return false, err
	}
	if owned {
		if err := os.Remove(path); err != nil {
			return false, errors.New("remove owner contact")
		}
		if err := syncDirectory(filepath.Dir(path)); err != nil {
			return false, err
		}
	}
	if err := contactFailpoint(StepRemoveOwner); err != nil {
		return false, err
	}
	invited, err := j.removeInvitedContactLocked(agentID)
	if err != nil {
		return false, err
	}
	return owned || invited, nil
}

func readOwnerContact(path, agentID string) (OwnerContact, bool, error) {
	raw, err := readRecordBytes(path)
	if errors.Is(err, os.ErrNotExist) {
		return OwnerContact{}, false, nil
	}
	if err != nil {
		return OwnerContact{}, false, err
	}
	var record OwnerContact
	if err := json.Unmarshal(raw, &record); err != nil || record.Schema != ownerContactSchema ||
		record.AgentID != agentID || record.AddedAtUnix == 0 ||
		record.Lift != nil && (!revocationArmPattern.MatchString(record.Lift.RevocationArm) || record.Lift.LiftedAtUnix == 0) {
		return OwnerContact{}, false, errors.New("invalid owner contact record")
	}
	return record, true, nil
}
