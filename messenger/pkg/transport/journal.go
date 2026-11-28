package transport

import (
	"bytes"
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strconv"
	"strings"
	"sync"
	"sync/atomic"

	"github.com/tosnetwork/ai/protocol/pkg/agentcarrier"
)

// journalDir is this package's directory inside the lane's state directory,
// beside agentcarrier's own, which never reads it.
const journalDir = "messenger-carry"

// Record bounds. A record is one header line and, until the lane holds the
// packet, the raw packet bytes: no encoding is added to them, and once the
// lane has queued the packet the journal drops its copy, so a packet is
// stored once. A listing reads headers only.
const (
	maxHeaderBytes = 1024
	maxPacketBytes = agentcarrier.MaxPacketBytes
	recordSuffix   = ".rec"
)

// Carry budget bounds: the packet bytes of every record the lane holds,
// sized by default for a small host; strangers' acknowledgements take at
// most an eighth of it.
const (
	DefaultCarryBudgetBytes = 128 << 20
	MinCarryBudgetBytes     = 16 << 20
	MaxCarryBudgetBytes     = 4 << 30
)

var (
	errJournalFull   = errors.New("messenger transport journal is full")
	errPacketMissing = errors.New("messenger transport journal record holds no packet")
)

// Bounds of the records carried for strangers: acknowledgements of copies
// from peers this installation has not admitted. They have their own share
// and a cap per peer, so a flood of strangers' copies cannot take the
// capacity this installation's own sends need.
const (
	maxStrangerAcks        = maxTrackedDelivery / 8
	maxStrangerAcksPerPeer = 8
)

// Record classes.
const (
	classOwn         = ""
	classStrangerAck = "stranger-ack"
)

// carried is one signed packet under its idempotency key: the exact bytes the
// lane carries for it, so a retry or restart never signs the key twice. The
// header fields are what the record file's first line holds; Packet is loaded
// only on demand, and is nil for a header read.
type carried struct {
	Key       string `json:"key"`
	Recipient string `json:"recipient"`
	Deadline  uint64 `json:"deadline"`
	Withdraw  string `json:"withdraw,omitempty"`
	Settled   bool   `json:"settled,omitempty"`
	Class     string `json:"class,omitempty"`
	// PacketBytes and PacketSHA256 name the signed packet; they stay when the
	// journal drops its copy, to check the lane's copy and count the budget.
	PacketBytes  int    `json:"packet_bytes"`
	PacketSHA256 string `json:"packet_sha256"`
	// InFile reports that the record file still holds the packet.
	InFile bool   `json:"in_file,omitempty"`
	Packet []byte `json:"-"`
}

// indexed is what the bounds need of one record.
type indexed struct {
	recipient string
	class     string
	bytes     int64
}

// journal is a private directory of one record per key, each written
// atomically and read strictly. A record is created exclusively: a key is
// signed once, and a second writer of the same key reads the first's bytes.
type journal struct {
	mu    sync.Mutex
	root  string
	cards string
	// sequencePath persists the last packet sequence signed, so sequences
	// stay increasing across restarts and clock steps.
	sequencePath string
	lastSequence uint64
	index        map[string]indexed
	strangers    int
	// perPeer holds, per stranger, the deadlines of its acknowledgement
	// records by record name.
	perPeer map[string]map[string]uint64
	// budget bounds the packet bytes of every record; held and strangerHeld
	// are what the records hold now.
	budget, held, strangerHeld int64
	// keys serializes get, sign and create of one key.
	keys keyLocks
}

// bytesRead counts the bytes the journal reads from record files, for the
// bound on what a listing costs. It is process-wide: a test that measures it
// must not run in parallel with another that opens a journal.
var bytesRead atomic.Int64

