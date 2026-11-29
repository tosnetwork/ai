package main

import (
	"bytes"
	"context"
	"crypto/ecdsa"
	"crypto/ed25519"
	"crypto/elliptic"
	"crypto/rand"
	"crypto/sha256"
	"crypto/tls"
	"crypto/x509"
	"crypto/x509/pkix"
	"encoding/hex"
	"encoding/json"
	"encoding/pem"
	"errors"
	"math/big"
	"net"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
	"github.com/tosnetwork/ai/protocol/pkg/mldsa44"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
)

type preflightLocator string

func (l preflightLocator) Locate(string, string) (string, error) { return string(l), nil }

type preflightSource struct {
	state *nativev1.NativeStateV1
	err   error
	calls int
}

func (s *preflightSource) ResolveState(ctx context.Context, _ string, _ string) (*nativev1.NativeStateV1, bool, error) {
	s.calls++
	if _, ok := ctx.Deadline(); !ok {
		return nil, false, errors.New("missing deadline")
	}
	return s.state, s.state != nil, s.err
}

type preflightFixture struct {
	c         agentConfig
	d         agenttransport.Delegation
	wire      []byte
	now       time.Time
	source    *preflightSource
	network   *nativev1.NetworkDomain
	describes int
}

func newPreflightFixture(t *testing.T) *preflightFixture {
	t.Helper()
	dir := t.TempDir()
	f := &preflightFixture{now: time.Unix(1800000000, 0)}
	seed := bytes.Repeat([]byte{3}, ed25519.SeedSize)
	key := ed25519.NewKeyFromSeed(seed)
	f.d = agenttransport.Delegation{AgentDigest: sha256.Sum256([]byte("preflight fixture")), AuthorizationEpoch: 5, Purposes: agenttransport.Relay | agenttransport.Hints, NotBefore: uint64(f.now.Unix() - 1), NotAfter: uint64(f.now.Unix() + 3600), MaxCredentialSeconds: 600}
	copy(f.d.TransportKey[:], key.Public().(ed25519.PublicKey))
	public := make([]byte, mldsa44.PublicKeySize)
	public[0] = 1
	id, err := mldsa44.KeyID(public)
	if err != nil {
		t.Fatal(err)
	}
	policy := &nativev1.ControllerPolicyV1{Threshold: 1, RecoveryThreshold: 1, Controllers: []*nativev1.ControllerV1{{KeyId: mldsa44.KeyIDText(id), Mldsa44PublicKey: public, Weight: 1, PurposeMask: 15, Recovery: true}}}
	cell, err := nativecore.PolicyCell(policy)
	if err != nil {
		t.Fatal(err)
	}
	copy(f.d.PolicyHash[:], cell.Hash())
	f.wire, err = f.d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(f.wire)
	f.network = &nativev1.NetworkDomain{NetworkId: "tos:global-id:3", GenesisRootHash: strings.Repeat("1", 64), GenesisFileHash: strings.Repeat("2", 64)}
	f.source = &preflightSource{state: &nativev1.NativeStateV1{Network: f.network, TvmStateHash: "tvm-cell-sha256:" + strings.Repeat("4", 64), Reference: &nativev1.ChainReference{FinalizedCheckpoint: 10, ContractCodeHash: nativecore.RegistryV2CodeHash, Account: "0:fixture", TransactionHash: "sha256:" + strings.Repeat("5", 64)}, State: &nativev1.NativeStateV1_Agent{Agent: &nativev1.AgentStateV1{EncodingVersion: 2, AuthorizationEpoch: 5, AgentId: f.d.AgentID(), Policy: policy, DelegationAdmissions: []*nativev1.DelegationAdmissionV1{{Digest: "sha256:" + hex.EncodeToString(digest[:]), AdmissionEpoch: 5}}}}}}
	f.c.BuyerAgentID = f.d.AgentID()
	f.c.Relays = []string{"http://127.0.0.1:8097", "http://127.0.0.1:8098"}
	f.c.TransportDelegationFile = filepath.Join(dir, "delegation")
	f.c.TransportSeedFile = filepath.Join(dir, "seed")
	if err = os.WriteFile(f.c.TransportDelegationFile, f.wire, 0o600); err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(f.c.TransportSeedFile, seed, 0o600); err != nil {
		t.Fatal(err)
	}
	return f
}
func (f *preflightFixture) verifier(t *testing.T) *agenttransport.Verifier {
	t.Helper()
	r, err := agenttransport.NewRegistryResolver(f.network, f.source)
	if err != nil {
		t.Fatal(err)
	}
	v, err := agenttransport.NewVerifier(agenttransport.Config{Network: f.network, Clock: clockFunc(func() time.Time { return f.now }), ChainPolicy: agenttransport.ChainPolicy{RegistryCodeHashes: []string{nativecore.RegistryV2CodeHash}, Locator: preflightLocator("0:fixture")}}, r)
	if err != nil {
		t.Fatal(err)
	}
	return v
}
func (f *preflightFixture) env(t *testing.T) preflightEnv {
	v := f.verifier(t)
	return preflightEnv{now: func() time.Time { return f.now }, verify: v.VerifyDelegationUntil, describe: func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
		f.describes++
		return agentpacketrelay.V2Description{URL: url, Directory: true}, nil
	}}
}
func TestBuyerPreflightChecksFinalizedTransportAndEveryDirectory(t *testing.T) {
	f := newPreflightFixture(t)
	f.c.RelayDirectories = []string{"http://127.0.0.1:8099", "http://127.0.0.1:8100"}
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	report, err := checkPreflight(ctx, f.c, f.env(t))
	if err != nil || !report.OK || f.source.calls != 1 || f.describes != 4 {
		t.Fatal("preflight", report, err, f.source.calls, f.describes)
	}
}
func TestBuyerPreflightRefusesEachInvalidTransport(t *testing.T) {
	for _, name := range []string{"one-relay", "duplicate-relay", "one-directory", "wrong-agent", "wrong-purpose", "seed", "seed-mode", "delegation-mode", "epoch", "withdrawn", "revoked", "unavailable", "ca-missing", "ca-junk", "unreachable", "not-directory", "expiry-during-read", "freshness-during-read", "cancelled"} {
		t.Run(name, func(t *testing.T) {
			f := newPreflightFixture(t)
			switch name {
			case "one-relay":
				f.c.Relays = f.c.Relays[:1]
			case "duplicate-relay":
				f.c.Relays[1] = f.c.Relays[0]
			case "one-directory":
				f.c.RelayDirectories = f.c.Relays[:1]
			case "wrong-agent":
				f.c.BuyerAgentID = "agent_" + strings.Repeat("6", 64)
			case "wrong-purpose":
				f.d.Purposes = agenttransport.Relay
				raw, err := f.d.Encode()
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(f.c.TransportDelegationFile, raw, 0o600); err != nil {
					t.Fatal(err)
				}
			case "seed":
				if err := os.WriteFile(f.c.TransportSeedFile, bytes.Repeat([]byte{4}, 32), 0o600); err != nil {
					t.Fatal(err)
				}
			case "seed-mode":
				if err := os.Chmod(f.c.TransportSeedFile, 0o644); err != nil {
					t.Fatal(err)
				}
			case "delegation-mode":
				if err := os.Chmod(f.c.TransportDelegationFile, 0o644); err != nil {
					t.Fatal(err)
				}
			case "epoch":
				f.source.state.GetAgent().AuthorizationEpoch++
			case "withdrawn":
				f.source.state.GetAgent().DelegationAdmissions[0].Withdrawn = true
			case "revoked":
				f.source.state.GetAgent().Tombstoned = true
			case "unavailable":
				f.source.err = agenttransport.ErrUnavailable
			case "ca-missing":
				f.c.Relays = []string{"https://127.0.0.1:8097", "https://127.0.0.1:8098"}
			case "ca-junk":
				f.c.RelayCAFile = filepath.Join(t.TempDir(), "ca.pem")
				if err := os.WriteFile(f.c.RelayCAFile, []byte("junk"), 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if name == "expiry-during-read" {
				f.d.NotAfter = uint64(f.now.Unix() + 10)
				raw, err := f.d.Encode()
				if err != nil {
					t.Fatal(err)
				}
				if err = os.WriteFile(f.c.TransportDelegationFile, raw, 0o600); err != nil {
					t.Fatal(err)
				}
				digest := sha256.Sum256(raw)
				f.source.state.GetAgent().DelegationAdmissions[0].Digest = "sha256:" + hex.EncodeToString(digest[:])
			}
			env := f.env(t)
			switch name {
			case "unreachable":
				env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
					return agentpacketrelay.V2Description{}, errors.New("unavailable")
				}
			case "not-directory":
				env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
					return agentpacketrelay.V2Description{URL: url}, nil
				}
			case "expiry-during-read":
				env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
					f.now = time.Unix(int64(f.d.NotAfter), 0)
					return agentpacketrelay.V2Description{URL: url, Directory: true}, nil
				}
			case "freshness-during-read":
				env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
					f.now = f.now.Add(601 * time.Second)
					return agentpacketrelay.V2Description{URL: url, Directory: true}, nil
				}
			}
			ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
			defer cancel()
			if name == "cancelled" {
				cancel()
			}
			report, err := checkPreflight(ctx, f.c, env)
			if err == nil || report.OK {
				t.Fatal("invalid transport accepted", report)
			}
		})
	}
}

