package main

import (
	"bufio"
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"crypto/sha256"
	"crypto/x509"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strings"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

const (
	delegationBytes = 167
	maxPollDuration = 2 * time.Hour
	// The relay records F at most about 140 s ahead of its clock.
	maxFloorWait = 300 * time.Second
)

// replayFloor decodes the relay's checked REPLAY record (domain-separated
// SHA-256 over the canonical payload) and returns its high-water mark, which
// the relay loads as floor F when it next opens the store.
func replayFloor(raw []byte) (uint64, error) {
	var wrapper struct {
		Payload json.RawMessage `json:"payload"`
		SHA256  string          `json:"sha256"`
	}
	if json.Unmarshal(raw, &wrapper) != nil || len(wrapper.Payload) == 0 {
		return 0, errors.New("replay record is not a checked V2 record")
	}
	sum := sha256.Sum256(append([]byte("tos.service.relay-record.v2\x00"), wrapper.Payload...))
	if wrapper.SHA256 != hex.EncodeToString(sum[:]) {
		return 0, errors.New("replay record checksum mismatch")
	}
	var mark struct {
		Version string `json:"version"`
		Mark    uint64 `json:"high_water_mark"`
	}
	if json.Unmarshal(wrapper.Payload, &mark) != nil || mark.Version != "tos.service.relay-replay.v2" || mark.Mark == 0 {
		return 0, errors.New("invalid replay mark")
	}
	return mark.Mark, nil
}

// probeEvent is one observed response. It never carries a credential, proof,
// nonce, seed or response body; only the relay's public refusal code.
type probeEvent struct {
	Unix   float64 `json:"unix"`
	Step   string  `json:"step"`
	Relay  string  `json:"relay"`
	Status int     `json:"status"`
	Code   string  `json:"code,omitempty"`
	Error  string  `json:"error,omitempty"`
	// IssuedAt is the publication's or floor proof's issued_at.
	IssuedAt uint64 `json:"issued_at,omitempty"`
	// Floor is the relay's loaded replay floor F (floor check only).
	Floor uint64 `json:"floor,omitempty"`
	// Envelopes are the envelope IDs a successful owner listing returned
	// (A8: which copies each relay holds); nil when the listing was refused.
	Envelopes []string `json:"envelopes,omitempty"`
}

// listedEnvelopes reads the envelope IDs of a V2 mailbox listing body.
func listedEnvelopes(body []byte) []string {
	var listing struct {
		Envelopes []struct {
			EnvelopeID string `json:"envelope_id"`
		} `json:"envelopes"`
	}
	if json.Unmarshal(body, &listing) != nil {
		return nil
	}
	ids := make([]string, 0, len(listing.Envelopes))
	for _, e := range listing.Envelopes {
		ids = append(ids, e.EnvelopeID)
	}
	return ids
}

type owner struct {
	agent      string
	credential []byte
	holder     ed25519.PrivateKey
	// The delegation and transport key re-issue the credential when its
	// span, capped at the delegation's max_credential_seconds, runs out.
	delegation []byte
	transport  ed25519.PrivateKey
	ops        agenttransport.Operation
	span       uint64
	until      uint64
}

// credentialBackdate is how far before issuance a credential's not_before
// lies; it counts toward the delegation's max_credential_seconds.
const credentialBackdate = 60

// issueOwner issues a credential for ops to a fresh in-memory holder key,
// valid for want seconds after now, or for as long as the delegation's
// max_credential_seconds allows (the backdate included); sign and signBody
// renew it before it runs out.
func issueOwner(delegation []byte, transport ed25519.PrivateKey, now time.Time, ops agenttransport.Operation, want uint64) (*owner, error) {
	d, err := agenttransport.DecodeDelegation(delegation)
	if err != nil {
		return nil, errors.New("cannot decode the delegation")
	}
	span := min(want+credentialBackdate, uint64(d.MaxCredentialSeconds))
	if span <= 2*credentialBackdate {
		return nil, errors.New("the delegation's max_credential_seconds is too short for a probe credential")
	}
	o := &owner{agent: d.AgentID(), delegation: bytes.Clone(delegation), transport: bytes.Clone(transport), ops: ops, span: span}
	if err := o.renew(now); err != nil {
		return nil, err
	}
	return o, nil
}

func (o *owner) renew(now time.Time) error {
	_, holder, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return err
	}
	before := uint64(now.Unix()) - credentialBackdate
	credential, err := agenttransport.IssueCredential(o.delegation, o.transport, holder.Public().(ed25519.PublicKey), []agenttransport.Caveat{
		agenttransport.NotBeforeCaveat(before), agenttransport.NotAfterCaveat(before + o.span), agenttransport.OperationsCaveat(o.ops)})
	if err != nil {
		return errors.New("cannot issue a credential from this delegation and seed")
	}
	o.credential, o.holder, o.until = credential, holder, before+o.span
	return nil
}

