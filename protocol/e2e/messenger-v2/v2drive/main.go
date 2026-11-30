// Command v2drive is an attended evidence driver for the local Messenger V2
// relays. It never reads a credential, seed or proof: stranger deposits are
// unauthenticated by design, and every other subcommand is pure computation.
//
//	v2drive locate   -code-boc FILE -code-hash H -network-id ID -genesis-root HEX -genesis-file HEX -agent ID
//	v2drive cellhash < BOC_BASE64
//	v2drive flood    -mode mailbox|global|tombstone -relay URL -ca-file PEM [-agent ID] ...
//	v2drive probe    -check closed|replay|replay-restart|poll -relay URL [-relay URL] -ca-file PEM -agent ID ...
//	v2drive publish  -kind policy|hint -relay URL [-relay URL] -ca-file PEM -agent ID -delegation-file F -seed-file F [-issued-at-offset N | -issued-at-max]
//
// flood and probe only run when invoked explicitly against numeric loopback
// relay URLs. They print JSON summaries of response codes; no acknowledgement
// secret, envelope, credential, proof, seed or plaintext is printed. probe
// reads the owner's delegation and seed from owner-private files (never from
// arguments) and keeps the issued credential and proofs in memory only.
package main

import (
	"bytes"
	"context"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"encoding/base64"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net"
	"net/http"
	"net/netip"
	"net/url"
	"os"
	"strconv"
	"strings"
	"time"

	"github.com/tosnetwork/tosutils-go/tvm/cell"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
)

const (
	maxBOCBytes     = 1 << 20
	maxCABytes      = 1 << 20
	maxResponseRead = 64 << 10
	// Hard caps keep an attended run bounded even with a mistyped count.
	maxMailboxSources = 64
	maxGlobalAgents   = 10_000
	maxTombstones     = 4096
)

func main() {
	if err := run(os.Args[1:], os.Stdin, os.Stdout); err != nil {
		_, _ = fmt.Fprintln(os.Stderr, "v2drive:", err)
		os.Exit(1)
	}
}

func run(args []string, stdin io.Reader, stdout io.Writer) error {
	if len(args) == 0 {
		return errors.New("subcommand required: locate, cellhash, flood, probe, publish, action or submit")
	}
	switch args[0] {
	case "action":
		return action(args[1:], stdout)
	case "submit":
		return submit(args[1:], stdout)
	case "locate":
		return locate(args[1:], stdout)
	case "cellhash":
		return cellHash(stdin, stdout)
	case "flood":
		return flood(args[1:], stdout)
	case "probe":
		return probe(args[1:], stdin, stdout)
	case "publish":
		return publish(args[1:], stdout)
	default:
		return fmt.Errorf("unknown subcommand %q", args[0])
	}
}