func preflightTLSServers(t *testing.T, notAfter time.Time) (string, []string) {
	t.Helper()
	key, err := ecdsa.GenerateKey(elliptic.P256(), rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	ca := &x509.Certificate{SerialNumber: big.NewInt(1), Subject: pkix.Name{CommonName: "local CA"}, NotBefore: time.Unix(1700000000, 0), NotAfter: notAfter, IsCA: true, BasicConstraintsValid: true, KeyUsage: x509.KeyUsageCertSign}
	der, err := x509.CreateCertificate(rand.Reader, ca, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(t.TempDir(), "ca.pem")
	if err = os.WriteFile(path, pem.EncodeToMemory(&pem.Block{Type: "CERTIFICATE", Bytes: der}), 0o600); err != nil {
		t.Fatal(err)
	}
	leaf := &x509.Certificate{SerialNumber: big.NewInt(2), NotBefore: time.Unix(1700000000, 0), NotAfter: time.Unix(4000000000, 0), IPAddresses: []net.IP{net.IPv4(127, 0, 0, 1)}, ExtKeyUsage: []x509.ExtKeyUsage{x509.ExtKeyUsageServerAuth}, KeyUsage: x509.KeyUsageDigitalSignature}
	leafDER, err := x509.CreateCertificate(rand.Reader, leaf, ca, &key.PublicKey, key)
	if err != nil {
		t.Fatal(err)
	}
	urls := []string{}
	for range 2 {
		var server *httptest.Server
		server = httptest.NewUnstartedServer(http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
			if r.Method != "GET" || r.URL.Path != "/v2/relay" {
				t.Error("unexpected operation", r.Method, r.URL.Path)
				http.NotFound(w, r)
				return
			}
			w.Header().Set("Content-Type", agentpacketrelay.ContentTypeJSON)
			if err := json.NewEncoder(w).Encode(agentpacketrelay.V2Description{URL: server.URL, Schema: "tos.service.agent-packet-relay.relay.v2", MaxEnvelopeBytes: 262144, MaxTTLSeconds: 3600, PerRecipientMaxEnvelopes: 256, PerRecipientMaxBytes: 8 << 20, StrangerMaxEnvelopes: 32, StrangerMaxBytes: 2 << 20, MaxWaitSeconds: 25, Directory: true}); err != nil {
				t.Error(err)
			}
		}))
		server.TLS = &tls.Config{MinVersion: tls.VersionTLS12, Certificates: []tls.Certificate{{Certificate: [][]byte{leafDER, der}, PrivateKey: key}}}
		server.StartTLS()
		t.Cleanup(server.Close)
		urls = append(urls, server.URL)
	}
	return path, urls
}
func TestBuyerPreflightUsesThePinnedCAAndV2Only(t *testing.T) {
	f := newPreflightFixture(t)
	f.c.RelayCAFile, f.c.Relays = preflightTLSServers(t, time.Unix(4000000000, 0))
	env := f.env(t)
	env.describe = nil
	ctx, cancel := context.WithTimeout(t.Context(), time.Minute)
	defer cancel()
	report, err := checkPreflight(ctx, f.c, env)
	if err != nil || !report.OK || report.CertificateDaysRemaining == nil || *report.CertificateDaysRemaining <= 0 {
		t.Fatal(report, err)
	}
	other, _ := preflightTLSServers(t, time.Unix(4000000000, 0))
	f.c.RelayCAFile = other
	report, err = checkPreflight(ctx, f.c, freshDescribe(f.env(t)))
	if err == nil || report.OK {
		t.Fatal("untrusted CA accepted")
	}
}
func freshDescribe(env preflightEnv) preflightEnv { env.describe = nil; return env }
func TestBuyerPreflightRefusesExpiredCAAndExpiryDuringReads(t *testing.T) {
	for _, during := range []bool{false, true} {
		t.Run(map[bool]string{false: "expired", true: "during-read"}[during], func(t *testing.T) {
			f := newPreflightFixture(t)
			expiry := f.now.Add(-time.Second)
			if during {
				expiry = f.now.Add(10 * time.Second)
			}
			f.c.RelayCAFile, _ = preflightTLSServers(t, expiry)
			env := f.env(t)
			env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
				if during {
					f.now = f.now.Add(11 * time.Second)
				}
				return agentpacketrelay.V2Description{URL: url, Directory: true}, nil
			}
			report, err := checkPreflight(t.Context(), f.c, env)
			if err == nil || report.OK {
				t.Fatal("CA expiry accepted")
			}
		})
	}
}