func openJournal(stateDir string, budget int64) (*journal, error) {
	if !filepath.IsAbs(stateDir) || filepath.Clean(stateDir) != stateDir ||
		budget < MinCarryBudgetBytes || budget > MaxCarryBudgetBytes {
		return nil, ErrConfig
	}
	base := filepath.Join(stateDir, journalDir)
	j := &journal{root: filepath.Join(base, "records"), cards: filepath.Join(base, cardsDir),
		sequencePath: filepath.Join(base, "sequence"), index: map[string]indexed{}, perPeer: map[string]map[string]uint64{},
		budget: budget}
	for _, dir := range []string{base, j.root, j.cards} {
		if err := os.MkdirAll(dir, 0o700); err != nil {
			return nil, err
		}
		info, err := os.Lstat(dir)
		if err != nil || !info.IsDir() || info.Mode().Perm() != 0o700 {
			return nil, errors.New("messenger transport journal directory must be private")
		}
	}
	// Temporary files of a write interrupted by a crash are not records.
	for _, dir := range []string{base, j.root, j.cards} {
		if err := sweepTemporary(dir); err != nil {
			return nil, err
		}
	}
	if err := j.loadSequence(); err != nil {
		return nil, err
	}
	records, err := j.scan()
	if err != nil {
		return nil, err
	}
	for _, record := range records {
		j.track(recordName(record.Key), record)
	}
	return j, nil
}

func (j *journal) close() error { return nil }

// sweepTemporary removes the temporary files writePrivate and writeExclusive
// leave behind when a process dies mid-write.
func sweepTemporary(dir string) error {
	entries, err := os.ReadDir(dir)
	if err != nil {
		return err
	}
	for _, entry := range entries {
		if !strings.HasPrefix(entry.Name(), ".tmp-") || !entry.Type().IsRegular() {
			continue
		}
		if err := os.Remove(filepath.Join(dir, entry.Name())); err != nil && !errors.Is(err, os.ErrNotExist) {
			return err
		}
	}
	return nil
}

func recordName(key string) string {
	sum := sha256.Sum256([]byte(key))
	return hex.EncodeToString(sum[:]) + recordSuffix
}

func packetDigest(packet []byte) string {
	sum := sha256.Sum256(packet)
	return hex.EncodeToString(sum[:])
}

func (j *journal) track(name string, record carried) {
	if _, known := j.index[name]; known {
		return
	}
	size := int64(record.PacketBytes)
	j.index[name] = indexed{recipient: record.Recipient, class: record.Class, bytes: size}
	j.held += size
	if record.Class == classStrangerAck {
		j.strangers++
		j.strangerHeld += size
		deadlines := j.perPeer[record.Recipient]
		if deadlines == nil {
			deadlines = map[string]uint64{}
			j.perPeer[record.Recipient] = deadlines
		}
		deadlines[name] = record.Deadline
	}
}

// liveStrangerAcks counts a stranger's acknowledgements not yet past their
// deadline: the per-peer cap bounds what is in flight to one stranger, while
// the strangers' share bounds every record the lane still holds.
func (j *journal) liveStrangerAcks(peer string, now uint64) int {
	live := 0
	for _, deadline := range j.perPeer[peer] {
		if deadline > now {
			live++
		}
	}
	return live
}

func (j *journal) untrack(name string) {
	entry, known := j.index[name]
	if !known {
		return
	}
	delete(j.index, name)
	j.held -= entry.bytes
	if entry.class == classStrangerAck {
		j.strangers--
		j.strangerHeld -= entry.bytes
		delete(j.perPeer[entry.recipient], name)
		if len(j.perPeer[entry.recipient]) == 0 {
			delete(j.perPeer, entry.recipient)
		}
	}
}

// get returns a record's header.
func (j *journal) get(key string) (carried, bool, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.readHeader(recordName(key), key)
}