func locate(args []string, stdout io.Writer) error {
	set := flag.NewFlagSet("locate", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	bocPath := set.String("code-boc", "", "registry code BOC (base64 text file)")
	codeHash := set.String("code-hash", "", "pinned code hash, tvm-cell-sha256:<hex>")
	networkID := set.String("network-id", "", "network id, e.g. tos:global-id:3")
	root := set.String("genesis-root", "", "bare hex zero-state root hash")
	file := set.String("genesis-file", "", "bare hex zero-state file hash")
	agent := set.String("agent", "", "Agent ID")
	workchain := set.Int("workchain", 0, "registry workchain")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 || *bocPath == "" || *codeHash == "" || *networkID == "" || *agent == "" {
		return errors.New("locate requires -code-boc, -code-hash, -network-id, -genesis-root, -genesis-file and -agent")
	}
	for _, h := range []string{*root, *file} {
		if raw, err := hex.DecodeString(h); err != nil || len(raw) != 32 || hex.EncodeToString(raw) != h {
			return errors.New("genesis hashes must be 64 lowercase hex digits")
		}
	}
	boc, err := readBounded(*bocPath, maxBOCBytes)
	if err != nil {
		return err
	}
	network := &nativev1.NetworkDomain{NetworkId: *networkID, GenesisRootHash: "sha256:" + *root, GenesisFileHash: "sha256:" + *file}
	locator, err := nativecore.NewLocator(network, int32(*workchain), strings.TrimSpace(string(boc)), *codeHash)
	if err != nil {
		return err
	}
	identity, err := locator.Locate(*agent)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(map[string]string{"agent": *agent, "address": identity.Address, "code_hash": identity.CodeHash})
}

func cellHash(stdin io.Reader, stdout io.Writer) error {
	text, err := io.ReadAll(io.LimitReader(stdin, maxBOCBytes+1))
	if err != nil {
		return err
	}
	if len(text) > maxBOCBytes {
		return errors.New("BOC text exceeds bound")
	}
	raw, err := base64.StdEncoding.DecodeString(strings.TrimSpace(string(text)))
	if err != nil {
		return errors.New("BOC must be standard base64")
	}
	c, err := cell.FromBOC(raw)
	if err != nil {
		return errors.New("invalid BOC")
	}
	_, err = fmt.Fprintln(stdout, "tvm-cell-sha256:"+hex.EncodeToString(c.Hash()))
	return err
}

type floodConfig struct {
	mode     string
	relay    *url.URL
	agent    string
	count    int
	ttl      time.Duration
	timeout  time.Duration
	client   func(source netip.Addr) *http.Client
	now      func() time.Time
	sourceAt func(int) netip.Addr
	// sources is the tombstone rotation width (default 4). A wider rotation
	// keeps per-client deposit rate limits from masking the stranger share.
	sources int
}

type floodResult struct {
	Mode            string         `json:"mode"`
	Relay           string         `json:"relay"`
	Requests        int            `json:"requests"`
	Sources         int            `json:"sources"`
	Status          map[string]int `json:"status"`
	FirstRefusal    int            `json:"first_refusal_index"`
	RefusalLanes    map[string]int `json:"refusal_lanes"`
	AckStatus       map[string]int `json:"ack_status,omitempty"`
	TransportErrors int            `json:"transport_errors"`
	StartedUnix     int64          `json:"started_unix"`
	FinishedUnix    int64          `json:"finished_unix"`
}

func flood(args []string, stdout io.Writer) error {
	set := flag.NewFlagSet("flood", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	mode := set.String("mode", "", "mailbox (64 sources, one mailbox), global (arbitrary Agent IDs) or tombstone (deposit and acknowledge)")
	relay := set.String("relay", "", "numeric loopback relay base URL")
	caFile := set.String("ca-file", "", "PEM CA that issued the relay certificate")
	agent := set.String("agent", "", "target mailbox Agent ID (mailbox and tombstone modes)")
	count := set.Int("count", 0, "requests: per source for mailbox, Agent IDs for global, cycles for tombstone")
	sources := set.Int("sources", 4, "tombstone: distinct loopback sources to rotate over (1..4096)")
	ttl := set.Duration("expires-in", time.Hour, "envelope expiry from now")
	timeout := set.Duration("timeout", 10*time.Second, "per-request timeout")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 {
		return errors.New("flood takes no positional arguments")
	}
	base, err := loopbackRelay(*relay)
	if err != nil {
		return err
	}
	pool, err := loadCA(*caFile)
	if err != nil {
		return err
	}
	cfg := floodConfig{mode: *mode, relay: base, agent: *agent, count: *count, ttl: *ttl, timeout: *timeout, now: time.Now, sources: *sources,
		client: func(source netip.Addr) *http.Client {
			return tlsClient(pool, source, *timeout)
		}}
	result, err := runFlood(context.Background(), cfg)
	if err != nil {
		return err
	}
	return json.NewEncoder(stdout).Encode(result)
}

func loopbackRelay(value string) (*url.URL, error) {
	u, err := url.Parse(value)
	if err != nil || u.Scheme != "https" || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.Port() == "" {
		return nil, errors.New("relay must be an https base URL with a port and no path, query or credentials")
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsLoopback() || !ip.Is4() {
		return nil, errors.New("relay must be a numeric IPv4 loopback address")
	}
	u.Path = ""
	return u, nil
}

func loadCA(path string) (*x509.CertPool, error) {
	if path == "" {
		return nil, errors.New("-ca-file is required")
	}
	raw, err := readBounded(path, maxCABytes)
	if err != nil {
		return nil, err
	}
	pool := x509.NewCertPool()
	if !pool.AppendCertsFromPEM(raw) {
		return nil, errors.New("no certificate in CA file")
	}
	return pool, nil
}

func tlsClient(pool *x509.CertPool, source netip.Addr, timeout time.Duration) *http.Client {
	dialer := &net.Dialer{Timeout: timeout, LocalAddr: &net.TCPAddr{IP: source.AsSlice()}}
	return &http.Client{
		Timeout: timeout,
		CheckRedirect: func(*http.Request, []*http.Request) error {
			return http.ErrUseLastResponse
		},
		Transport: &http.Transport{
			DialContext:       dialer.DialContext,
			TLSClientConfig:   &tls.Config{RootCAs: pool, MinVersion: tls.VersionTLS12},
			DisableKeepAlives: true,
		},
	}
}

// mailboxSource and globalSource give each flood its own loopback addresses,
// disjoint from 127.0.0.1 where the attended contact traffic runs.
func mailboxSource(i int) netip.Addr {
	return netip.AddrFrom4([4]byte{127, 0, 1, byte(1 + i)})
}

func globalSource(i int) netip.Addr {
	return netip.AddrFrom4([4]byte{127, byte(2 + (i >> 16)), byte(i >> 8), byte(i)})
}

func runFlood(ctx context.Context, cfg floodConfig) (floodResult, error) {
	result := floodResult{Mode: cfg.mode, Relay: cfg.relay.String(), Status: map[string]int{}, RefusalLanes: map[string]int{}, FirstRefusal: -1}
	switch cfg.mode {
	case "mailbox":
		if cfg.count < 1 || cfg.count > 64 {
			return result, errors.New("mailbox mode needs -count 1..64 deposits per source")
		}
	case "global":
		if cfg.count < 1 || cfg.count > maxGlobalAgents {
			return result, fmt.Errorf("global mode needs -count 1..%d Agent IDs", maxGlobalAgents)
		}
	case "tombstone":
		if cfg.count < 1 || cfg.count > maxTombstones {
			return result, fmt.Errorf("tombstone mode needs -count 1..%d cycles", maxTombstones)
		}
		result.AckStatus = map[string]int{}
	default:
		return result, errors.New("-mode must be mailbox, global or tombstone")
	}
	if cfg.mode != "global" {
		if _, err := agentpacketseal.AgentDigest(cfg.agent); err != nil {
			return result, errors.New("-agent must be a valid Agent ID")
		}
	} else if cfg.agent != "" {
		return result, errors.New("global mode derives its own Agent IDs; omit -agent")
	}
	if cfg.ttl < time.Minute || cfg.ttl > 24*time.Hour {
		return result, errors.New("-expires-in must be between 1m and 24h")
	}
	sourceAt := cfg.sourceAt
	if sourceAt == nil {
		sourceAt = mailboxSource
		if cfg.mode == "global" {
			sourceAt = globalSource
		}
	}
	result.StartedUnix = cfg.now().Unix()
	index := 0
	record := func(code int, body []byte) {
		result.Requests++
		result.Status[strconv.Itoa(code)]++
		if code >= 400 {
			if result.FirstRefusal < 0 {
				result.FirstRefusal = index
			}
			result.RefusalLanes[refusalLane(body)]++
		}
		index++
	}
	switch cfg.mode {
	case "mailbox":
		result.Sources = maxMailboxSources
		for round := 0; round < cfg.count; round++ {
			for source := 0; source < maxMailboxSources; source++ {
				code, body, _, err := deposit(ctx, cfg, sourceAt(source), cfg.agent)
				if err != nil {
					result.TransportErrors++
					index++
					continue
				}
				record(code, body)
			}
		}
	case "global":
		result.Sources = cfg.count
		for i := 0; i < cfg.count; i++ {
			digest := sha256.Sum256([]byte("v2drive-global-" + strconv.Itoa(i) + "-" + strconv.FormatInt(result.StartedUnix, 10)))
			code, body, _, err := deposit(ctx, cfg, sourceAt(i), agentpacketseal.AgentID(digest))
			if err != nil {
				result.TransportErrors++
				index++
				continue
			}
			record(code, body)
		}
	case "tombstone":
		width := cfg.sources
		if width == 0 {
			width = 4
		}
		if width < 1 || width > maxTombstones {
			return result, fmt.Errorf("-sources must be 1..%d", maxTombstones)
		}
		if cfg.sourceAt == nil && width > 4 {
			sourceAt = globalSource
		}
		result.Sources = width
		for i := 0; i < cfg.count; i++ {
			source := sourceAt(i % width)
			code, body, ack, err := deposit(ctx, cfg, source, cfg.agent)
			if err != nil {
				result.TransportErrors++
				index++
				continue
			}
			record(code, body)
			if code != http.StatusCreated {
				continue
			}
			ackCode, err := acknowledge(ctx, cfg, source, cfg.agent, ack)
			clear(ack.secret[:])
			if err != nil {
				result.TransportErrors++
				continue
			}
			result.AckStatus[strconv.Itoa(ackCode)]++
		}
	}
	result.FinishedUnix = cfg.now().Unix()
	return result, nil
}

type pendingAck struct {
	id     [32]byte
	secret [agentpacketseal.AckSecretSize]byte
}

func deposit(ctx context.Context, cfg floodConfig, source netip.Addr, agent string) (int, []byte, pendingAck, error) {
	var ack pendingAck
	seed, err := agentpacketseal.GenerateSeed()
	if err != nil {
		return 0, nil, ack, err
	}
	// A throwaway recipient key: a stranger flood needs a well-formed envelope
	// for the target mailbox, not one its owner can open.
	private, err := agentpacketseal.NewPrivateKey(agent, seed)
	clear(seed)
	if err != nil {
		return 0, nil, ack, err
	}
	public, err := private.PublicKey()
	if err != nil {
		return 0, nil, ack, err
	}
	if _, err := rand.Read(ack.secret[:]); err != nil {
		return 0, nil, ack, err
	}
	expires := uint64(cfg.now().Add(cfg.ttl).Unix())
	envelope, err := agentpacketseal.Seal(agentpacketseal.RecipientKey{AgentID: agent, KeyID: private.KeyID, PublicKey: public}, ack.secret, []byte(`{"v2drive":"stranger"}`), expires)
	if err != nil {
		return 0, nil, ack, err
	}
	ack.id = agentpacketseal.AckHash(ack.secret)
	path := "/v2/mailboxes/" + agent + "/envelopes/" + hex.EncodeToString(ack.id[:])
	code, body, err := send(ctx, cfg, source, http.MethodPut, path, envelope)
	return code, body, ack, err
}

func acknowledge(ctx context.Context, cfg floodConfig, source netip.Addr, agent string, ack pendingAck) (int, error) {
	path := "/v2/mailboxes/" + agent + "/envelopes/" + hex.EncodeToString(ack.id[:]) + "/ack"
	code, _, err := send(ctx, cfg, source, http.MethodPost, path, ack.secret[:])
	return code, err
}

func send(ctx context.Context, cfg floodConfig, source netip.Addr, method, path string, body []byte) (int, []byte, error) {
	ctx, cancel := context.WithTimeout(ctx, cfg.timeout)
	defer cancel()
	req, err := http.NewRequestWithContext(ctx, method, cfg.relay.String()+path, bytes.NewReader(body))
	if err != nil {
		return 0, nil, err
	}
	req.Header.Set("Content-Type", agentpacketrelay.ContentTypeEnvelope)
	req.ContentLength = int64(len(body))
	resp, err := cfg.client(source).Do(req)
	if err != nil {
		return 0, nil, err
	}
	defer func() { _ = resp.Body.Close() }()
	data, err := io.ReadAll(io.LimitReader(resp.Body, maxResponseRead))
	if err != nil {
		return 0, nil, err
	}
	return resp.StatusCode, data, nil
}

// refusalLane reports only the lane label of a structured refusal, never the
// response body itself.
func refusalLane(body []byte) string {
	var refusal struct {
		Lane string `json:"lane"`
	}
	if json.Unmarshal(body, &refusal) != nil || refusal.Lane == "" {
		return "none"
	}
	switch refusal.Lane {
	case "stranger", "contact", "default":
		return refusal.Lane
	default:
		return "other"
	}
}

func readBounded(path string, limit int64) ([]byte, error) {
	f, err := os.Open(path)
	if err != nil {
		return nil, err
	}
	defer func() { _ = f.Close() }()
	raw, err := io.ReadAll(io.LimitReader(f, limit+1))
	if err != nil {
		return nil, err
	}
	if int64(len(raw)) > limit {
		return nil, errors.New("file exceeds bound")
	}
	return raw, nil
}
