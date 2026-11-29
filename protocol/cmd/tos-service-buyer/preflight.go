package main

import (
	"bytes"
	"context"
	"crypto/ed25519"
	"crypto/x509"
	"encoding/pem"
	"errors"
	"flag"
	"io"
	"os"
	"path/filepath"
	"sort"
	"strings"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/internal/osguard"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
)

type preflightCheck struct {
	ID string `json:"id"`
	OK bool   `json:"ok"`
}
type preflightReport struct {
	Schema                   string           `json:"schema"`
	DelegationDaysRemaining  float64          `json:"delegation_days_remaining"`
	CertificateDaysRemaining *float64         `json:"certificate_days_remaining,omitempty"`
	OK                       bool             `json:"ok"`
	Checks                   []preflightCheck `json:"checks"`
}

// No sender, journal, signing helper, socket listener or financial runtime is
// available through this seam. Finalized checks use a fresh verifier pass.
type preflightEnv struct {
	now      func() time.Time
	verify   func(context.Context, []byte, agenttransport.Purpose) (agenttransport.Delegation, time.Time, error)
	describe func(context.Context, string) (agentpacketrelay.V2Description, error)
}
type clockFunc func() time.Time

func (f clockFunc) Now() time.Time { return f() }

func preflightURLs(values []string) ([]string, error) {
	if len(values) < 2 || len(values) > agentpacketseal.MaxRelays {
		return nil, errors.New("two to four distinct V2 URLs required")
	}
	out := append([]string(nil), values...)
	sort.Strings(out)
	for i, url := range out {
		if agentpacketseal.CheckRelayURL(url) != nil || i > 0 && url == out[i-1] {
			return nil, errors.New("invalid or duplicate V2 URL")
		}
	}
	return out, nil
}

func checkedCA(path string, now time.Time) (pool *x509.CertPool, certs []*x509.Certificate, resultErr error) {
	pool = x509.NewCertPool()
	if path == "" {
		return pool, nil, nil
	}
	if !filepath.IsAbs(path) || filepath.Clean(path) != path {
		return nil, nil, errors.New("invalid relay CA path")
	}
	before, err := os.Lstat(path)
	if err != nil || !before.Mode().IsRegular() || before.Mode().Perm()&0o022 != 0 || !osguard.TrustedExecutableOwner(before) || before.Size() > 1<<20 {
		return nil, nil, errors.New("invalid relay CA file")
	}
	file, err := os.Open(path)
	if err != nil {
		return nil, nil, errors.New("unreadable relay CA")
	}
	defer func() { resultErr = errors.Join(resultErr, file.Close()) }()
	after, err := file.Stat()
	if err != nil || !os.SameFile(before, after) {
		return nil, nil, errors.New("relay CA changed")
	}
	raw, err := io.ReadAll(io.LimitReader(file, (1<<20)+1))
	if err != nil || len(raw) > 1<<20 {
		return nil, nil, errors.New("invalid relay CA size")
	}
	for len(bytes.TrimSpace(raw)) > 0 {
		raw = bytes.TrimSpace(raw)
		if !bytes.HasPrefix(raw, []byte("-----BEGIN CERTIFICATE-----")) {
			return nil, nil, errors.New("invalid relay CA PEM")
		}
		block, rest := pem.Decode(raw)
		if block == nil || block.Type != "CERTIFICATE" || len(block.Headers) > 0 {
			return nil, nil, errors.New("invalid relay CA PEM")
		}
		cert, err := x509.ParseCertificate(block.Bytes)
		if err != nil || !cert.IsCA || !cert.BasicConstraintsValid || now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
			return nil, nil, errors.New("invalid or expired relay CA")
		}
		certs = append(certs, cert)
		pool.AddCert(cert)
		raw = rest
	}
	if len(certs) == 0 {
		return nil, nil, errors.New("no relay CA certificates")
	}
	return pool, certs, nil
}