// current renews the credential when a proof dated at would fall within a
// minute of its not_after.
func (o *owner) current(at time.Time) error {
	if uint64(at.Unix())+credentialBackdate < o.until {
		return nil
	}
	return o.renew(at)
}

type probeConfig struct {
	check    string
	relays   []*url.URL
	agent    string
	pool     *x509.CertPool
	timeout  time.Duration
	interval time.Duration
	duration time.Duration
	owner    *owner
	other    *owner
	wait     func(prompt string) error
	now      func() time.Time
	sleep    func(time.Duration)
	floor    uint64
	emit     func(probeEvent) error
}

type relayList []string

func (r *relayList) String() string     { return strings.Join(*r, ",") }
func (r *relayList) Set(v string) error { *r = append(*r, v); return nil }

func probe(args []string, stdin io.Reader, stdout io.Writer) error {
	set := flag.NewFlagSet("probe", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	var relays relayList
	check := set.String("check", "", "closed, replay, replay-restart, floor or poll")
	replayRecord := set.String("replay-record", "", "floor: copy of the relay's REPLAY record taken while it was stopped, before this start")
	set.Var(&relays, "relay", "numeric loopback relay base URL; repeat for the second relay")
	caFile := set.String("ca-file", "", "PEM CA that issued the relay certificates")
	agent := set.String("agent", "", "mailbox Agent ID")
	delegation := set.String("delegation-file", "", "owner-private raw 167-byte delegation of -agent")
	seed := set.String("seed-file", "", "owner-private 32-byte transport seed matching -delegation-file")
	otherAgent := set.String("other-agent", "", "a second Agent ID (closed check: another Agent's credential)")
	otherDelegation := set.String("other-delegation-file", "", "owner-private delegation of -other-agent")
	otherSeed := set.String("other-seed-file", "", "owner-private seed of -other-agent")
	interval := set.Duration("interval", 10*time.Second, "poll interval")
	duration := set.Duration("duration", 15*time.Minute, "poll duration, at most 2h")
	timeout := set.Duration("timeout", 10*time.Second, "per-request timeout")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return errors.New("probe takes no positional arguments")
	}
	cfg := probeConfig{check: *check, agent: *agent, timeout: *timeout, interval: *interval, duration: *duration, now: time.Now, sleep: time.Sleep}
	if *replayRecord != "" {
		raw, err := readBounded(*replayRecord, 1024)
		if err != nil {
			return fmt.Errorf("replay record: %w", err)
		}
		if cfg.floor, err = replayFloor(raw); err != nil {
			return err
		}
	}
	for _, value := range relays {
		u, err := loopbackRelay(value)
		if err != nil {
			return err
		}
		cfg.relays = append(cfg.relays, u)
	}
	pool, err := loadCA(*caFile)
	if err != nil {
		return err
	}
	cfg.pool = pool
	if *delegation != "" || *seed != "" {
		if cfg.owner, err = loadOwner(*agent, *delegation, *seed, cfg.now()); err != nil {
			return err
		}
	}
	if *otherDelegation != "" || *otherSeed != "" {
		if cfg.other, err = loadOwner(*otherAgent, *otherDelegation, *otherSeed, cfg.now()); err != nil {
			return err
		}
	}
	reader := bufio.NewReader(io.LimitReader(stdin, 4096))
	cfg.wait = func(prompt string) error {
		if _, err := fmt.Fprintln(os.Stderr, prompt); err != nil {
			return err
		}
		_, err := reader.ReadString('\n')
		return err
	}
	encoder := json.NewEncoder(stdout)
	cfg.emit = func(e probeEvent) error { return encoder.Encode(e) }
	return runProbe(context.Background(), cfg)
}

