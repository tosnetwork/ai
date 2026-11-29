package agentpacketrelay

import (
	"encoding/hex"
	"errors"
	"io/fs"
	"os"
	"path/filepath"
	"reflect"
	"strings"
	"syscall"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
)

func v2EIO(name string) error { return &fs.PathError{Op: "read", Path: name, Err: syscall.EIO} }

// v2FailReads makes the next n reads of files whose name has prefix fail with
// EIO, and reports how many reads it refused.
func v2FailReads(s *V2Store, prefix string, n int) *int {
	refused := new(int)
	s.disk.beforeRead = func(name string) error {
		if strings.HasPrefix(name, prefix) && *refused < n {
			*refused++
			return v2EIO(name)
		}
		return nil
	}
	return refused
}

type v2FaultFixture struct {
	s     *V2Store
	agent agentDigest
	now   uint64
	ids   [][32]byte
}

// newV2FaultFixture deposits count stranger envelopes into one mailbox, one
// per client address so no per-address bound applies.
func newV2FaultFixture(t *testing.T, count int) *v2FaultFixture {
	t.Helper()
	s := v2Open(t, filepath.Join(v2Temp(t), "v2"), DefaultV2Limits(1024, 64<<20), testStart)
	t.Cleanup(func() { v2Close(t, s) })
	r := newRecipient(t)
	now := uint64(testStart.Unix())
	f := &v2FaultFixture{s: s, now: now}
	f.agent, _ = parseAgentText(r.agentID)
	for i := range count {
		e := r.seal(t, testPacket(1), now+3600)
		if got := v2Deposit(t, s, r, e, v2Loopback(i+1), now, nil); got != depositCreated {
			t.Fatal("deposit refused", got)
		}
		f.ids = append(f.ids, e.id)
	}
	return f
}
func (f *v2FaultFixture) get(t *testing.T, i int) error {
	t.Helper()
	_, err := f.s.get(t.Context(), f.agent, f.ids[i], f.now)
	return err
}
func (f *v2FaultFixture) file(i int) string {
	return filepath.Join(f.s.disk.root, "records", keyFileName(entryKey{f.agent, f.ids[i]}))
}

// One EIO is re-verified by a second read, which succeeds: the request is
// answered and nothing is counted against the store.
func TestV2SingleReadErrorIsReverified(t *testing.T) {
	f := newV2FaultFixture(t, 1)
	refused := v2FailReads(f.s, "records/", 1)
	if err := f.get(t, 0); err != nil {
		t.Fatal("a re-verified read was refused", err)
	}
	if *refused != 1 {
		t.Fatal("the injected failure was not reached", *refused)
	}
	if h := f.s.IOHealth(); h.Poisoned || h.TransientReadFailures != 0 || h.ConsecutiveFailures != 0 {
		t.Fatalf("a recovered read was counted: %+v", h)
	}
}

// An EIO on both reads refuses only that request with a retryable 503; the
// next request succeeds and the store stays available.
func TestV2TransientReadRefusesOnlyThatRequest(t *testing.T) {
	f := newV2HTTP(t)
	e := f.r.seal(t, testPacket(1), unixNow(f.clock.Now())+3600)
	path := f.mail() + "/" + hex.EncodeToString(e.id[:])
	f.serve(t, "PUT", path, e.envelope, false, 201)
	refused := v2FailReads(f.s.store, "records/", 2)
	w := f.serve(t, "GET", path, nil, true, 503)
	if *refused != 2 || w.Header().Get("Retry-After") != "1" || !strings.Contains(w.Body.String(), `"code":"unavailable"`) {
		t.Fatal("transient read not answered as retryable", *refused, w.Header(), w.Body.String())
	}
	if h := f.s.store.IOHealth(); h.Poisoned || h.TransientReadFailures != 1 || h.ConsecutiveFailures != 1 {
		t.Fatalf("transient read poisoned or went uncounted: %+v", h)
	}
	w = f.serve(t, "GET", path, nil, true, 200)
	if w.Body.String() != string(e.envelope) {
		t.Fatal("retried fetch returned other bytes")
	}
	f.serve(t, "GET", f.mail(), nil, true, 200)
	if h := f.s.store.IOHealth(); h.Poisoned || h.ConsecutiveFailures != 0 {
		t.Fatalf("a successful read did not clear the failure run: %+v", h)
	}
}