func checkPreflight(ctx context.Context, c agentConfig, env preflightEnv) (preflightReport, error) {
	report := preflightReport{Schema: "tos.service.mcp-buyer.preflight.v1", Checks: []preflightCheck{}}
	fail := func(id string) (preflightReport, error) {
		report.Checks = append(report.Checks, preflightCheck{id, false})
		return report, errors.New("buyer preflight refused: " + id)
	}
	pass := func(id string) { report.Checks = append(report.Checks, preflightCheck{id, true}) }
	if env.now == nil {
		env.now = time.Now
	}
	relays, err := preflightURLs(c.Relays)
	if err != nil {
		return fail("relay.config")
	}
	dirs := c.RelayDirectories
	if len(dirs) == 0 {
		dirs = relays
	}
	dirs, err = preflightURLs(dirs)
	if err != nil {
		return fail("directory.config")
	}
	pass("relay.config")
	union := map[string]bool{}
	for _, url := range relays {
		union[url] = false
	}
	for _, url := range dirs {
		union[url] = true
	}
	for url := range union {
		if strings.HasPrefix(url, "https://") && c.RelayCAFile == "" {
			return fail("relay.ca")
		}
	}
	pool, certs, err := checkedCA(c.RelayCAFile, env.now())
	if err != nil {
		return fail("relay.ca")
	}
	pass("relay.ca")
	raw, err := readTransportFile(c.TransportDelegationFile, agenttransport.DelegationSize)
	if err != nil {
		return fail("transport.delegation")
	}
	delegation, err := agenttransport.DecodeDelegation(raw)
	if err != nil || delegation.AgentID() != c.BuyerAgentID || delegation.Purposes&(agenttransport.Relay|agenttransport.Hints) != agenttransport.Relay|agenttransport.Hints {
		return fail("transport.delegation")
	}
	seed, err := readTransportFile(c.TransportSeedFile, ed25519.SeedSize)
	if err != nil {
		return fail("transport.seed")
	}
	defer clear(seed)
	key := ed25519.NewKeyFromSeed(seed)
	defer clear(key)
	if !bytes.Equal(key.Public().(ed25519.PublicKey), delegation.TransportKey[:]) {
		return fail("transport.seed")
	}
	pass("transport.seed")
	if env.verify == nil {
		return fail("transport.finalized")
	}
	var freshUntil time.Time
	for _, purpose := range []agenttransport.Purpose{agenttransport.Relay, agenttransport.Hints} {
		verified, until, err := env.verify(ctx, raw, purpose)
		if err != nil || verified != delegation {
			return fail("transport.finalized")
		}
		if freshUntil.IsZero() || until.Before(freshUntil) {
			freshUntil = until
		}
	}
	pass("transport.finalized")
	if env.describe == nil {
		transport := relayTransportWithPool(pool)
		defer transport.CloseIdleConnections()
		clients := &relayClients{transport: transport, clients: map[string]*agentpacketrelay.V2Client{}}
		env.describe = func(ctx context.Context, url string) (agentpacketrelay.V2Description, error) {
			client, err := clients.client(url)
			if err != nil {
				return agentpacketrelay.V2Description{}, err
			}
			return client.Describe(ctx)
		}
	}
	var certificateNotAfter time.Time
	urls := make([]string, 0, len(union))
	for url := range union {
		urls = append(urls, url)
	}
	sort.Strings(urls)
	for _, url := range urls {
		description, err := env.describe(ctx, url)
		if err != nil || description.URL != url || union[url] && !description.Directory {
			return fail("relay.reachable")
		}
		if !description.CertificateNotAfter.IsZero() && (certificateNotAfter.IsZero() || description.CertificateNotAfter.Before(certificateNotAfter)) {
			certificateNotAfter = description.CertificateNotAfter
		}
	}
	pass("relay.reachable")
	now := env.now()
	if now.Unix() > 0 && uint64(now.Unix()) < delegation.NotBefore {
		return fail("transport.not_yet_valid")
	}
	if ctx.Err() != nil || now.Unix() <= 0 || !now.Before(freshUntil) || uint64(now.Unix()) >= delegation.NotAfter {
		return fail("transport.expired_during_check")
	}
	for _, cert := range certs {
		if now.Before(cert.NotBefore) || !now.Before(cert.NotAfter) {
			return fail("relay.ca_expired_during_check")
		}
	}
	if !certificateNotAfter.IsZero() {
		if !now.Before(certificateNotAfter) {
			return fail("relay.certificate_expired_during_check")
		}
		days := certificateNotAfter.Sub(now).Hours() / 24
		report.CertificateDaysRemaining = &days
	}
	report.DelegationDaysRemaining = time.Unix(int64(delegation.NotAfter), 0).Sub(now).Hours() / 24

	report.OK = true
	return report, nil
}

func preflightVerifier(c agentConfig, scratch string, now func() time.Time) (*agenttransport.Verifier, error) {
	network := &nativev1.NetworkDomain{NetworkId: c.Network.NetworkID, GenesisRootHash: c.Network.GenesisRootHash, GenesisFileHash: c.Network.GenesisFileHash}
	chain, locator, registry, err := openRegistry(network, c.Endpoints, c.Quorum, c.RegistryCodeFile, c.RegistryCodeHash, c.RegistryWorkchain, scratch)
	if err != nil {
		return nil, err
	}
	tuple := &nativev1.NetworkDomain{NetworkId: network.NetworkId, GenesisRootHash: strings.TrimPrefix(network.GenesisRootHash, "sha256:"), GenesisFileHash: strings.TrimPrefix(network.GenesisFileHash, "sha256:")}
	resolver, err := agenttransport.NewRegistryResolver(tuple, transportRegistry{registry, chain, network})
	if err != nil {
		return nil, err
	}
	return agenttransport.NewVerifier(agenttransport.Config{Network: tuple, Clock: clockFunc(now), ChainPolicy: agenttransport.ChainPolicy{RegistryCodeHashes: []string{c.RegistryCodeHash}, Locator: transportLocator{locator}}}, resolver)
}

func runPreflight(args []string, out io.Writer) error {
	return runPreflightWith(args, out, time.Now, preflightVerifier)
}
func runPreflightWith(args []string, out io.Writer, now func() time.Time, build func(agentConfig, string, func() time.Time) (*agenttransport.Verifier, error)) (resultErr error) {
	set := flag.NewFlagSet("preflight", flag.ContinueOnError)
	set.SetOutput(usageOutput)
	path := set.String("config", "", "existing owner-private buyer configuration")
	timeout := set.Duration("timeout", 30*time.Second, "check deadline, at most two minutes")
	if err := set.Parse(args); err != nil {
		if errors.Is(err, flag.ErrHelp) {
			return nil
		}
		return err
	}
	if set.NArg() != 0 || *timeout <= 0 || *timeout > 2*time.Minute {
		return errors.New("invalid preflight arguments")
	}
	c, err := readAgentConfig(*path)
	if err != nil {
		return err
	}
	scratch, err := os.MkdirTemp("", "buyer-preflight-")
	if err != nil {
		return err
	}
	defer func() { resultErr = errors.Join(resultErr, os.RemoveAll(scratch)) }()
	if err = os.Chmod(scratch, 0o700); err != nil {
		return err
	}
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	verifier, err := build(c, filepath.Clean(scratch), now)
	if err != nil {
		return errors.New("buyer preflight refused: finalized reader")
	}
	report, checkErr := checkPreflight(ctx, c, preflightEnv{now: now, verify: verifier.VerifyDelegationUntil})
	if err = printJSON(out, report); err != nil {
		return err
	}
	return checkErr
}
