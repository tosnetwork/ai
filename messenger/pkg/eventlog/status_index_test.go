package eventlog

import (
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/canon"
	"github.com/tosnetwork/ai/messenger/pkg/e2ee"
)

// These tests measure recordReads, a process-wide counter, and so do not run
// in parallel.

const otherConvo = "conv_" + "1111111111111111111111111111111111111111111111111111111111111111"

func eventID(n int) string { return fmt.Sprintf("evt_%064x", n+1) }

// reads runs read and returns how many journal records it read.
func reads(read func()) int64 {
	before := recordReads.Load()
	read()
	return recordReads.Load() - before
}

// A message's status reads the copies of that message only, however many
// other outbound messages the journal holds.
func TestEventCopiesReadsOnlyTheEventsCopies(t *testing.T) {
	journal, _ := openJournal(t)
	for n := 0; n < 200; n++ {
		if _, _, err := journal.Enqueue(outbound(eventID(n))); err != nil {
			t.Fatal(err)
		}
	}
	target := eventID(500)
	for _, device := range []string{"dev_" + fmt.Sprintf("%064x", 1), "dev_" + fmt.Sprintf("%064x", 2),
		"dev_" + fmt.Sprintf("%064x", 3)} {
		copyID, err := NewDeliveryCopyID(target, endpoint, device)
		if err != nil {
			t.Fatal(err)
		}
		request := outbound(target)
		request.DeliveryID, request.RecipientDeviceID = copyID, device
		if _, _, err := journal.Enqueue(request); err != nil {
			t.Fatal(err)
		}
	}
	var copies []Delivery
	read := reads(func() {
		var err error
		if copies, err = journal.EventCopies(target); err != nil {
			t.Fatal(err)
		}
	})
	if len(copies) != 3 || read > 3 {
		t.Fatalf("status of one message: %d copies, %d records read", len(copies), read)
	}
	if legacy, err := journal.EventCopies(eventID(7)); err != nil || len(legacy) != 1 || legacy[0].EventID != eventID(7) {
		t.Fatalf("a single-target message: %+v %v", legacy, err)
	}
	if none, err := journal.EventCopies(eventID(900)); err != nil || len(none) != 0 {
		t.Fatalf("an unknown message: %+v %v", none, err)
	}
}

// The latest recipient outcome of a conversation is one record, kept when a
// relay ack settles a copy, however many outbound copies the journal holds.
func TestLatestRecipientOutcomeReadsOneRecord(t *testing.T) {
	journal, _ := openJournal(t)
	for n := 0; n < 200; n++ {
		if _, _, err := journal.Enqueue(outbound(eventID(n))); err != nil {
			t.Fatal(err)
		}
	}
	now := time.Unix(int64(acceptAt), 0)
	if outcome, err := journal.LatestRecipientOutcome(convo); err != nil || outcome != "" {
		t.Fatalf("before any ack: %q %v", outcome, err)
	}
	copyID, ciphertext := relayCopy(t, journal, now)
	match := RelayAckMatch{SessionID: session(0x11), DeviceID: relayPeerDevice, CiphertextDigest: canon.Digest(ciphertext),
		Outcome: RecipientHeld}
	if _, changed, err := journal.DeliveredByAck(copyID, match, now); err != nil || !changed {
		t.Fatalf("ack: %v %v", changed, err)
	}
	var outcome string
	read := reads(func() {
		var err error
		if outcome, err = journal.LatestRecipientOutcome(convo); err != nil {
			t.Fatal(err)
		}
	})
	if outcome != RecipientHeld || read > 1 {
		t.Fatalf("latest outcome %q, %d records read", outcome, read)
	}
}

