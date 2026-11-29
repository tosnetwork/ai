package agentpacketrelay

import (
	"context"
	"crypto/rand"
	"fmt"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"sync"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// TestV2StoreLockLoad measures the single store gate on a real disk. It runs
// only when RELAY_V2_LOAD_DIR names an absolute owner-private directory on
// the disk to measure, so CI never runs it:
//
//	RELAY_V2_LOAD_DIR=/path/on/nvme GOWORK=off go test -run '^TestV2StoreLockLoad$' -v -timeout 30m ./protocol/pkg/agentpacketrelay
//
// Every mailbox has its own goroutine that deposits (with fsync), lists,
// fetches and acknowledges (with fsync) its own envelopes; separate readers
// list other mailboxes and read a hint. Only store calls are timed: sealing,
// credentials and HTTP happen outside the gate in the relay too. List is an
// in-memory read, so its latency under load is the time spent waiting for the
// gate behind other mailboxes' fsyncs and large reads.
func TestV2StoreLockLoad(t *testing.T) {
	root := os.Getenv("RELAY_V2_LOAD_DIR")
	if root == "" {
		t.Skip("set RELAY_V2_LOAD_DIR to run the store lock load test")
	}
	small := 4 << 10
	large := agentpacketseal.MaxPacketJSONBytes - len(testPacket(0))
	for _, sc := range []v2LoadScenario{
		{name: "isolated-4KiB", mailboxes: 1, readers: 0, size: small, duration: 10 * time.Second},
		{name: "isolated-256KiB", mailboxes: 1, readers: 0, size: large, duration: 10 * time.Second},
		{name: "phase1-4KiB", mailboxes: 8, readers: 4, size: small, duration: 60 * time.Second, interval: 8 * time.Second},
		{name: "phase1-256KiB", mailboxes: 8, readers: 4, size: large, duration: 60 * time.Second, interval: 8 * time.Second},
		{name: "saturated-4KiB", mailboxes: 16, readers: 4, size: small, duration: 20 * time.Second},
		{name: "saturated-256KiB", mailboxes: 16, readers: 4, size: large, duration: 20 * time.Second},
	} {
		t.Run(sc.name, func(t *testing.T) { v2RunLoad(t, root, sc) })
	}
}

type v2LoadScenario struct {
	name               string
	mailboxes, readers int
	size               int
	duration           time.Duration
	// interval is each mailbox's time between messages; zero runs flat out.
	interval time.Duration
}
type v2LoadSamples struct {
	mu  sync.Mutex
	ops map[string][]time.Duration
}

func (l *v2LoadSamples) add(op string, d time.Duration) {
	l.mu.Lock()
	l.ops[op] = append(l.ops[op], d)
	l.mu.Unlock()
}

func v2RunLoad(t *testing.T, root string, sc v2LoadScenario) {
	dir, err := os.MkdirTemp(root, "v2-load-")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() {
		if err := os.RemoveAll(dir); err != nil {
			t.Error(err)
		}
	})
	if err = os.Chmod(dir, 0o700); err != nil {
		t.Fatal(err)
	}
	s := v2Open(t, filepath.Join(dir, "v2"), DefaultV2Limits(1<<20, 1<<40), testStart)
	defer v2Close(t, s)
	now := uint64(testStart.Unix())
	hintAgent := v2LoadHint(t, s)

	type box struct {
		r       recipient
		agent   agentDigest
		checked agenttransport.CheckedRequest
	}
	boxes := make([]box, sc.mailboxes)
	for i := range boxes {
		r := newRecipient(t)
		wire, holder := v2Credential(t, r)
		agent, _ := parseAgentText(r.agentID)
		boxes[i] = box{r, agent, v2Checked(t, wire, holder, r.agentID, now, byte(i))}
	}
	samples := &v2LoadSamples{ops: map[string][]time.Duration{}}
	ctx, cancel := context.WithTimeout(t.Context(), sc.duration)
	defer cancel()
	var wg sync.WaitGroup
	errs := make(chan error, sc.mailboxes+sc.readers)
	packet := testPacket(sc.size)
	for i, b := range boxes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			var tick <-chan time.Time
			if sc.interval > 0 {
				// Stagger mailboxes so the phase-1 rate is spread over the interval.
				timer := time.NewTimer(sc.interval * time.Duration(i) / time.Duration(sc.mailboxes))
				defer timer.Stop()
				select {
				case <-ctx.Done():
					return
				case <-timer.C:
				}
				ticker := time.NewTicker(sc.interval)
				defer ticker.Stop()
				tick = ticker.C
			}
			for n := 0; ctx.Err() == nil; n++ {
				if tick != nil && n > 0 {
					select {
					case <-ctx.Done():
						return
					case <-tick:
					}
				}
				if err := v2LoadCycle(s, samples, b.r, b.agent, b.checked, packet, now, i); err != nil {
					errs <- err
					return
				}
			}
		}()
	}
	for i := range sc.readers {
		wg.Add(1)
		go func() {
			defer wg.Done()
			for n := 0; ctx.Err() == nil; n++ {
				target := boxes[(i+n)%len(boxes)].agent
				start := time.Now()
				if _, err := s.list(context.Background(), target, now); err != nil {
					errs <- err
					return
				}
				samples.add("list (other mailbox)", time.Since(start))
				start = time.Now()
				if records, err := s.hintSnapshot(context.Background(), hintAgent, nil); err != nil || len(records) != 1 {
					errs <- fmt.Errorf("hint read: %d, %v", len(records), err)
					return
				}
				samples.add("hint read", time.Since(start))
				// Readers poll; a relay serves long polls from the same index.
				if sc.interval > 0 {
					time.Sleep(250 * time.Millisecond)
				}
			}
		}()
	}
	wg.Wait()
	close(errs)
	for err := range errs {
		t.Fatal(err)
	}
	v2LoadReport(t, sc, samples)
}