// readHeader reads only the first line of a record file.
func (j *journal) readHeader(name, key string) (carried, bool, error) {
	file, err := os.OpenFile(filepath.Join(j.root, name), os.O_RDONLY|noFollow, 0)
	if errors.Is(err, os.ErrNotExist) {
		return carried{}, false, nil
	}
	if err != nil {
		return carried{}, false, err
	}
	defer file.Close()
	info, err := file.Stat()
	if err != nil || !info.Mode().IsRegular() {
		return carried{}, false, errors.New("messenger transport journal record is unreadable")
	}
	prefix := make([]byte, maxHeaderBytes+1)
	n, err := io.ReadFull(file, prefix)
	bytesRead.Add(int64(n))
	if err != nil && !errors.Is(err, io.ErrUnexpectedEOF) {
		return carried{}, false, errors.New("messenger transport journal record is unreadable")
	}
	line, _, found := bytes.Cut(prefix[:n], []byte{'\n'})
	if !found {
		return carried{}, false, errors.New("messenger transport journal record has no header")
	}
	record, err := decodeHeader(line, name, key)
	if err != nil {
		return carried{}, false, err
	}
	body := int64(0)
	if record.InFile {
		body = int64(record.PacketBytes)
	}
	if info.Size() != int64(len(line))+1+body {
		return carried{}, false, errors.New("messenger transport journal record has the wrong length")
	}
	return record, true, nil
}

func decodeHeader(line []byte, name, key string) (carried, error) {
	var record carried
	decoder := json.NewDecoder(bytes.NewReader(line))
	decoder.DisallowUnknownFields()
	if err := decoder.Decode(&record); err != nil || record.Key == "" || len(record.Key) > 128 ||
		(key != "" && record.Key != key) || recordName(record.Key) != name || record.Deadline == 0 ||
		record.PacketBytes < 1 || record.PacketBytes > maxPacketBytes || len(record.PacketSHA256) != 64 ||
		(record.Class != classOwn && record.Class != classStrangerAck) {
		return carried{}, errors.New("messenger transport journal record is invalid")
	}
	return record, nil
}

// packet reads the packet a record file still holds and checks it against
// the header; errPacketMissing when the journal dropped it.
func (j *journal) packet(key string) ([]byte, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	name := recordName(key)
	record, found, err := j.readHeader(name, key)
	if err != nil {
		return nil, err
	}
	if !found || !record.InFile {
		return nil, errPacketMissing
	}
	raw, err := readBounded(filepath.Join(j.root, name), int64(maxHeaderBytes+1+maxPacketBytes))
	bytesRead.Add(int64(len(raw)))
	if err != nil {
		return nil, err
	}
	_, packet, _ := bytes.Cut(raw, []byte{'\n'})
	if len(packet) != record.PacketBytes || packetDigest(packet) != record.PacketSHA256 {
		return nil, errors.New("messenger transport journal packet does not match its header")
	}
	return packet, nil
}

func encodeRecord(record carried, packet []byte) ([]byte, error) {
	header, err := json.Marshal(record)
	if err != nil || len(header) > maxHeaderBytes {
		return nil, errors.New("messenger transport journal header exceeds its bound")
	}
	encoded := make([]byte, 0, len(header)+1+len(packet))
	encoded = append(encoded, header...)
	encoded = append(encoded, '\n')
	return append(encoded, packet...), nil
}

// create writes a new record with its packet unless one exists for its key,
// and returns the header the journal holds: the new one, with its packet, or
// the existing one, whose bytes win and whose packet the caller loads.
func (j *journal) create(record carried, now uint64) (carried, error) {
	if len(record.Packet) == 0 || len(record.Packet) > maxPacketBytes {
		return carried{}, errors.New("messenger transport journal packet exceeds its bound")
	}
	record.PacketBytes, record.PacketSHA256, record.InFile = len(record.Packet), packetDigest(record.Packet), true
	encoded, err := encodeRecord(record, record.Packet)
	if err != nil {
		return carried{}, err
	}
	j.mu.Lock()
	defer j.mu.Unlock()
	name := recordName(record.Key)
	if existing, found, err := j.readHeader(name, record.Key); err != nil || found {
		if found {
			j.track(name, existing)
		}
		return existing, err
	}
	if err := j.admit(record, now); err != nil {
		return carried{}, err
	}
	created, err := writeExclusive(filepath.Join(j.root, name), encoded)
	if err != nil {
		if created {
			// The record is in place although its directory sync failed:
			// it counts, as a reopen would count it.
			j.track(name, record)
		}
		return carried{}, err
	}
	if !created {
		existing, found, err := j.readHeader(name, record.Key)
		if err != nil || !found {
			return carried{}, errors.New("messenger transport journal record vanished")
		}
		j.track(name, existing)
		return existing, nil
	}
	j.track(name, record)
	return record, nil
}

