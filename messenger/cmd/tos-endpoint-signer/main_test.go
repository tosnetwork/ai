package main

import (
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strconv"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/canon"
	"github.com/tosnetwork/ai/messenger/internal/localwire"
	"github.com/tosnetwork/ai/messenger/pkg/signerapi"
)

func privateDir(t *testing.T, mode os.FileMode) string {
	t.Helper()
	directory, err := os.MkdirTemp("", "signer")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	if err := os.Chmod(directory, mode); err != nil {
		t.Fatal(err)
	}
	return directory
}

// keygen writes the seed serve reads, and the daemon's client verifies the
// served signatures under the printed key.
func TestKeygenThenServe(t *testing.T) {
	if !localwire.PeerCheckAvailable {
		t.Skip("the signer serves admitted users by peer credentials, which this platform lacks")
	}
	keys := privateDir(t, 0o700)
	keyPath := filepath.Join(keys, "endpoint.seed")
	var printed bytes.Buffer
	if err := run(context.Background(), []string{"keygen", "-key-out", keyPath}, bytes.NewReader(bytes.Repeat([]byte{4}, 32)), &printed); err != nil {
		t.Fatal(err)
	}
	var result struct {
		EndpointPublicKey string `json:"endpoint_public_key"`
	}
	if err := json.Unmarshal(printed.Bytes(), &result); err != nil {
		t.Fatal(err)
	}
	public, err := hex.DecodeString(result.EndpointPublicKey)
	if err != nil || !bytes.Equal(public, ed25519.NewKeyFromSeed(bytes.Repeat([]byte{4}, 32)).Public().(ed25519.PublicKey)) {
		t.Fatal("keygen printed another key")
	}
	if err := run(context.Background(), []string{"keygen", "-key-out", keyPath}, bytes.NewReader(bytes.Repeat([]byte{5}, 32)), &bytes.Buffer{}); err == nil {
		t.Fatal("an existing seed was overwritten")
	}

	socket := filepath.Join(privateDir(t, 0o750), "sign.sock")
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() {
		done <- run(ctx, []string{"serve", "-key", keyPath, "-socket", socket, "-allow-uid", strconv.Itoa(os.Geteuid())}, nil, &bytes.Buffer{})
	}()
	client, err := signerapi.NewClient(socket, public, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	message := []byte(canon.DomainContactDescriptor + "descriptor")
	var signature []byte
	for deadline := time.Now().Add(5 * time.Second); time.Now().Before(deadline); time.Sleep(10 * time.Millisecond) {
		if signature, err = client.Sign(nil, message, crypto.Hash(0)); err == nil {
			break
		}
	}
	if err != nil || !ed25519.Verify(public, message, signature) {
		t.Fatalf("served signature: %v", err)
	}
	if _, err := client.Sign(nil, []byte("not an Endpoint preimage"), crypto.Hash(0)); err == nil {
		t.Fatal("the signer signed a message outside the Endpoint domains")
	}
	cancel()
	if err := <-done; err != nil {
		t.Fatalf("serve: %v", err)
	}
	if _, err := os.Lstat(socket); err == nil {
		t.Fatal("the socket outlived the server")
	}
}

func TestServeRefusals(t *testing.T) {
	keys := privateDir(t, 0o700)
	keyPath := filepath.Join(keys, "endpoint.seed")
	if err := os.WriteFile(keyPath, bytes.Repeat([]byte{6}, 32), 0o644); err != nil {
		t.Fatal(err)
	}
	socket := filepath.Join(privateDir(t, 0o750), "sign.sock")
	cases := map[string][]string{
		"readable seed":   {"serve", "-key", keyPath, "-socket", socket, "-allow-uid", "0"},
		"no admitted uid": {"serve", "-key", keyPath, "-socket", socket},
		"named user":      {"serve", "-key", keyPath, "-socket", socket, "-allow-uid", "daemon"},
		"unknown command": {"sign"},
	}
	for name, args := range cases {
		if err := run(context.Background(), args, nil, &bytes.Buffer{}); err == nil {
			t.Fatalf("%s: accepted", name)
		}
	}
	short := filepath.Join(keys, "short.seed")
	if err := os.WriteFile(short, []byte{1, 2, 3}, 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := readSeed(short); err == nil {
		t.Fatal("a short seed was accepted")
	}
}