// Every proof of corruption poisons the whole store, also when the first read
// failed with EIO and the re-verification found the damage.
func TestV2CorruptRecordPoisonsStore(t *testing.T) {
	for _, tc := range []struct {
		name     string
		damage   func(t *testing.T, f *v2FaultFixture)
		firstEIO bool
	}{
		{"checksum", func(t *testing.T, f *v2FaultFixture) {
			v2Rewrite(t, f.file(0), func(b []byte) []byte { b[len(b)/2] ^= 1; return b })
		}, false},
		{"truncated", func(t *testing.T, f *v2FaultFixture) {
			v2Rewrite(t, f.file(0), func(b []byte) []byte { return b[:len(b)-7] })
		}, false},
		{"empty", func(t *testing.T, f *v2FaultFixture) { v2Rewrite(t, f.file(0), func([]byte) []byte { return nil }) }, false},
		{"missing", func(t *testing.T, f *v2FaultFixture) {
			if err := os.Remove(f.file(0)); err != nil {
				t.Fatal(err)
			}
		}, false},
		{"index-mismatch", func(t *testing.T, f *v2FaultFixture) {
			rec, err := f.s.readRecordFile(filepath.Base(f.file(0)))
			if err != nil {
				t.Fatal(err)
			}
			rec.Expires--
			raw, err := encodeV2(rec)
			if err != nil {
				t.Fatal(err)
			}
			v2Rewrite(t, f.file(0), func([]byte) []byte { return raw })
		}, false},
		{"received-mismatch", func(t *testing.T, f *v2FaultFixture) { v2RewriteRecord(t, f, func(r *v2Record) { r.Received++ }) }, false},
		{"received-mismatch-after-eio", func(t *testing.T, f *v2FaultFixture) { v2RewriteRecord(t, f, func(r *v2Record) { r.Received++ }) }, true},
		{"client-mismatch-after-eio", func(t *testing.T, f *v2FaultFixture) {
			v2RewriteRecord(t, f, func(r *v2Record) { r.Client = v2Loopback(99) })
		}, true},
		{"corrupt-after-eio", func(t *testing.T, f *v2FaultFixture) {
			v2Rewrite(t, f.file(0), func(b []byte) []byte { return b[:len(b)-1] })
		}, true},
	} {
		t.Run(tc.name, func(t *testing.T) {
			f := newV2FaultFixture(t, 2)
			tc.damage(t, f)
			if tc.firstEIO {
				v2FailReads(f.s, "records/", 1)
			}
			err := f.get(t, 0)
			if !errors.Is(err, ErrStoreUnavailable) || errors.Is(err, errV2StoreRetry) {
				t.Fatal("corruption answered as retryable", err)
			}
			if !f.s.IOHealth().Poisoned {
				t.Fatal("corruption left the store usable")
			}
			if err = f.get(t, 1); !errors.Is(err, ErrStoreUnavailable) {
				t.Fatal("poisoned store served another record", err)
			}
		})
	}
}

// v2RewriteRecord replaces record 0 with a valid, checksummed record whose
// metadata differs from the index.
func v2RewriteRecord(t *testing.T, f *v2FaultFixture, change func(*v2Record)) {
	t.Helper()
	rec, err := f.s.readRecordFile(filepath.Base(f.file(0)))
	if err != nil {
		t.Fatal(err)
	}
	change(&rec)
	if err = rec.validate(); err != nil {
		t.Fatal("the rewritten record must stay valid on its own", err)
	}
	raw, err := encodeV2(rec)
	if err != nil {
		t.Fatal(err)
	}
	v2Rewrite(t, f.file(0), func([]byte) []byte { return raw })
}

// sameIndex lists every field by hand; a new field must be added there.
func TestV2RecordIndexComparisonCoversEveryField(t *testing.T) {
	if n := reflect.TypeOf(v2Record{}).NumField(); n != 13 {
		t.Fatalf("v2Record has %d fields; update sameIndex and this count", n)
	}
}