// admit applies the journal's bounds to a new record: the key count, the
// strangers' share and cap per stranger, and the byte budget, of which
// strangers' acknowledgements take at most an eighth.
func (j *journal) admit(record carried, now uint64) error {
	size := int64(record.PacketBytes)
	if len(j.index) >= maxTrackedDelivery || j.held+size > j.budget {
		return errJournalFull
	}
	if record.Class == classStrangerAck && (j.strangers >= maxStrangerAcks ||
		j.strangerHeld+size > j.budget/8 || j.liveStrangerAcks(record.Recipient, now) >= maxStrangerAcksPerPeer) {
		return errJournalFull
	}
	return nil
}

// dropPacket removes the journal's copy of a packet the lane holds, keeping
// the header; the lane's copy is then the only one.
func (j *journal) dropPacket(key string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	name := recordName(key)
	record, found, err := j.readHeader(name, key)
	if err != nil || !found || !record.InFile {
		return err
	}
	record.InFile = false
	encoded, err := encodeRecord(record, nil)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(j.root, name), encoded)
}

// update rewrites an existing record's header (its settled mark), keeping
// the packet the file still holds.
func (j *journal) update(record carried) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	name := recordName(record.Key)
	current, found, err := j.readHeader(name, record.Key)
	if err != nil || !found {
		return errors.Join(errors.New("messenger transport journal has no such record"), err)
	}
	var packet []byte
	if current.InFile {
		raw, err := readBounded(filepath.Join(j.root, name), int64(maxHeaderBytes+1+maxPacketBytes))
		if err != nil {
			return err
		}
		_, packet, _ = bytes.Cut(raw, []byte{'\n'})
	}
	current.Settled = record.Settled
	encoded, err := encodeRecord(current, packet)
	if err != nil {
		return err
	}
	return writePrivate(filepath.Join(j.root, name), encoded)
}

func (j *journal) remove(key string) error {
	j.mu.Lock()
	defer j.mu.Unlock()
	name := recordName(key)
	err := os.Remove(filepath.Join(j.root, name))
	if err != nil && !errors.Is(err, os.ErrNotExist) {
		return err
	}
	j.untrack(name)
	return nil
}

// list returns every record's header.
func (j *journal) list() ([]carried, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	return j.scan()
}

// scan reads every record's header and no packet; temporary files of an
// interrupted write are not records and are not counted.
func (j *journal) scan() ([]carried, error) {
	entries, err := os.ReadDir(j.root)
	if err != nil {
		return nil, err
	}
	records := make([]carried, 0, len(entries))
	for _, entry := range entries {
		name := entry.Name()
		if strings.HasPrefix(name, ".tmp-") {
			continue
		}
		if len(records) == maxTrackedDelivery {
			return nil, errors.New("messenger transport journal exceeds its bound")
		}
		record, found, err := j.readHeader(name, "")
		if err != nil || !found {
			// The path lets an operator find and remove the record.
			return nil, fmt.Errorf("messenger transport journal record %s is invalid: %w",
				filepath.Join(j.root, name), errors.Join(err, errors.New("unreadable or missing header")))
		}
		records = append(records, record)
	}
	return records, nil
}