// An unread count reads the open events of its own conversation, at most
// MaxUnreadCounted of them, and drops an event once the runtime completed it.
// Each examined event costs its record and its moderation decision.
func TestUnreadInConversationIsBounded(t *testing.T) {
	journal, _ := openJournal(t)
	now := time.Unix(int64(acceptAt), 0)
	for n := 0; n < 300; n++ {
		accepted := entry(eventID(n), endpoint)
		accepted.ConversationID = otherConvo
		if _, _, err := journal.Accept(accepted); err != nil {
			t.Fatal(err)
		}
	}
	for n := 1000; n < 1005; n++ {
		if _, _, err := journal.Accept(entry(eventID(n), endpoint)); err != nil {
			t.Fatal(err)
		}
	}
	count, more := 0, false
	read := reads(func() {
		var err error
		if count, more, err = journal.UnreadInConversation(convo, now, nil); err != nil {
			t.Fatal(err)
		}
	})
	if count != 5 || more || read > 2*5 {
		t.Fatalf("unread %d (more %v), %d records read", count, more, read)
	}
	leaseID := lease(1)
	if _, err := journal.ClaimForApplication(eventID(1000), leaseID, now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.CompleteApplication(eventID(1000), leaseID, now); err != nil {
		t.Fatal(err)
	}
	read = reads(func() {
		var err error
		if count, more, err = journal.UnreadInConversation(convo, now, nil); err != nil {
			t.Fatal(err)
		}
	})
	if count != 4 || read > 2*4 {
		t.Fatalf("after one completion: unread %d, %d records read", count, read)
	}
	for n := 2000; n < 2040; n++ {
		if _, _, err := journal.Accept(entry(eventID(n), endpoint)); err != nil {
			t.Fatal(err)
		}
	}
	read = reads(func() {
		var err error
		if count, more, err = journal.UnreadInConversation(convo, now, nil); err != nil {
			t.Fatal(err)
		}
	})
	if count != MaxUnreadCounted || !more || read > 2*MaxUnreadCounted {
		t.Fatalf("a long backlog: unread %d (more %v), %d records read", count, more, read)
	}
	pending, err := journal.ListPending(now, 0)
	if err != nil {
		t.Fatal(err)
	}
	inConvo := 0
	for _, record := range pending {
		if record.ConversationID == convo {
			inConvo++
		}
	}
	if inConvo != 44 {
		t.Fatalf("the pending listing disagrees: %d", inConvo)
	}
}

// openMarkers counts a conversation's open event markers.
func openMarkers(t *testing.T, journal *Journal, conversationID string) int {
	t.Helper()
	entries, err := os.ReadDir(filepath.Join(journal.openInboundRoot(), conversationID))
	if errors.Is(err, os.ErrNotExist) {
		return 0
	}
	if err != nil {
		t.Fatal(err)
	}
	return len(entries)
}

func finish(t *testing.T, journal *Journal, eventID string, now time.Time) {
	t.Helper()
	leaseID := lease(1)
	if _, err := journal.ClaimForApplication(eventID, leaseID, now, time.Minute); err != nil {
		t.Fatal(err)
	}
	if _, err := journal.CompleteApplication(eventID, leaseID, now); err != nil {
		t.Fatal(err)
	}
}

// A second copy of an event already finished, as every relayed message
// arrives twice, marks nothing: after many such duplicates the unread count
// still agrees with the pending listing and the index holds open events only.
// A conflicting copy marks nothing either.
func TestDuplicatesOfFinishedEventsLeaveNoOpenMarker(t *testing.T) {
	journal, _ := openJournal(t)
	now := time.Unix(int64(acceptAt), 0)
	for n := 0; n < 200; n++ {
		if _, _, err := journal.Accept(entry(eventID(n), endpoint)); err != nil {
			t.Fatal(err)
		}
		finish(t, journal, eventID(n), now)
		if fresh, _, err := journal.Accept(entry(eventID(n), endpoint)); err != nil || fresh {
			t.Fatalf("duplicate %d: fresh=%v %v", n, fresh, err)
		}
	}
	conflicting := entry(eventID(0), endpoint)
	conflicting.Payload = []byte(`{"event":"other bytes"}`)
	if _, _, err := journal.Accept(conflicting); !errors.Is(err, ErrConflict) {
		t.Fatalf("a conflicting copy: %v", err)
	}
	if _, _, err := journal.Accept(entry(eventID(500), endpoint)); err != nil {
		t.Fatal(err)
	}
	count, more, err := journal.UnreadInConversation(convo, now, nil)
	if err != nil {
		t.Fatal(err)
	}
	pending, err := journal.ListPending(now, 0)
	if err != nil {
		t.Fatal(err)
	}
	if count != len(pending) || count != 1 || more || openMarkers(t, journal, convo) != 1 {
		t.Fatalf("unread %d (more %v) against %d pending, %d markers", count, more, len(pending),
			openMarkers(t, journal, convo))
	}
}

// When another writer creates the record between an event's open marker
// and its own create, the marker stays only if that record is still open.
func TestALostCreateRaceKeepsNoMarkerForAFinishedRecord(t *testing.T) {
	journal, _ := openJournal(t)
	now := time.Unix(int64(acceptAt), 0)
	if _, _, err := journal.Accept(entry(eventA, endpoint)); err != nil {
		t.Fatal(err)
	}
	finish(t, journal, eventA, now)
	path := journal.path(eventA)
	finished, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.Remove(path); err != nil {
		t.Fatal(err)
	}
	beforeRecordCreate = func(target string) {
		if err := os.WriteFile(target, finished, 0o600); err != nil {
			t.Error(err)
		}
	}
	t.Cleanup(func() { beforeRecordCreate = nil })
	if fresh, _, err := journal.Accept(entry(eventA, endpoint)); err != nil || fresh {
		t.Fatalf("the losing create: fresh=%v %v", fresh, err)
	}
	if markers := openMarkers(t, journal, convo); markers != 0 {
		t.Fatalf("a finished record kept %d open markers", markers)
	}
}

// Opening the journal drops open markers whose record is missing or
// finished, and keeps those of open events.
func TestOpeningTheJournalSweepsStaleOpenMarkers(t *testing.T) {
	journal, root := openJournal(t)
	now := time.Unix(int64(acceptAt), 0)
	for n := 0; n < 3; n++ {
		if _, _, err := journal.Accept(entry(eventID(n), endpoint)); err != nil {
			t.Fatal(err)
		}
	}
	finish(t, journal, eventID(0), now)
	for _, stale := range []string{eventID(0), eventID(900)} {
		if err := journal.markOpen(convo, stale); err != nil {
			t.Fatal(err)
		}
	}
	if markers := openMarkers(t, journal, convo); markers != 4 {
		t.Fatalf("set up %d markers", markers)
	}
	if err := journal.Close(); err != nil {
		t.Fatal(err)
	}
	reopened, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = reopened.Close() })
	if markers := openMarkers(t, reopened, convo); markers != 2 {
		t.Fatalf("after the sweep %d markers, want the 2 open events'", markers)
	}
}