// v2LoadCycle is one message's life at the relay: deposit, the recipient's
// list and fetch, then its acknowledgement.
func v2LoadCycle(s *V2Store, samples *v2LoadSamples, r recipient, agent agentDigest, checked agenttransport.CheckedRequest, packet []byte, now uint64, client int) error {
	var secret [32]byte
	if _, err := rand.Read(secret[:]); err != nil {
		return err
	}
	envelope, err := agentpacketseal.Seal(r.public, secret, packet, now+3600)
	if err != nil {
		return err
	}
	header, err := agentpacketseal.ParseEnvelope(envelope)
	if err != nil {
		return err
	}
	ctx := context.Background()
	start := time.Now()
	status, err := s.deposit(ctx, depositInput{header, envelope, v2Loopback(client + 1), now, now + 3600}, &checked, v2Usage{})
	if err != nil || status != depositCreated {
		return fmt.Errorf("deposit: %v, %v", status, err)
	}
	samples.add("deposit (fsync)", time.Since(start))
	start = time.Now()
	entries, err := s.list(ctx, agent, now)
	if err != nil || len(entries) != 1 {
		return fmt.Errorf("list: %d, %v", len(entries), err)
	}
	samples.add("list (own mailbox)", time.Since(start))
	start = time.Now()
	body, err := s.get(ctx, agent, header.EnvelopeID, now)
	if err != nil || len(body) != len(envelope) {
		return fmt.Errorf("fetch: %v", err)
	}
	samples.add("fetch", time.Since(start))
	start = time.Now()
	acked, err := s.ack(ctx, agent, header.EnvelopeID, now)
	if err != nil || acked != ackDeleted {
		return fmt.Errorf("ack: %v, %v", acked, err)
	}
	samples.add("ack (fsync)", time.Since(start))
	return nil
}

// v2LoadHint stores one real hint record so hint reads hit the disk.
func v2LoadHint(t *testing.T, s *V2Store) string {
	f := newV2HTTP(t)
	raw, _ := directoryHint(t, f, 0)
	agent := f.r.agentID
	meta, err := hintMetadata(agent, raw)
	if err != nil {
		t.Fatal(err)
	}
	encoded, err := encodeV2(v2HintRecord{"tos.service.relay-hint.v2", agent, raw})
	if err != nil {
		t.Fatal(err)
	}
	s.mu.Lock()
	defer s.mu.Unlock()
	if err = s.writeLocked(hintName(agent, meta.Digest), encoded); err != nil {
		t.Fatal(err)
	}
	s.hints[agent] = map[[32]byte]v2HintMeta{meta.Digest: meta}
	return agent
}

func v2LoadReport(t *testing.T, sc v2LoadScenario, samples *v2LoadSamples) {
	names := make([]string, 0, len(samples.ops))
	for name := range samples.ops {
		names = append(names, name)
	}
	sort.Strings(names)
	var out strings.Builder
	fmt.Fprintf(&out, "%s: %d mailboxes, %d readers, packet %d B, %s", sc.name, sc.mailboxes, sc.readers, sc.size, sc.duration)
	if sc.interval > 0 {
		fmt.Fprintf(&out, ", one message per mailbox every %s", sc.interval)
	}
	fmt.Fprintf(&out, "\n%-22s %8s %9s %9s %9s %9s\n", "operation", "count", "ops/s", "p50", "p99", "max")
	for _, name := range names {
		d := samples.ops[name]
		sort.Slice(d, func(i, j int) bool { return d[i] < d[j] })
		p := func(q float64) time.Duration { return d[min(len(d)-1, int(float64(len(d))*q))] }
		fmt.Fprintf(&out, "%-22s %8d %9.1f %9s %9s %9s\n", name, len(d), float64(len(d))/sc.duration.Seconds(), p(0.50).Round(time.Microsecond), p(0.99).Round(time.Microsecond), d[len(d)-1].Round(time.Microsecond))
	}
	t.Log("\n" + out.String())
}
