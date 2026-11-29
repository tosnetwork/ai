package agentcarrier

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"io"
	"sync"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/adnlpath"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

const (
	DirectProbeTimeout  = 5 * time.Second
	DirectKeepalive     = 15 * time.Second
	DirectIdle          = 600 * time.Second
	DirectRefresh       = 300 * time.Second
	DirectProbeInterval = 10 * time.Minute
	MaxDirectSessions   = 64
	MaxDirectPeers      = 4096
	MaxDirectProbes     = 16
)

type DirectState string

const (
	DirectRelay    DirectState = "RELAY"
	DirectProbing  DirectState = "PROBING"
	DirectActive   DirectState = "DIRECT"
	DirectCooldown DirectState = "COOLDOWN"
)

// DirectClock drives all application deadlines, including cancellation of
// blocking transport and finalized reads. After must return a buffered timer.
type DirectClock interface {
	Now() time.Time
	After(time.Duration) <-chan time.Time
}
type directSystemClock struct{}

func (directSystemClock) Now() time.Time                         { return time.Now() }
func (directSystemClock) After(d time.Duration) <-chan time.Time { return time.After(d) }

type DirectSigner interface {
	SignDirectHello(context.Context, agenttransport.Hello) (agenttransport.Hello, error)
	SignDirectReceipt(context.Context, agenttransport.Receipt) (agenttransport.Receipt, error)
}

type DirectConfig struct {
	Enabled    bool
	AgentID    string
	Delegation []byte
	Verifier   *agenttransport.Verifier
	Driver     adnlpath.Driver
	Signer     DirectSigner
	// This is a nonblocking, local business-policy lookup, not chain authority.
	AdmittedContact func(string) bool
	ReceiveEnvelope func(context.Context, string, []byte) (agenttransport.ReceiptOutcome, error)
	HintPolicy      agenttransport.HintPolicy
	Clock           DirectClock
	Entropy         io.Reader
}
type DirectOptions struct {
	Driver          adnlpath.Driver
	Signer          DirectSigner
	AdmittedContact func(string) bool
	Clock           DirectClock
	Entropy         io.Reader
}

type directPeer struct {
	state                             DirectState
	serial                            uint64
	channel                           adnlpath.Channel
	binding                           adnlpath.Binding
	initiator                         adnlpath.Key
	entry                             agenttransport.DirectEntry
	hint                              [32]byte
	revoked                           [32]byte
	delegation                        []byte
	until                             uint64
	fresh                             time.Time
	lastData, lastPing, verified      time.Time
	cooldown                          time.Time
	failures, misses, deliverFailures uint8
	reset                             bool
	cancel                            context.CancelFunc
	probeUntil                        time.Time
	answerPending                     bool
	answerHash                        [32]byte
	busy                              bool
	requests                          []time.Time
	inFlight                          int
}
type DirectSnapshot struct {
	State         DirectState
	CooldownUntil time.Time
	Failures      uint8
}
type Direct struct {
	c        DirectConfig
	info     adnlpath.Info
	own      agenttransport.Delegation
	ownFresh time.Time
	mu       sync.Mutex
	entropy  sync.Mutex
	peers    map[string]*directPeer
	probes   map[string]time.Time
	global   []time.Time
	closed   bool
	inFlight int
	handlers int
	life     context.Context
	cancel   context.CancelFunc
	wake     chan struct{}
	wg       sync.WaitGroup
}

func NewDirect(ctx context.Context, c DirectConfig) (*Direct, error) { return newDirect(ctx, c, true) }
func newDirect(ctx context.Context, c DirectConfig, run bool) (*Direct, error) {
	if c.Clock == nil {
		c.Clock = directSystemClock{}
	}
	if c.Entropy == nil {
		c.Entropy = rand.Reader
	}
	life, cancel := context.WithCancel(context.Background())
	d := &Direct{c: c, peers: map[string]*directPeer{}, probes: map[string]time.Time{}, life: life, cancel: cancel, wake: make(chan struct{}, 1)}
	if !c.Enabled {
		return d, nil
	}
	if c.Driver == nil || c.Verifier == nil || c.Signer == nil || c.AdmittedContact == nil || c.ReceiveEnvelope == nil {
		cancel()
		return nil, ErrConfig
	}
	budget, stop := d.budget(ctx, DirectProbeTimeout)
	deadline := c.Clock.Now().Add(DirectProbeTimeout)
	defer stop()
	own, fresh, err := c.Verifier.VerifyDelegationUntil(budget, c.Delegation, agenttransport.Direct)
	if err != nil || own.AgentID() != c.AgentID {
		cancel()
		return nil, ErrConfig
	}
	info, err := c.Driver.Info(budget)
	if err != nil || info.Local == (adnlpath.Key{}) || budget.Err() != nil || !c.Clock.Now().Before(fresh) || !c.Clock.Now().Before(deadline) {
		cancel()
		return nil, ErrUnavailable
	}
	if !directSidecarPolicy(info, c.Verifier.NetworkIdentity(), c.HintPolicy) {
		cancel()
		return nil, ErrConfig
	}
	d.own, d.ownFresh, d.info = own, fresh, info
	d.c.Delegation = bytes.Clone(c.Delegation)
	if run {
		d.wg.Add(2)
		go d.runMaintenance()
		go d.runReceiver()
	}
	return d, nil
}