// Removing an indexed file that is already gone is evidence the disk changed
// under the index, so expiry must poison the store rather than succeed.
func TestV2RemovingAMissingIndexedFilePoisons(t *testing.T) {
	t.Run("record", func(t *testing.T) {
		f := newV2FaultFixture(t, 1)
		if err := os.Remove(f.file(0)); err != nil {
			t.Fatal(err)
		}
		if err := f.s.Sweep(testStart.Add(2 * time.Hour)); !errors.Is(err, ErrStoreUnavailable) || !f.s.IOHealth().Poisoned {
			t.Fatal("expiring a missing record left the store usable", err)
		}
	})
	t.Run("hint", func(t *testing.T) {
		f := newV2HTTP(t)
		f.s.directory = true
		raw, digest := directoryHint(t, f, 0)
		f.serve(t, "PUT", "/v2/hints/"+f.r.agentID, raw, false, 204)
		agent, _ := parseAgentText(f.r.agentID)
		if err := os.Remove(filepath.Join(f.s.store.disk.root, "controls", "h-"+hexAgent(agent)+"-"+hexAgent(digest))); err != nil {
			t.Fatal(err)
		}
		if err := f.s.store.Sweep(f.clock.Now().Add(7 * time.Hour)); !errors.Is(err, ErrStoreUnavailable) || !f.s.store.IOHealth().Poisoned {
			t.Fatal("expiring a missing hint left the store usable", err)
		}
	})
	t.Run("present-file-still-removed", func(t *testing.T) {
		f := newV2FaultFixture(t, 1)
		if err := f.s.Sweep(testStart.Add(2 * time.Hour)); err != nil || f.s.IOHealth().Poisoned {
			t.Fatal("expiry of a present record failed", err)
		}
		if _, err := os.Stat(f.file(0)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("expired record not removed", err)
		}
	})
}

