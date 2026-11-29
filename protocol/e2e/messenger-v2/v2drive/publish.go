package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"math"
	"net/http"
	"net/netip"
	"net/url"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

// publishConfig drives the A16/A18 publications. The issued-at time is
// chosen by the operator (an offset from now, or the maximum value), which
// the production owner tooling deliberately never allows.
type publishConfig struct {
	kind          string
	relays        []*url.URL
	agent         string
	timeout       time.Duration
	issuedAt      uint64
	hintLifetime  uint64
	strangerCount uint16
	strangerBytes uint32
	delegation    []byte
	transport     ed25519.PrivateKey
	emit          func(probeEvent) error
	now           func() time.Time
}

func publish(args []string, stdout io.Writer) error {
	set := flag.NewFlagSet("publish", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	var relays relayList
	kind := set.String("kind", "", "policy (owner-credentialed mailbox policy) or hint (directory hint record)")
	set.Var(&relays, "relay", "numeric loopback relay base URL; repeat for the second relay")
	caFile := set.String("ca-file", "", "PEM CA that issued the relay certificates")
	agent := set.String("agent", "", "mailbox Agent ID")
	delegationPath := set.String("delegation-file", "", "owner-private raw 167-byte delegation")
	seedPath := set.String("seed-file", "", "owner-private 32-byte transport seed of that delegation")
	offset := set.Int64("issued-at-offset", 0, "issued_at relative to now, in seconds (A16 uses 300 and 301)")
	maximum := set.Bool("issued-at-max", false, "issued_at = the largest value the encoding allows (A16)")
	lifetime := set.Uint64("hint-lifetime", 3600, "hint lifetime in seconds after issued_at")
	count := set.Uint("stranger-count", 0, "policy: stranger envelope allowance")
	bytes := set.Uint("stranger-bytes", 0, "policy: stranger byte allowance")
	timeout := set.Duration("timeout", 10*time.Second, "per-request timeout")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return errors.New("publish takes no positional arguments")
	}
	if *count > math.MaxUint16 || *bytes > math.MaxUint32 {
		return errors.New("stranger allowance out of range")
	}
	if *maximum && *offset != 0 {
		return errors.New("choose -issued-at-offset or -issued-at-max, not both")
	}
	var urls []*url.URL
	for _, value := range relays {
		u, err := loopbackRelay(value)
		if err != nil {
			return err
		}
		urls = append(urls, u)
	}
	pool, err := loadCA(*caFile)
	if err != nil {
		return err
	}
	if _, err := agentpacketseal.AgentDigest(*agent); err != nil {
		return errors.New("-agent must be a valid Agent ID")
	}
	delegation, err := readPrivate(*delegationPath, delegationBytes)
	if err != nil || len(delegation) != delegationBytes {
		return errors.New("delegation file must be a 0600 raw 167-byte delegation")
	}
	seed, err := readPrivate(*seedPath, ed25519.SeedSize)
	if err != nil || len(seed) != ed25519.SeedSize {
		return errors.New("seed file must be a 0600 32-byte seed")
	}
	transport := ed25519.NewKeyFromSeed(seed)
	clear(seed)
	defer clear(transport)
	now := time.Now()
	issued, err := issuedAt(now, *offset, *maximum, *kind)
	if err != nil {
		return err
	}
	encoder := json.NewEncoder(stdout)
	client := tlsClient(pool, netip.MustParseAddr("127.0.0.1"), *timeout)
	cfg := publishConfig{kind: *kind, relays: urls, agent: *agent, timeout: *timeout, issuedAt: issued, hintLifetime: *lifetime,
		strangerCount: uint16(*count), strangerBytes: uint32(*bytes), delegation: delegation, transport: transport,
		emit: func(e probeEvent) error { return encoder.Encode(e) }, now: time.Now}
	return runPublish(context.Background(), cfg, client)
}

// issuedAt maps the operator's choice to the encoded time. A hint stores
// issued_at and expires_at, so its maximum leaves room for one second of
// lifetime; a policy stores issued_at alone.
func issuedAt(now time.Time, offset int64, maximum bool, kind string) (uint64, error) {
	if maximum {
		if kind == "hint" {
			return math.MaxUint64 - 1, nil
		}
		return math.MaxUint64, nil
	}
	if offset < -86400 || offset > 86400 {
		return 0, errors.New("-issued-at-offset must stay within one day")
	}
	return uint64(now.Unix() + offset), nil
}