func directSidecarPolicy(info adnlpath.Info, network [3]string, policy agenttransport.HintPolicy) bool {
	if info.Port == 0 {
		return false
	}
	if info.AddressPolicy == "public" {
		return true
	}
	return info.AddressPolicy == "test" && policy.AllowPrivateIPv4 && agenttransport.ValidateApprovedTestNetwork(&nativev1.NetworkDomain{NetworkId: network[0], GenesisRootHash: network[1], GenesisFileHash: network[2]}) == nil
}
func (d *Direct) budget(parent context.Context, duration time.Duration) (context.Context, context.CancelFunc) {
	ctx, cancel := context.WithCancel(parent)
	timer := d.c.Clock.After(duration)
	go func() {
		select {
		case <-timer:
			cancel()
		case <-ctx.Done():
		case <-d.life.Done():
			cancel()
		}
	}()
	return ctx, cancel
}
func (d *Direct) signal() {
	select {
	case d.wake <- struct{}{}:
	default:
	}
}
func (d *Direct) nonce() ([32]byte, error) {
	d.entropy.Lock()
	defer d.entropy.Unlock()
	var n [32]byte
	if _, err := io.ReadFull(d.c.Entropy, n[:]); err != nil || n == ([32]byte{}) {
		return n, ErrUnavailable
	}
	return n, nil
}
func (d *Direct) Snapshot(peer string) DirectSnapshot {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.peers[peer]
	if p == nil {
		return DirectSnapshot{State: DirectRelay}
	}
	return DirectSnapshot{p.state, p.cooldown, p.failures}
}
func (d *Direct) activeCount() int {
	n := 0
	for _, p := range d.peers {
		if p.state == DirectActive || p.state == DirectProbing {
			n++
		}
	}
	return n
}
func (d *Direct) closeChannel(channel adnlpath.Channel) error {
	if channel == (adnlpath.Channel{}) {
		return nil
	}
	ctx, cancel := d.budget(context.Background(), DirectProbeTimeout)
	defer cancel()
	return d.c.Driver.CloseChannel(ctx, channel)
}

// Cleanup cannot extend a delivery's fallback budget. Logical invalidation is
// synchronous; bounded sidecar cleanup runs independently of the relay send.
func (d *Direct) retireChannel(channel adnlpath.Channel) {
	if channel == (adnlpath.Channel{}) {
		return
	}
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return
	}
	d.wg.Add(1)
	d.mu.Unlock()
	go func() {
		defer d.wg.Done()
		if err := d.closeChannel(channel); err != nil {
			d.signal()
		}
	}()
}
func (d *Direct) Close() error {
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return nil
	}
	d.closed = true
	d.cancel()
	for _, p := range d.peers {
		if p.cancel != nil {
			p.cancel()
		}
	}
	d.mu.Unlock()
	var err error
	if d.c.Enabled {
		err = d.c.Driver.Close()
	}
	d.wg.Wait()
	return err
}
func (d *Direct) localValid(p *directPeer, peer string, now time.Time) bool {
	return !d.closed && d.c.Enabled && d.info.IPv4Egress && d.c.AdmittedContact(peer) &&
		now.Unix() > 0 && uint64(now.Unix()) < d.own.NotAfter && now.Before(d.ownFresh) &&
		uint64(now.Unix()) < p.until && now.Before(p.fresh)
}

func (d *Direct) receivable(peer string) bool {
	d.mu.Lock()
	defer d.mu.Unlock()
	p := d.peers[peer]
	return p != nil && p.state == DirectActive && d.localValid(p, peer, d.c.Clock.Now())
}
func (d *Direct) failLocked(p *directPeer, cooldown bool) adnlpath.Channel {
	ch := p.channel
	p.channel = adnlpath.Channel{}
	p.serial++
	if p.cancel != nil {
		p.cancel()
		p.cancel = nil
	}
	p.busy = false
	p.answerPending = false
	p.answerHash = [32]byte{}
	if cooldown {
		if p.failures < 6 {
			p.failures++
		}
		hours := min(uint64(24), uint64(1)<<uint(p.failures-1))
		p.cooldown = d.c.Clock.Now().Add(time.Duration(hours) * time.Hour)
		p.state = DirectCooldown
	} else {
		p.state = DirectRelay
	}
	return ch
}

// ContactChanged is called synchronously by the owner of lane admission.
// The local state is invalidated before a potentially blocking channel close.
func (d *Direct) ContactChanged(peer string) error {
	if !d.c.Enabled {
		return nil
	}
	d.mu.Lock()
	p := d.peers[peer]
	if p == nil || d.c.AdmittedContact(peer) {
		d.mu.Unlock()
		return nil
	}
	ch := d.failLocked(p, false)
	d.mu.Unlock()
	d.signal()
	return d.closeChannel(ch)
}