func v2Rewrite(t *testing.T, path string, change func([]byte) []byte) {
	t.Helper()
	raw, err := os.ReadFile(path)
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(path, change(raw), 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestV2PersistentIOErrorsEscalate(t *testing.T) {
	t.Run("consecutive", func(t *testing.T) {
		f := newV2FaultFixture(t, v2MaxConsecutiveIOFailures)
		v2FailReads(f.s, "records/", 1<<30)
		for i := range v2MaxConsecutiveIOFailures - 1 {
			if err := f.get(t, i); !errors.Is(err, errV2StoreRetry) {
				t.Fatal("refusal", i, "was not retryable", err)
			}
		}
		if err := f.get(t, v2MaxConsecutiveIOFailures-1); !errors.Is(err, ErrStoreUnavailable) || errors.Is(err, errV2StoreRetry) || !f.s.IOHealth().Poisoned {
			t.Fatal("persistent I/O failures did not poison the store", err)
		}
	})
	t.Run("success-resets", func(t *testing.T) {
		f := newV2FaultFixture(t, v2MaxConsecutiveIOFailures)
		for round := range 2 {
			v2FailReads(f.s, "records/", 1<<30)
			for i := range v2MaxConsecutiveIOFailures - 1 {
				if err := f.get(t, (i+round)%v2MaxConsecutiveIOFailures); !errors.Is(err, errV2StoreRetry) {
					t.Fatal("refusal was not retryable", round, i, err)
				}
			}
			f.s.disk.beforeRead = nil
			if err := f.get(t, v2MaxConsecutiveIOFailures-1); err != nil {
				t.Fatal(err)
			}
		}
		if h := f.s.IOHealth(); h.Poisoned || h.TransientReadFailures != 2*(v2MaxConsecutiveIOFailures-1) {
			t.Fatalf("interleaved successes did not reset the run: %+v", h)
		}
	})
	t.Run("per-file", func(t *testing.T) {
		f := newV2FaultFixture(t, 2)
		bad := "records/" + keyFileName(entryKey{f.agent, f.ids[0]})
		f.s.disk.beforeRead = func(name string) error {
			if name == bad {
				return v2EIO(name)
			}
			return nil
		}
		for i := range v2MaxFileIOFailures {
			err := f.get(t, 0)
			if i < v2MaxFileIOFailures-1 && !errors.Is(err, errV2StoreRetry) {
				t.Fatal("refusal was not retryable", i, err)
			}
			if i == v2MaxFileIOFailures-1 && (errors.Is(err, errV2StoreRetry) || !f.s.IOHealth().Poisoned) {
				t.Fatal("a persistently unreadable record did not poison the store", err)
			}
			if i < v2MaxFileIOFailures-1 {
				if err = f.get(t, 1); err != nil {
					t.Fatal("a healthy record was refused", err)
				}
			}
		}
	})
}

// A hint read follows the same rule as a record read.
func TestV2TransientHintReadRefusesOnlyThatRequest(t *testing.T) {
	f := newV2HTTP(t)
	f.s.directory = true
	raw, digest := directoryHint(t, f, 0)
	path := "/v2/hints/" + f.r.agentID
	f.serve(t, "PUT", path, raw, false, 204)
	refused := v2FailReads(f.s.store, "controls/h-", 2)
	w := f.serve(t, "GET", path, nil, false, 503)
	if *refused != 2 || w.Header().Get("Retry-After") != "1" {
		t.Fatal("transient hint read not answered as retryable", *refused, w.Header())
	}
	f.serve(t, "GET", path, nil, false, 200)
	f.serve(t, "GET", path+"/"+hex.EncodeToString(digest[:]), nil, false, 200)
	if f.s.store.IOHealth().Poisoned {
		t.Fatal("transient hint read poisoned the store")
	}
	agent, _ := parseAgentText(f.r.agentID)
	file := filepath.Join(f.s.store.disk.root, "controls", "h-"+hexAgent(agent)+"-"+hexAgent(digest))
	v2Rewrite(t, file, func(b []byte) []byte { return b[:len(b)-3] })
	w = f.serve(t, "GET", path, nil, false, 503)
	if w.Header().Get("Retry-After") != "" || !f.s.store.IOHealth().Poisoned {
		t.Fatal("a corrupt hint did not poison the store")
	}
}

// A write that fails before its rename left the previous file in place, so it
// refuses only that request; one that fails after the rename poisons.
func TestV2CleanWriteFailureRefusesOnlyThatRequest(t *testing.T) {
	f := newV2HTTP(t)
	e := f.r.seal(t, testPacket(1), unixNow(f.clock.Now())+3600)
	path := f.mail() + "/" + hex.EncodeToString(e.id[:])
	failed := 0
	f.s.store.disk.beforeRename = func(name string) error {
		if strings.HasPrefix(name, "records/") && failed == 0 {
			failed++
			return &fs.PathError{Op: "write", Path: name, Err: syscall.ENOSPC}
		}
		return nil
	}
	w := f.serve(t, "PUT", path, e.envelope, false, 503)
	if failed != 1 || w.Header().Get("Retry-After") != "1" {
		t.Fatal("clean write failure not answered as retryable", failed, w.Header())
	}
	if h := f.s.store.IOHealth(); h.Poisoned || h.TransientWriteFailures != 1 {
		t.Fatalf("clean write failure poisoned or went uncounted: %+v", h)
	}
	f.serve(t, "PUT", path, e.envelope, false, 201)
	entries, err := os.ReadDir(filepath.Join(f.s.store.disk.root, "tmp"))
	if err != nil || len(entries) != 0 {
		t.Fatal("a clean failure leaked its temporary file", len(entries), err)
	}
	f.s.store.disk.beforeSync = func(name string) error { return v2EIO(name) }
	e2 := f.r.seal(t, testPacket(2), unixNow(f.clock.Now())+3600)
	w = f.serve(t, "PUT", f.mail()+"/"+hex.EncodeToString(e2.id[:]), e2.envelope, false, 503)
	if w.Header().Get("Retry-After") != "" || !f.s.store.IOHealth().Poisoned {
		t.Fatal("a failure after the rename did not poison the store")
	}
}

// Clean write failures also escalate: a device that refuses every write
// poisons the store after the bound.
func TestV2CleanWriteFailuresEscalate(t *testing.T) {
	s := v2Open(t, filepath.Join(v2Temp(t), "v2"), DefaultV2Limits(1024, 64<<20), testStart)
	defer v2Close(t, s)
	s.disk.beforeRename = func(name string) error { return &fs.PathError{Op: "write", Path: name, Err: syscall.EIO} }
	r := newRecipient(t)
	now := uint64(testStart.Unix())
	for i := range v2MaxConsecutiveIOFailures {
		e := r.seal(t, testPacket(1), now+3600)
		header, err := agentpacketseal.ParseEnvelope(e.envelope)
		if err != nil {
			t.Fatal(err)
		}
		_, err = s.deposit(t.Context(), depositInput{header, e.envelope, v2Loopback(i + 1), now, now + 3600}, nil, v2Usage{32, 2 << 20})
		last := i == v2MaxConsecutiveIOFailures-1
		if !last && !errors.Is(err, errV2StoreRetry) {
			t.Fatal("clean write refusal was not retryable", i, err)
		}
		if last && (errors.Is(err, errV2StoreRetry) || !s.IOHealth().Poisoned) {
			t.Fatal("persistent write failures did not poison the store", err)
		}
	}
	if s.Usage().StrangerEntries != 0 {
		t.Fatal("a refused write changed the index")
	}
}

func TestV2TransientIOClassification(t *testing.T) {
	for _, tc := range []struct {
		err       error
		transient bool
	}{
		{v2EIO("x"), true},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.ENOSPC}, true},
		{os.NewSyscallError("fsync", syscall.EIO), true},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.ENOENT}, false},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.EACCES}, false},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.ENOTDIR}, false},
		{&fs.PathError{Op: "open", Path: "x", Err: syscall.ELOOP}, false},
		{errV2Mismatch, false},
		{errors.New("V2 checksum mismatch"), false},
		{nil, false},
	} {
		if got := v2TransientIO(tc.err); got != tc.transient {
			t.Errorf("%v: transient=%v, want %v", tc.err, got, tc.transient)
		}
	}
}