// The first copy of an event creates its index directory; the directory
// holding it is synced too, so a crash cannot lose the new entry while the
// copy's record survives.
func TestTheFirstCopyIndexEntryIsDurable(t *testing.T) {
	journal, _ := openJournal(t)
	var synced []string
	directorySynced = func(path string) { synced = append(synced, path) }
	t.Cleanup(func() { directorySynced = nil })
	if _, _, err := journal.Enqueue(outbound(eventA)); err != nil {
		t.Fatal(err)
	}
	want := map[string]bool{journal.outboundEventRoot(): false, filepath.Join(journal.outboundEventRoot(), eventA): false}
	for _, path := range synced {
		if _, ok := want[path]; ok {
			want[path] = true
		}
	}
	for path, done := range want {
		if !done {
			t.Fatalf("%s was not synced: %v", path, synced)
		}
	}
}

// Opening a journal syncs its root, so the index directories it creates on a
// first open, the outcome directory among them, survive a crash.
func TestOpeningAJournalSyncsItsDirectories(t *testing.T) {
	root := t.TempDir() + "/state"
	covered := false
	directorySynced = func(path string) {
		// A sync of the root counts only once the directories exist.
		if _, err := os.Lstat(filepath.Join(root, outboundOutcomeDir)); path == root && err == nil {
			covered = true
		}
	}
	t.Cleanup(func() { directorySynced = nil })
	journal, err := Open(root)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = journal.Close() })
	if !covered {
		t.Fatal("the journal root was not synced after its directories were created")
	}
}

// Two copies of one conversation settled in the same second keep their
// order: a repeated ack of the earlier copy never replaces the later copy's
// outcome, though their settlement seconds are equal.
func TestSettlementsInOneSecondKeepTheirOrder(t *testing.T) {
	journal, _ := openJournal(t)
	now := time.Unix(int64(acceptAt), 0)
	first, firstCiphertext := relayCopy(t, journal, now)
	device := "dev_" + strings.Repeat("8", 64)
	second, err := NewDeliveryCopyID(eventA, endpoint, device)
	if err != nil {
		t.Fatal(err)
	}
	request := outbound(eventA)
	request.DeliveryID, request.RecipientDeviceID = second, device
	if _, _, err := journal.Enqueue(request); err != nil {
		t.Fatal(err)
	}
	secondCiphertext := []byte("the second sealed copy")
	if _, err := journal.CommitSealed(session(0x11), algorithm, 1, e2ee.State("advanced again"), second,
		heldAttempt(t, journal, second, now), secondCiphertext, now); err != nil {
		t.Fatal(err)
	}
	ack := func(copyID, device string, ciphertext []byte, outcome string) {
		t.Helper()
		match := RelayAckMatch{SessionID: session(0x11), DeviceID: device, CiphertextDigest: canon.Digest(ciphertext),
			Outcome: outcome}
		if _, _, err := journal.DeliveredByAck(copyID, match, now); err != nil {
			t.Fatal(err)
		}
	}
	ack(first, relayPeerDevice, firstCiphertext, RecipientHeld)
	ack(second, device, secondCiphertext, RecipientAccepted)
	// The earlier copy's ack again, in the same second.
	ack(first, relayPeerDevice, firstCiphertext, RecipientHeld)
	if outcome, err := journal.LatestRecipientOutcome(convo); err != nil || outcome != RecipientAccepted {
		t.Fatalf("latest outcome after a repeated earlier ack: %q %v", outcome, err)
	}
}
