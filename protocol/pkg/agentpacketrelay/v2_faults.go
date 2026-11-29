package agentpacketrelay

import (
	"errors"
	"fmt"
	"io/fs"
	"math"
	"net/http"
	"os"
	"syscall"
)

// Escalation bounds for I/O failures that carry no evidence of corruption.
// Each refused request has already re-read its file once, so eight refusals
// in a row are at least sixteen failed reads (or eight failed writes) with no
// successful disk operation between them: that is a failing device, not a
// flicker. A file refused on three requests while other files still read is
// treated as unreadable, which is a damaged store.
const (
	v2MaxConsecutiveIOFailures = 8
	v2MaxFileIOFailures        = 3
	v2RetryAfterSeconds        = "1"
)

// errV2StoreRetry refuses one request after an I/O failure that left the store
// consistent. It is still a store-unavailable error, so every existing
// mapping answers 503; handlers add Retry-After for it.
var errV2StoreRetry = fmt.Errorf("%w: transient I/O failure", ErrStoreUnavailable)

// errV2Mismatch is a file that read but disagrees with the in-memory index.
var errV2Mismatch = errors.New("V2 file disagrees with its index")

// V2IOHealth counts the I/O failures the store refused without poisoning.
type V2IOHealth struct {
	TransientReadFailures  uint64
	TransientWriteFailures uint64
	ConsecutiveFailures    int
	Poisoned               bool
}

// IOHealth reports the store's I/O failure counters.
func (s *V2Store) IOHealth() V2IOHealth {
	s.mu.Lock()
	defer s.mu.Unlock()
	return V2IOHealth{s.readFailures, s.writeFailures, s.consecutiveIO, s.poisoned}
}

// v2TransientIO reports whether err is an operating-system I/O failure that
// says nothing about a file's contents. A missing file, a file of the wrong
// type, a permission change and every validation failure of this package are
// evidence that the store changed under the index, never transient.
func v2TransientIO(err error) bool {
	var pathErr *fs.PathError
	var sysErr *os.SyscallError
	if err == nil || (!errors.As(err, &pathErr) && !errors.As(err, &sysErr)) {
		return false
	}
	for _, structural := range []error{fs.ErrNotExist, fs.ErrPermission, syscall.ENOTDIR, syscall.EISDIR, syscall.ELOOP} {
		if errors.Is(err, structural) {
			return false
		}
	}
	return true
}

// poisonLocked makes the store refuse every request until it is reopened.
func (s *V2Store) poisonLocked() error {
	s.poisoned = true
	return ErrStoreUnavailable
}

func (s *V2Store) ioSucceededLocked(name string) {
	s.consecutiveIO = 0
	delete(s.fileIO, name)
}

// ioFailedLocked counts one refused request and escalates to poisoning when
// the failures persist. Reads track the file so a single unreadable record or
// hint cannot be refused for ever; writes track only the consecutive count,
// because a failed new file has no name worth remembering.
func (s *V2Store) ioFailedLocked(name string, write bool) error {
	s.consecutiveIO++
	if write {
		if s.writeFailures < math.MaxUint64 {
			s.writeFailures++
		}
	} else {
		if s.readFailures < math.MaxUint64 {
			s.readFailures++
		}
		s.fileIO[name]++
		if s.fileIO[name] >= v2MaxFileIOFailures {
			return s.poisonLocked()
		}
	}
	if s.consecutiveIO >= v2MaxConsecutiveIOFailures {
		return s.poisonLocked()
	}
	return errV2StoreRetry
}

// forgetFileLocked drops the failure history of a file the store removed.
func (s *V2Store) forgetFileLocked(name string) { delete(s.fileIO, name) }

// readVerifiedLocked runs read, which loads one indexed file and checks it
// against the index. An I/O failure is re-verified by reading the file again:
// a second I/O failure refuses only this request; any corruption evidence, on
// the first or the second read, poisons the store.
func (s *V2Store) readVerifiedLocked(name string, read func() error) error {
	err := read()
	if v2TransientIO(err) {
		err = read()
	}
	switch {
	case err == nil:
		s.ioSucceededLocked(name)
		return nil
	case v2TransientIO(err):
		return s.ioFailedLocked(name, false)
	default:
		return s.poisonLocked()
	}
}

// writeLocked publishes one file. A failure before the rename, with the
// temporary file removed, left the previous file in place: it refuses only
// this request. A failure at or after the rename leaves the visible state
// uncertain and poisons the store.
func (s *V2Store) writeLocked(name string, raw []byte) error {
	uncertain, err := s.disk.writeChecked(name, raw)
	switch {
	case err == nil:
		s.ioSucceededLocked(name)
		return nil
	case !uncertain && v2TransientIO(err):
		return s.ioFailedLocked(name, true)
	default:
		return s.poisonLocked()
	}
}

// v2StoreFail answers a refused store operation; a transient refusal tells
// the client when to retry.
func v2StoreFail(w http.ResponseWriter, err error) {
	if errors.Is(err, errV2StoreRetry) {
		w.Header().Set("Retry-After", v2RetryAfterSeconds)
	}
	v2Fail(w, http.StatusServiceUnavailable, CodeUnavailable)
}