func TestBuyerPreflightCommandHasNoFinancialRuntimeOrStateWrites(t *testing.T) {
	f := newPreflightFixture(t)
	f.c.RelayCAFile, f.c.Relays = preflightTLSServers(t, time.Unix(4000000000, 0))
	config := validAgentConfig()
	config["buyer_agent_id"] = f.c.BuyerAgentID
	config["relays"], config["relay_directories"], config["relay_ca_file"] = f.c.Relays, f.c.Relays, f.c.RelayCAFile
	config["transport_delegation_file"], config["transport_seed_file"] = f.c.TransportDelegationFile, f.c.TransportSeedFile
	state := filepath.Join(t.TempDir(), "untouched-financial-state")
	config["state_dir"] = state
	path := writeAgentConfig(t, config, 0o600)
	var out bytes.Buffer
	built := 0
	build := func(c agentConfig, scratch string, now func() time.Time) (*agenttransport.Verifier, error) {
		built++
		if c.BuyerAgentID != f.c.BuyerAgentID || strings.HasPrefix(scratch, state) || !now().Equal(f.now) {
			t.Fatal("wrong preflight reader inputs")
		}
		return f.verifier(t), nil
	}
	if err := runPreflightWith([]string{"--config", path}, &out, func() time.Time { return f.now }, build); err != nil {
		t.Fatal(err, out.String())
	}
	var report preflightReport
	if err := json.Unmarshal(out.Bytes(), &report); err != nil || !report.OK || built != 1 {
		t.Fatal(report, err, built)
	}
	if _, err := os.Stat(state); !os.IsNotExist(err) {
		t.Fatal("preflight opened financial state", err)
	}
	for _, args := range [][]string{{"--config", path, "--timeout", "0s"}, {"--config", path, "--timeout", "121s"}, {"--config", path, "extra"}} {
		out.Reset()
		before := built
		if err := runPreflightWith(args, &out, func() time.Time { return f.now }, build); err == nil || built != before {
			t.Fatal("invalid arguments opened reader", args, err)
		}
	}
}