// loadOwner reads the owner-private files and issues a short-lived owner
// credential to a fresh in-memory holder key. Nothing read here is printed.
func loadOwner(agent, delegationPath, seedPath string, now time.Time) (*owner, error) {
	if _, err := agentpacketseal.AgentDigest(agent); err != nil {
		return nil, errors.New("a credentialed probe needs a valid Agent ID")
	}
	delegation, err := readPrivate(delegationPath, delegationBytes)
	if err != nil {
		return nil, fmt.Errorf("delegation file: %w", err)
	}
	if len(delegation) != delegationBytes {
		return nil, errors.New("delegation file must hold the raw 167-byte delegation")
	}
	seed, err := readPrivate(seedPath, ed25519.SeedSize)
	if err != nil {
		return nil, fmt.Errorf("seed file: %w", err)
	}
	defer clear(seed)
	if len(seed) != ed25519.SeedSize {
		return nil, errors.New("seed file must hold exactly 32 bytes")
	}
	transport := ed25519.NewKeyFromSeed(seed)
	defer clear(transport)
	o, err := issueOwner(delegation, transport, now, agenttransport.OperationList|agenttransport.OperationFetch,
		uint64(maxPollDuration/time.Second)+600)
	if err != nil {
		return nil, fmt.Errorf("cannot issue an owner credential: %w", err)
	}
	o.agent = agent
	return o, nil
}

// readPrivate refuses anything but a small regular file only its owner can read.
func readPrivate(path string, limit int64) ([]byte, error) {
	info, err := os.Lstat(path)
	if err != nil {
		return nil, err
	}
	if !info.Mode().IsRegular() || info.Mode().Perm()&0o077 != 0 {
		return nil, errors.New("must be a regular file with mode 0600 or stricter")
	}
	return readBounded(path, limit)
}

type signedRequest struct {
	method, path      string
	credential, proof string
	body              []byte
}

func (o *owner) sign(relay *url.URL, path string, at time.Time) (signedRequest, error) {
	if err := o.current(at); err != nil {
		return signedRequest{}, err
	}
	c, err := agenttransport.DecodeCredential(o.credential)
	if err != nil {
		return signedRequest{}, err
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return signedRequest{}, err
	}
	proof, err := agenttransport.SignRequest(c, o.holder, agenttransport.ProofRequest{RelayURL: relay.String(), Method: http.MethodGet, Path: path}, uint64(at.Unix()), nonce)
	if err != nil {
		return signedRequest{}, err
	}
	return signedRequest{method: http.MethodGet, path: path, credential: agenttransport.EncodeCredentialHeader(o.credential), proof: proof.Header()}, nil
}

func listPath(agent string) string { return "/v2/mailboxes/" + agent + "/envelopes" }

