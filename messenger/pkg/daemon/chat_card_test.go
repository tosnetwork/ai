package daemon

import (
	"bytes"
	"context"
	"errors"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/pkg/directory"
	"github.com/tosnetwork/ai/messenger/pkg/identity"
	"github.com/tosnetwork/ai/messenger/pkg/relayframe"
)

// cardConfig is relayConfig with the card's directory closed to others, as
// card provisioning requires.
func cardConfig(t *testing.T) Config {
	t.Helper()
	config := relayConfig(t)
	if err := os.Chmod(filepath.Dir(config.RelayCarriage.CardPath), 0o700); err != nil {
		t.Fatal(err)
	}
	return config
}

type fakeCardLane struct {
	card   []byte
	err    error
	closed bool
}

// A fresh relay installation publishes its own relay evidence while it
// opens, before the chat lane: a lane that discloses the public contact
// reads that evidence at open, and the background publisher has not run yet.
func TestOpenPublishesOwnRelayEvidenceBeforeTheLane(t *testing.T) {
	config := relayConfig(t)
	config.RelayCarriage.Builtin.PublicContact = true
	delegation, key := publicationFixture(t, &config, time.Now())
	delegation.ADNLID = "adnl:" + strings.Repeat("2e", 32)
	raw, err := identity.EncodeJSON(delegation)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(config.DelegationPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	digest, _ := identity.Digest(delegation)
	publisher := &directory.GenerationPublisher{Signer: key, Delegation: delegation, Policy: relayTestPolicy,
		PublishInterval: time.Minute, Descriptor: directory.Descriptor{Network: delegation.Network, AgentID: delegation.AgentID,
			EndpointID: delegation.EndpointID, DelegationDigest: digest, SupportedMessagingVersions: []uint32{1},
			ADNLID: delegation.ADNLID, PrekeyBundleDigest: "sha256:" + strings.Repeat("1", 64),
			InboxAdmissionPolicyDigest: delegation.InboxAdmissionPolicyDigest, MaximumEnvelopeBytes: 64 << 10,
			IssuedAtUnix: 1, ExpiresAtUnix: 2}}
	closed := false
	runner := &fakeDirectoryRunner{started: make(chan []string, 1)}
	// The fixture's discovery has no relay verifier, so opening stops at the
	// relay carriage, after the evidence step.
	instance, err := openWithDiscoveryAndPublisher(config, nil, fixedVerifier{delegation: delegation},
		fakeDiscoveryBuilder{runner: runner, closed: &closed}, publisher, nil)
	if err == nil {
		_ = instance.Close()
		t.Fatal("the fixture daemon opened its relay carriage")
	}
	if !strings.Contains(err.Error(), "configure relay carriage") {
		t.Fatalf("opening stopped before the relay carriage: %v", err)
	}
	evidence, err := os.ReadFile(filepath.Join(config.RelayCarriage.EvidenceExportDir, directory.RelayEvidenceFile))
	if err != nil {
		t.Fatalf("no relay evidence was published before the lane opened: %v", err)
	}
	decoded, err := relayframe.DecodeEvidence(evidence)
	if err != nil || !bytes.Equal(decoded.Delegation, raw) {
		t.Fatalf("published evidence: %v", err)
	}
}

func (f *fakeCardLane) CurrentCard(context.Context) ([]byte, error) { return f.card, f.err }
func (f *fakeCardLane) Close() error {
	f.closed = true
	return nil
}

func TestWriteChatCardWritesTheLaneCard(t *testing.T) {
	config := cardConfig(t)
	config.RelayCarriage.Builtin.PublicContact = true
	card := relayCard(t, config.AgentID)
	lane := &fakeCardLane{card: card}
	var public bool
	written, err := writeChatCard(context.Background(), config, func(_ context.Context, opened Config) (cardLane, error) {
		public = opened.RelayCarriage.Builtin.PublicContact
		return lane, nil
	})
	if err != nil {
		t.Fatal(err)
	}
	if public {
		t.Fatal("card provisioning opened the lane with the public contact, which needs evidence only the daemon publishes")
	}
	if !config.RelayCarriage.Builtin.PublicContact {
		t.Fatal("card provisioning changed the caller's configuration")
	}
	raw, err := os.ReadFile(config.RelayCarriage.CardPath)
	if err != nil || !bytes.Equal(raw, card) || !bytes.Equal(written, card) || !lane.closed {
		t.Fatalf("card file: %v closed=%v", err, lane.closed)
	}
	info, err := os.Stat(config.RelayCarriage.CardPath)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("card mode: %v %v", info, err)
	}
	if err := checkCardShape(raw, config.AgentID); err != nil {
		t.Fatalf("the daemon's startup check refuses the written card: %v", err)
	}
}

func TestWriteChatCardRefusals(t *testing.T) {
	opened := 0
	open := func(card []byte, err error) func(context.Context, Config) (cardLane, error) {
		return func(context.Context, Config) (cardLane, error) {
			opened++
			return &fakeCardLane{card: card, err: err}, nil
		}
	}
	t.Run("existing card", func(t *testing.T) {
		config := cardConfig(t)
		if err := os.WriteFile(config.RelayCarriage.CardPath, []byte("keep"), 0o600); err != nil {
			t.Fatal(err)
		}
		opened = 0
		if _, err := writeChatCard(context.Background(), config, open(relayCard(t, config.AgentID), nil)); err == nil {
			t.Fatal("an existing card was replaced")
		}
		if raw, _ := os.ReadFile(config.RelayCarriage.CardPath); string(raw) != "keep" || opened != 0 {
			t.Fatalf("the refusal opened the lane (%d) or changed the file", opened)
		}
	})
	t.Run("another Agent's card", func(t *testing.T) {
		config := cardConfig(t)
		other := relayCard(t, "agent_"+string(bytes.Repeat([]byte("9"), 64)))
		if _, err := writeChatCard(context.Background(), config, open(other, nil)); err == nil {
			t.Fatal("a card naming another Agent was written")
		}
		if _, err := os.Lstat(config.RelayCarriage.CardPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("a refused card left a file")
		}
	})
	t.Run("lane failure", func(t *testing.T) {
		config := cardConfig(t)
		if _, err := writeChatCard(context.Background(), config, open(nil, errors.New("signer unavailable"))); err == nil {
			t.Fatal("a lane failure was reported as a card")
		}
		if _, err := os.Lstat(config.RelayCarriage.CardPath); !errors.Is(err, os.ErrNotExist) {
			t.Fatal("a failed issuance left a file")
		}
	})
	t.Run("no relay carriage", func(t *testing.T) {
		config := testConfig(t)
		opened = 0
		if _, err := writeChatCard(context.Background(), config, open(nil, nil)); err == nil || opened != 0 {
			t.Fatal("a configuration without the builtin chat lane was provisioned")
		}
	})
}