func TestBuyerPreflightRefusesANotYetValidDelegationWithinTheVerifierTolerance(t *testing.T) {
	f := newPreflightFixture(t)
	f.d.NotBefore = uint64(f.now.Unix() + 60)
	raw, err := f.d.Encode()
	if err != nil {
		t.Fatal(err)
	}
	if err = os.WriteFile(f.c.TransportDelegationFile, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	digest := sha256.Sum256(raw)
	f.source.state.GetAgent().DelegationAdmissions[0].Digest = "sha256:" + hex.EncodeToString(digest[:])
	report, err := checkPreflight(t.Context(), f.c, f.env(t))
	if err == nil || report.OK || !strings.Contains(err.Error(), "transport.not_yet_valid") || f.source.calls != 1 || f.describes != 2 {
		t.Fatal(report, err, f.source.calls, f.describes)
	}
}
func TestBuyerPreflightRefusesAMisroutedDescription(t *testing.T) {
	f := newPreflightFixture(t)
	env := f.env(t)
	env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
		return agentpacketrelay.V2Description{URL: "https://127.0.0.1:9999", Directory: true}, nil
	}
	report, err := checkPreflight(t.Context(), f.c, env)
	if err == nil || report.OK || !strings.Contains(err.Error(), "relay.reachable") {
		t.Fatal(report, err)
	}
}

func TestBuyerPreflightReportsRemainingDaysAndRefusesAgedCertificates(t *testing.T) {
	f := newPreflightFixture(t)
	env := f.env(t)
	expiry := f.now.Add(90 * 24 * time.Hour)
	env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
		return agentpacketrelay.V2Description{URL: url, Directory: true, CertificateNotAfter: expiry}, nil
	}
	report, err := checkPreflight(t.Context(), f.c, env)
	if err != nil || report.CertificateDaysRemaining == nil || *report.CertificateDaysRemaining != 90 || report.DelegationDaysRemaining != 1.0/24 {
		t.Fatal(report, err)
	}
	expiry = f.now.Add(time.Second)
	env.describe = func(_ context.Context, url string) (agentpacketrelay.V2Description, error) {
		f.now = f.now.Add(2 * time.Second)
		return agentpacketrelay.V2Description{URL: url, Directory: true, CertificateNotAfter: expiry}, nil
	}
	report, err = checkPreflight(t.Context(), f.c, env)
	if err == nil || report.OK || !strings.Contains(err.Error(), "relay.certificate_expired_during_check") {
		t.Fatal(report, err)
	}
}