func runProbe(ctx context.Context, cfg probeConfig) error {
	if len(cfg.relays) == 0 || len(cfg.relays) > 2 {
		return errors.New("one or two -relay URLs required")
	}
	if _, err := agentpacketseal.AgentDigest(cfg.agent); err != nil {
		return errors.New("-agent must be a valid Agent ID")
	}
	needsOwner := cfg.check != "closed"
	if needsOwner && cfg.owner == nil {
		return errors.New("this check needs -delegation-file and -seed-file")
	}
	client := tlsClient(cfg.pool, netip.MustParseAddr("127.0.0.1"), cfg.timeout)
	do := func(step string, relay *url.URL, req signedRequest) error {
		e := probeEvent{Step: step, Relay: relay.String()}
		status, code, body, err := exchangeBody(ctx, client, relay, req)
		e.Unix = float64(cfg.now().UnixMilli()) / 1000
		if err != nil {
			e.Error = "transport"
		} else {
			e.Status, e.Code = status, code
			if status == http.StatusOK && req.method == http.MethodGet {
				e.Envelopes = listedEnvelopes(body)
			}
		}
		return cfg.emit(e)
	}
	path := listPath(cfg.agent)
	switch cfg.check {
	case "closed":
		var id [32]byte
		if _, err := rand.Read(id[:]); err != nil {
			return err
		}
		for _, relay := range cfg.relays {
			if err := do("list-without-credential", relay, signedRequest{method: http.MethodGet, path: path}); err != nil {
				return err
			}
			if err := do("fetch-without-credential", relay, signedRequest{method: http.MethodGet, path: path + "/" + hex.EncodeToString(id[:])}); err != nil {
				return err
			}
			if cfg.other != nil {
				req, err := cfg.other.sign(relay, path, cfg.now())
				if err != nil {
					return err
				}
				if err := do("list-with-another-agents-credential", relay, req); err != nil {
					return err
				}
			}
		}
		return nil
	case "replay", "replay-restart":
		first := cfg.relays[0]
		req, err := cfg.owner.sign(first, path, cfg.now())
		if err != nil {
			return err
		}
		if err := do("fresh-proof", first, req); err != nil {
			return err
		}
		if err := do("same-proof-same-relay", first, req); err != nil {
			return err
		}
		if len(cfg.relays) == 2 {
			if err := do("same-proof-second-relay", cfg.relays[1], req); err != nil {
				return err
			}
		}
		if cfg.check == "replay-restart" {
			if err := cfg.wait("restart the first test relay now, then press Enter"); err != nil {
				return err
			}
			if err := do("same-proof-after-restart", first, req); err != nil {
				return err
			}
		}
		return nil
	case "floor":
		if len(cfg.relays) != 1 || cfg.floor == 0 {
			return errors.New("floor needs exactly one -relay and its -replay-record")
		}
		relay := cfg.relays[0]
		send := func(step string, at time.Time) error {
			req, err := cfg.owner.sign(relay, path, at)
			if err != nil {
				return err
			}
			e := probeEvent{Step: step, Relay: relay.String(), IssuedAt: uint64(at.Unix()), Floor: cfg.floor}
			status, code, err := exchange(ctx, client, relay, req)
			e.Unix = float64(cfg.now().UnixMilli()) / 1000
			if err != nil {
				e.Error = "transport"
			} else {
				e.Status, e.Code = status, code
			}
			return cfg.emit(e)
		}
		now := cfg.now()
		if uint64(now.Unix()) > cfg.floor {
			return errors.New("the floor has already passed; take the record and restart again, then run this at once")
		}
		// A proof dated at or before F, inside the proof window.
		if err := send("proof-at-or-below-floor", now); err != nil {
			return err
		}
		wait := time.Unix(int64(cfg.floor)+1, 0).Sub(cfg.now())
		if wait > maxFloorWait {
			return errors.New("floor is further ahead than the bounded wait")
		}
		if wait > 0 {
			cfg.sleep(wait + time.Second)
		}
		return send("fresh-proof-after-floor", cfg.now())
	case "poll":
		if cfg.interval < time.Second || cfg.duration <= 0 || cfg.duration > maxPollDuration {
			return errors.New("poll needs -interval of at least 1s and -duration up to 2h")
		}
		deadline := cfg.now().Add(cfg.duration)
		for {
			for _, relay := range cfg.relays {
				req, err := cfg.owner.sign(relay, path, cfg.now())
				if err != nil {
					return err
				}
				if err := do("owner-list", relay, req); err != nil {
					return err
				}
			}
			if !cfg.now().Add(cfg.interval).Before(deadline) {
				return nil
			}
			select {
			case <-ctx.Done():
				return ctx.Err()
			case <-time.After(cfg.interval):
			}
		}
	default:
		return errors.New("-check must be closed, replay, replay-restart, floor or poll")
	}
}

func exchange(ctx context.Context, client *http.Client, relay *url.URL, r signedRequest) (int, string, error) {
	status, code, _, err := exchangeBody(ctx, client, relay, r)
	return status, code, err
}

// exchangeBody is exchange that also returns the bounded response body.
func exchangeBody(ctx context.Context, client *http.Client, relay *url.URL, r signedRequest) (int, string, []byte, error) {
	timeout := client.Timeout
	if timeout <= 0 {
		timeout = 10 * time.Second
	}
	ctx, cancel := context.WithTimeout(ctx, timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, r.method, relay.String()+r.path, bytes.NewReader(r.body))
	if err != nil {
		return 0, "", nil, err
	}
	if r.method == http.MethodPut || r.method == http.MethodPost {
		req.Header.Set("Content-Type", agentpacketrelay.ContentTypeEnvelope)
		req.ContentLength = int64(len(r.body))
	}
	if r.credential != "" {
		req.Header.Set("TOS-Relay-Credential", r.credential)
		req.Header.Set("TOS-Relay-Proof", r.proof)
	}
	resp, err := client.Do(req)
	if err != nil {
		return 0, "", nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	body, err := io.ReadAll(io.LimitReader(resp.Body, 96<<10))
	if err != nil {
		return resp.StatusCode, "", nil, err
	}
	var refusal struct {
		Code string `json:"code"`
	}
	if resp.StatusCode >= 400 && json.Unmarshal(body, &refusal) == nil {
		return resp.StatusCode, publicCode(refusal.Code), body, nil
	}
	return resp.StatusCode, "", body, nil
}

// publicCode keeps only a short identifier-shaped refusal code.
func publicCode(code string) string {
	if len(code) == 0 || len(code) > 48 {
		return ""
	}
	for _, r := range code {
		if (r < 'a' || r > 'z') && r != '_' && (r < '0' || r > '9') {
			return ""
		}
	}
	return code
}