// nextSequence returns a packet sequence above every one signed before, also
// across restarts: the clock in nanoseconds, or the last sequence plus one
// when the clock is behind it. It is persisted before it is used.
func (j *journal) nextSequence(nowNano uint64) (uint64, error) {
	j.mu.Lock()
	defer j.mu.Unlock()
	next, overflow := addUint64(j.lastSequence, 1)
	if overflow {
		return 0, errors.New("messenger transport packet sequences are exhausted")
	}
	next = max(next, nowNano)
	if err := writePrivate(j.sequencePath, []byte(strconv.FormatUint(next, 10))); err != nil {
		return 0, err
	}
	j.lastSequence = next
	return next, nil
}

func (j *journal) loadSequence() error {
	raw, err := readBounded(j.sequencePath, 32)
	if errors.Is(err, os.ErrNotExist) {
		return nil
	}
	if err != nil {
		return err
	}
	value, err := strconv.ParseUint(string(raw), 10, 64)
	if err != nil {
		return errors.New("messenger transport sequence file is invalid")
	}
	j.lastSequence = value
	return nil
}

func addUint64(a, b uint64) (uint64, bool) {
	sum := a + b
	return sum, sum < a
}

// keyLocks is a mutex per key, held only while the key is in use.
type keyLocks struct {
	mu    sync.Mutex
	locks map[string]*keyLock
}

type keyLock struct {
	mu    sync.Mutex
	users int
}

func (k *keyLocks) lock(key string) func() {
	k.mu.Lock()
	if k.locks == nil {
		k.locks = map[string]*keyLock{}
	}
	entry := k.locks[key]
	if entry == nil {
		entry = &keyLock{}
		k.locks[key] = entry
	}
	entry.users++
	k.mu.Unlock()
	entry.mu.Lock()
	return func() {
		entry.mu.Unlock()
		k.mu.Lock()
		if entry.users--; entry.users == 0 {
			delete(k.locks, key)
		}
		k.mu.Unlock()
	}
}

// writeExclusive creates path with data unless it exists: the synced
// temporary file is linked into place, which fails on an existing path.
func writeExclusive(path string, data []byte) (bool, error) {
	dir := filepath.Dir(path)
	temporary, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return false, err
	}
	name := temporary.Name()
	defer func() {
		if removeErr := os.Remove(name); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
			return
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return false, errors.Join(err, temporary.Close())
	}
	if _, err := temporary.Write(data); err != nil {
		return false, errors.Join(err, temporary.Close())
	}
	if err := temporary.Sync(); err != nil {
		return false, errors.Join(err, temporary.Close())
	}
	if err := temporary.Close(); err != nil {
		return false, err
	}
	if err := os.Link(name, path); err != nil {
		if errors.Is(err, os.ErrExist) {
			return false, nil
		}
		return false, err
	}
	directory, err := os.Open(dir)
	if err != nil {
		return true, err
	}
	return true, errors.Join(directory.Sync(), directory.Close())
}

// writePrivate replaces path with data, mode 0600, through a synced
// temporary file in the same directory.
func writePrivate(path string, data []byte) error {
	dir := filepath.Dir(path)
	temporary, err := os.CreateTemp(dir, ".tmp-")
	if err != nil {
		return err
	}
	name := temporary.Name()
	done := false
	defer func() {
		if !done {
			if removeErr := os.Remove(name); removeErr != nil && !errors.Is(removeErr, os.ErrNotExist) {
				return
			}
		}
	}()
	if err := temporary.Chmod(0o600); err != nil {
		return errors.Join(err, temporary.Close())
	}
	if _, err := temporary.Write(data); err != nil {
		return errors.Join(err, temporary.Close())
	}
	if err := temporary.Sync(); err != nil {
		return errors.Join(err, temporary.Close())
	}
	if err := temporary.Close(); err != nil {
		return err
	}
	if err := os.Rename(name, path); err != nil {
		return err
	}
	done = true
	directory, err := os.Open(dir)
	if err != nil {
		return err
	}
	return errors.Join(directory.Sync(), directory.Close())
}