// Consider starts a bounded probe in the background. The envelope due now
// continues on relays; no caller waits for this upgrade.
func (d *Direct) Consider(peer string, raw []byte, due bool) bool {
	if !d.c.Enabled || !due || !d.info.IPv4Egress || !d.c.AdmittedContact(peer) {
		return false
	}
	h, err := agenttransport.DecodeHintRecord(raw)
	if err != nil || h.Hint.Delegation.AgentID() != peer || h.Hint.Delegation.Purposes&agenttransport.Direct == 0 || len(h.Hint.Direct) == 0 {
		return false
	}
	entry := h.Hint.Direct[0]
	if entry.Kind != 1 || (entry.InboundClass != 1 && entry.InboundClass != 2) || entry.ADNLID == [32]byte(d.info.Local) {
		return false
	}
	digest := sha256.Sum256(raw)
	now := d.c.Clock.Now()
	d.mu.Lock()
	if d.closed {
		d.mu.Unlock()
		return false
	}
	p := d.peers[peer]
	if p == nil {
		if len(d.peers) >= MaxDirectPeers {
			d.mu.Unlock()
			return false
		}
		p = &directPeer{state: DirectRelay}
		d.peers[peer] = p
	}
	if p.entry != (agenttransport.DirectEntry{}) && p.entry != entry {
		p.cooldown = time.Time{}
		p.failures = 0
	}
	if p.state == DirectActive || p.state == DirectProbing || p.revoked == digest || now.Before(p.cooldown) {
		d.mu.Unlock()
		return false
	}
	for k, last := range d.probes {
		if !now.Before(last) && now.Sub(last) >= DirectProbeInterval {
			delete(d.probes, k)
		}
	}
	if _, ok := d.probes[peer]; ok || len(d.probes) >= MaxDirectPeers {
		d.mu.Unlock()
		return false
	}
	kept := d.global[:0]
	for _, at := range d.global {
		if now.Before(at) || now.Sub(at) < time.Minute {
			kept = append(kept, at)
		}
	}
	d.global = kept
	if len(d.global) >= MaxDirectProbes || d.activeCount() >= MaxDirectSessions {
		d.mu.Unlock()
		return false
	}
	d.probes[peer] = now
	d.global = append(d.global, now)
	p.entry, p.hint, p.state = entry, digest, DirectProbing
	p.probeUntil = now.Add(DirectProbeTimeout)
	p.serial++
	token := p.serial
	ctx, cancel := d.budget(d.life, DirectProbeTimeout)
	p.cancel = cancel
	d.wg.Add(1)
	d.mu.Unlock()
	go func() { defer d.wg.Done(); defer cancel(); d.probe(ctx, peer, bytes.Clone(raw), entry, token) }()
	d.signal()
	return true
}

func (d *Direct) runMaintenance() {
	defer d.wg.Done()
	for {
		delay := DirectKeepalive
		d.mu.Lock()
		now := d.c.Clock.Now()
		for _, p := range d.peers {
			if p.state == DirectActive {
				for _, at := range []time.Time{p.lastPing.Add(DirectKeepalive), p.verified.Add(DirectRefresh), p.lastData.Add(DirectIdle)} {
					delay = min(delay, max(time.Millisecond, at.Sub(now)))
				}
			} else if p.state == DirectCooldown {
				delay = min(delay, max(time.Millisecond, p.cooldown.Sub(now)))
			}
		}
		d.mu.Unlock()
		select {
		case <-d.life.Done():
			return
		case <-d.wake:
			continue
		case <-d.c.Clock.After(delay):
		}
		if err := d.Tick(d.life); err != nil && d.life.Err() != nil {
			return
		}
	}
}
func (d *Direct) runReceiver() {
	defer d.wg.Done()
	for {
		in, err := d.c.Driver.Receive(d.life)
		if err != nil {
			d.mu.Lock()
			for _, p := range d.peers {
				if p.state == DirectActive || p.state == DirectProbing {
					d.failLocked(p, false)
				}
			}
			d.mu.Unlock()
			return
		}
		d.mu.Lock()
		if d.closed {
			d.mu.Unlock()
			return
		}
		if d.handlers >= 16 {
			d.mu.Unlock()
			ctx, cancel := d.budget(d.life, DirectProbeTimeout)
			if err := d.c.Driver.Discard(ctx, in.ID); err != nil {
				d.signal()
			}
			cancel()
			continue
		}
		d.handlers++
		d.wg.Add(1)
		d.mu.Unlock()
		go func() {
			defer d.wg.Done()
			defer func() { d.mu.Lock(); d.handlers--; d.mu.Unlock() }()
			d.handle(d.life, in)
		}()
	}
}

func directBinding(local adnlpath.Key, peer [32]byte, b adnlpath.Binding) bool {
	return b.Local == local && b.Peer == adnlpath.Key(peer)
}
func directBudget(size int) time.Duration {
	return 5*time.Second + time.Duration(size)*time.Second/32768
}