func runPublish(ctx context.Context, cfg publishConfig, client *http.Client) error {
	if len(cfg.relays) == 0 || len(cfg.relays) > 2 {
		return errors.New("one or two -relay URLs required")
	}
	d, err := agenttransport.DecodeDelegation(cfg.delegation)
	if err != nil {
		return errors.New("invalid delegation")
	}
	if d.AgentID() != cfg.agent {
		return errors.New("the delegation belongs to another Agent")
	}
	for _, relay := range cfg.relays {
		var req signedRequest
		var body []byte
		switch cfg.kind {
		case "policy":
			body = agentpacketrelay.MailboxPolicy{IssuedAt: cfg.issuedAt, StrangerCount: cfg.strangerCount, StrangerBytes: cfg.strangerBytes}.Encode()
			o, err := ownerWith(cfg.delegation, cfg.transport, cfg.now(), agenttransport.OperationPublish)
			if err != nil {
				return err
			}
			path := "/v2/mailboxes/" + cfg.agent + "/policy"
			if req, err = o.signBody(relay, http.MethodPut, path, body, cfg.now()); err != nil {
				return err
			}
		case "hint":
			expires := cfg.issuedAt + cfg.hintLifetime
			if expires < cfg.issuedAt {
				expires = math.MaxUint64
			}
			urls := make([]string, 0, len(cfg.relays))
			for _, u := range cfg.relays {
				urls = append(urls, u.String())
			}
			h, err := agenttransport.SignHint(agenttransport.Hint{Delegation: d, IssuedAt: cfg.issuedAt, ExpiresAt: expires, Relays: urls}, cfg.transport)
			if err != nil {
				return fmt.Errorf("cannot sign hint: %w", err)
			}
			if body, err = (agenttransport.HintRecord{Hint: h}).Encode(); err != nil {
				return fmt.Errorf("cannot encode hint record: %w", err)
			}
			req = signedRequest{method: http.MethodPut, path: "/v2/hints/" + cfg.agent}
		default:
			return errors.New("-kind must be policy or hint")
		}
		req.body = body
		e := probeEvent{Step: "publish-" + cfg.kind, Relay: relay.String()}
		status, code, err := exchange(ctx, client, relay, req)
		e.Unix = float64(cfg.now().UnixMilli()) / 1000
		if err != nil {
			e.Error = "transport"
		} else {
			e.Status, e.Code = status, code
		}
		e.IssuedAt = cfg.issuedAt
		if err := cfg.emit(e); err != nil {
			return err
		}
	}
	return nil
}

// ownerWith issues a short-lived credential with the given operations to a
// fresh in-memory holder key.
func ownerWith(delegation []byte, transport ed25519.PrivateKey, now time.Time, ops agenttransport.Operation) (*owner, error) {
	_, holder, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		return nil, err
	}
	start := uint64(now.Unix())
	credential, err := agenttransport.IssueCredential(delegation, transport, holder.Public().(ed25519.PublicKey), []agenttransport.Caveat{
		agenttransport.NotBeforeCaveat(start - 60), agenttransport.NotAfterCaveat(start + 900), agenttransport.OperationsCaveat(ops)})
	if err != nil {
		return nil, errors.New("cannot issue a credential from this delegation and seed")
	}
	d, err := agenttransport.DecodeDelegation(delegation)
	if err != nil {
		return nil, err
	}
	return &owner{agent: d.AgentID(), credential: credential, holder: holder}, nil
}

func (o *owner) signBody(relay *url.URL, method, path string, body []byte, at time.Time) (signedRequest, error) {
	c, err := agenttransport.DecodeCredential(o.credential)
	if err != nil {
		return signedRequest{}, err
	}
	var nonce [32]byte
	if _, err := rand.Read(nonce[:]); err != nil {
		return signedRequest{}, err
	}
	proof, err := agenttransport.SignRequest(c, o.holder, agenttransport.ProofRequest{RelayURL: relay.String(), Method: method, Path: path, Body: body}, uint64(at.Unix()), nonce)
	if err != nil {
		return signedRequest{}, err
	}
	return signedRequest{method: method, path: path, credential: agenttransport.EncodeCredentialHeader(o.credential), proof: proof.Header()}, nil
}