// Expired revocation entries are valid no-ops. With no prior revocation file,
// filtering them leaves nothing to write and nothing to remove; that must not
// look like a vanished indexed file.
func TestV2ExpiredOnlyRevocationIsANoOp(t *testing.T) {
	path := func(f *v2HTTPFixture) string { return "/v2/mailboxes/" + f.r.agentID + "/revocations" }
	file := func(f *v2HTTPFixture) string {
		agent, _ := parseAgentText(f.r.agentID)
		return filepath.Join(f.s.store.disk.root, "controls", "r-"+hexAgent(agent))
	}
	t.Run("no-prior-record", func(t *testing.T) {
		f := newV2HTTP(t)
		now := unixNow(f.clock.Now())
		body, err := EncodeRevocations([]Revocation{{[32]byte{9}, now - 1}})
		if err != nil {
			t.Fatal(err)
		}
		f.serve(t, "POST", path(f), body, true, 204)
		if f.s.store.IOHealth().Poisoned {
			t.Fatal("an expired-only revocation poisoned a healthy store")
		}
		if _, err = os.Stat(file(f)); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("a no-op revocation created a file", err)
		}
		f.serve(t, "GET", f.mail(), nil, true, 200)
	})
	t.Run("prior-record-expired", func(t *testing.T) {
		f := newV2HTTP(t)
		now := unixNow(f.clock.Now())
		body, err := EncodeRevocations([]Revocation{{[32]byte{9}, now + 60}})
		if err != nil {
			t.Fatal(err)
		}
		f.serve(t, "POST", path(f), body, true, 204)
		if _, err = os.Stat(file(f)); err != nil {
			t.Fatal("revocation not stored", err)
		}
		f.clock.at = f.clock.at.Add(2 * time.Minute)
		body, err = EncodeRevocations([]Revocation{{[32]byte{9}, now + 1}})
		if err != nil {
			t.Fatal(err)
		}
		f.serve(t, "POST", path(f), body, true, 204)
		if _, err = os.Stat(file(f)); !errors.Is(err, os.ErrNotExist) || f.s.store.IOHealth().Poisoned {
			t.Fatal("expired revocations not removed cleanly", err)
		}
	})
}
