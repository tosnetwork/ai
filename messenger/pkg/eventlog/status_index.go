package eventlog

import (
	"encoding/json"
	"errors"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync/atomic"
	"time"
)

// Indexes that keep the runtime's status reads bounded: each answers from the
// entries of one event or one conversation, never from a scan of the whole
// inbound or outbound journal.
//
//   - inbound-open/<conversation>/<event>: one empty marker per inbound event
//     not yet applied or rejected, written before its record and removed when
//     the record reaches either state. A marker without a record, or whose
//     record is no longer offered, is skipped.
//   - outbound-events/<event>/<record file>: one empty marker per device copy
//     of an outbound event, written before the copy's record.
//   - outbound-outcomes/<conversation>.json: the recipient outcome of the
//     copy of the conversation a relay ack settled last.
const (
	openInboundDir     = "inbound-open"
	outboundEventDir   = "outbound-events"
	outboundOutcomeDir = "outbound-outcomes"
)

// recordReads counts journal record reads, for the bound on what one status
// read costs. It is process-wide: a test that measures it must not run in
// parallel with another that uses a journal.
var recordReads atomic.Int64

// MaxUnreadCounted bounds the open events UnreadInConversation examines in
// one conversation; past it the count is a lower bound.
const MaxUnreadCounted = 32

// marker creates an empty file in dir/sub if it is not there yet; with
// durable its directory is synced, so the entry survives a crash.
func marker(dir, sub, name string, durable bool) error {
	parent := filepath.Join(dir, sub)
	if err := os.MkdirAll(parent, 0o700); err != nil {
		return errors.New("create index directory")
	}
	file, err := os.OpenFile(filepath.Join(parent, name), os.O_WRONLY|os.O_CREATE, 0o600)
	if err != nil {
		return errors.New("create index entry")
	}
	if err := file.Close(); err != nil {
		return errors.New("close index entry")
	}
	if !durable {
		return nil
	}
	return syncDirectory(parent)
}

// markerNames reads at most limit entry names of dir/sub, and whether more
// remain; a missing directory has none.
func markerNames(dir, sub string, limit int) ([]string, bool, error) {
	file, err := os.Open(filepath.Join(dir, sub))
	if errors.Is(err, os.ErrNotExist) {
		return nil, false, nil
	}
	if err != nil {
		return nil, false, errors.New("open index directory")
	}
	defer file.Close()
	entries, err := file.ReadDir(limit + 1)
	if err != nil && !errors.Is(err, io.EOF) {
		return nil, false, errors.New("read index directory")
	}
	names := make([]string, 0, len(entries))
	for _, entry := range entries {
		if entry.Type().IsRegular() && !strings.HasPrefix(entry.Name(), ".") {
			names = append(names, entry.Name())
		}
	}
	more := len(names) > limit
	if more {
		names = names[:limit]
	}
	sort.Strings(names)
	return names, more, nil
}

func (j *Journal) openInboundRoot() string { return filepath.Join(j.root, openInboundDir) }
func (j *Journal) outboundEventRoot() string {
	return filepath.Join(j.root, outboundEventDir)
}

// markOpen records that an inbound event of a conversation is not finished.
// It is not synced: a marker a crash loses only leaves that event out of an
// unread count, and the event is still offered by inbox.pending.
func (j *Journal) markOpen(conversationID, eventID string) error {
	return marker(j.openInboundRoot(), conversationID, eventID, false)
}

// clearOpen removes an inbound event's open marker once its record is
// applied or rejected. A marker left behind by a failed removal is harmless:
// the count reads the record and skips it.
func (j *Journal) clearOpen(record Record) {
	if record.Application != StateApplied && record.Application != StateRejected {
		return
	}
	if err := os.Remove(filepath.Join(j.openInboundRoot(), record.ConversationID, record.EventID)); err != nil &&
		!errors.Is(err, os.ErrNotExist) {
		return
	}
}

// UnreadInConversation counts the conversation's inbound events the runtime
// is offered now, reading the records of at most MaxUnreadCounted open
// events; more reports that further open events were not examined, so the
// count is then a lower bound. accept, when set, further filters the
// offered records (by kind).
func (j *Journal) UnreadInConversation(conversationID string, now time.Time,
	accept func(Record) bool) (count int, more bool, err error) {
	if err := j.usable(); err != nil {
		return 0, false, err
	}
	if !convPattern.MatchString(conversationID) {
		return 0, false, errors.New("invalid conversation identifier")
	}
	if now.IsZero() || now.Unix() < 0 {
		return 0, false, errors.New("invalid unread count time")
	}
	j.mutex.Lock()
	defer j.mutex.Unlock()
	names, more, err := markerNames(j.openInboundRoot(), conversationID, MaxUnreadCounted)
	if err != nil {
		return 0, false, err
	}
	seconds := uint64(now.Unix())
	for _, name := range names {
		if !eventPattern.MatchString(name) {
			continue
		}
		record, err := readRecord(j.path(name))
		if err != nil || record.ConversationID != conversationID {
			continue
		}
		offered, err := j.offeredLocked(record, seconds)
		if err != nil {
			return 0, false, err
		}
		if offered && (accept == nil || accept(record)) {
			count++
		}
	}
	return count, more, nil
}

// markCopy records a device copy of an outbound event before its record. It
// is synced: a message's status is computed from the copies it lists.
func (j *Journal) markCopy(eventID, recordPath string) error {
	return marker(j.outboundEventRoot(), eventID, filepath.Base(recordPath), true)
}

// outcome is the recipient outcome of a conversation's latest settled copy.
type outcome struct {
	Outcome       string `json:"outcome"`
	SettledAtUnix uint64 `json:"settled_at_unix"`
}

func (j *Journal) outcomePath(conversationID string) string {
	return filepath.Join(j.root, outboundOutcomeDir, conversationID+".json")
}

// recordOutcome keeps the recipient outcome of a copy a relay ack settled,
// unless a later one is recorded. The caller holds the journal mutex.
func (j *Journal) recordOutcome(delivery Delivery) error {
	if delivery.RecipientOutcome == "" || delivery.SettledAtUnix == 0 {
		return nil
	}
	path := j.outcomePath(delivery.ConversationID)
	if current, found, err := readOutcome(path); err != nil {
		return err
	} else if found && current.SettledAtUnix > delivery.SettledAtUnix {
		return nil
	}
	encoded, err := json.Marshal(outcome{Outcome: delivery.RecipientOutcome, SettledAtUnix: delivery.SettledAtUnix})
	if err != nil {
		return errors.New("encode recipient outcome")
	}
	return j.replace(path, encoded)
}

func readOutcome(path string) (outcome, bool, error) {
	raw, err := readRecordBytes(path)
	if errors.Is(err, os.ErrNotExist) {
		return outcome{}, false, nil
	}
	if err != nil {
		return outcome{}, false, errors.New("read recipient outcome")
	}
	var value outcome
	if err := json.Unmarshal(raw, &value); err != nil {
		return outcome{}, false, errors.New("invalid recipient outcome")
	}
	switch value.Outcome {
	case RecipientAccepted, RecipientDuplicate, RecipientHeld:
	default:
		return outcome{}, false, errors.New("invalid recipient outcome")
	}
	return value, true, nil
}
