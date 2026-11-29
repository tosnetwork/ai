package signerapi

import (
	"bufio"
	"bytes"
	"context"
	"crypto"
	"crypto/ed25519"
	"encoding/json"
	"net"
	"os"
	"path/filepath"
	"testing"
	"time"

	"github.com/tosnetwork/ai/messenger/internal/localwire"
)

func socketDir(t *testing.T) string {
	t.Helper()
	// Unix socket paths are short; t.TempDir can exceed the limit.
	directory, err := os.MkdirTemp("", "signer")
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = os.RemoveAll(directory) })
	if err := os.Chmod(directory, 0o750); err != nil {
		t.Fatal(err)
	}
	return directory
}

func startServer(t *testing.T, key ed25519.PrivateKey, authorize func(net.Conn) error) string {
	t.Helper()
	server, err := NewServer(key, authorize, time.Second)
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(socketDir(t), "sign.sock")
	listener, err := Listen(path)
	if err != nil {
		t.Fatal(err)
	}
	ctx, cancel := context.WithCancel(context.Background())
	done := make(chan error, 1)
	go func() { done <- server.Serve(ctx, listener) }()
	t.Cleanup(func() {
		cancel()
		if err := <-done; err != nil {
			t.Errorf("serve: %v", err)
		}
	})
	return path
}

func admitAll(net.Conn) error { return nil }

// The daemon's own client signs through the server and verifies the result
// under the pinned key.
func TestServerSignsForTheClient(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x71}, ed25519.SeedSize))
	self, err := AllowUIDs(uint32(os.Geteuid()))
	if err != nil {
		t.Skip("peer credentials are unavailable on this platform")
	}
	path := startServer(t, key, self)
	info, err := os.Lstat(path)
	if err != nil || info.Mode().Perm() != 0o660 {
		t.Fatalf("socket mode: %v %v", info, err)
	}
	client, err := NewClient(path, key.Public().(ed25519.PublicKey), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	message := []byte("domain-separated Endpoint signing preimage")
	signature, err := client.Sign(nil, message, crypto.Hash(0))
	if err != nil || !ed25519.Verify(key.Public().(ed25519.PublicKey), message, signature) {
		t.Fatalf("signature: %v", err)
	}
}

// A user the server does not admit gets no signature.
func TestServerRefusesAnUnadmittedUser(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x72}, ed25519.SeedSize))
	other, err := AllowUIDs(uint32(os.Geteuid()) + 1)
	if err != nil {
		t.Skip("peer credentials are unavailable on this platform")
	}
	path := startServer(t, key, other)
	client, err := NewClient(path, key.Public().(ed25519.PublicKey), time.Second)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := client.Sign(nil, []byte("message"), crypto.Hash(0)); err == nil {
		t.Fatal("an unadmitted user was signed for")
	}
}

func rawExchange(t *testing.T, path string, body []byte) response {
	t.Helper()
	connection, err := net.Dial("unix", path)
	if err != nil {
		t.Fatal(err)
	}
	defer connection.Close()
	if err := localwire.WriteFrame(connection, body, MaxFrameBytes); err != nil {
		t.Fatal(err)
	}
	raw, err := localwire.ReadFrame(bufio.NewReader(connection), MaxFrameBytes)
	if err != nil {
		t.Fatal(err)
	}
	answer, err := decodeResponse(raw)
	if err != nil {
		t.Fatalf("the server's answer is not a strict response: %v", err)
	}
	return answer
}

func TestServerRefusesMalformedRequests(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x73}, ed25519.SeedSize))
	path := startServer(t, key, admitAll)
	valid, _ := json.Marshal(request{Schema: RequestSchema, Message: []byte("m")})
	cases := map[string][]byte{
		"trailing JSON":  append(append([]byte(nil), valid...), []byte("{}")...),
		"other schema":   bytes.Replace(valid, []byte(RequestSchema), []byte("tos.messaging.endpoint-sign-request.v2"), 1),
		"unknown field":  []byte(`{"schema":"tos.messaging.endpoint-sign-request.v1","message_base64":"bQ==","hash":"sha256"}`),
		"empty message":  []byte(`{"schema":"tos.messaging.endpoint-sign-request.v1","message_base64":""}`),
		"not JSON":       []byte("sign this"),
		"oversized body": mustRequest(t, bytes.Repeat([]byte{1}, MaxFrameBytes/2+1)),
	}
	for name, body := range cases {
		if answer := rawExchange(t, path, body); answer.OK || len(answer.Signature) != 0 {
			t.Fatalf("%s: signed", name)
		}
	}
	if answer := rawExchange(t, path, valid); !answer.OK || !ed25519.Verify(key.Public().(ed25519.PublicKey), []byte("m"), answer.Signature) {
		t.Fatal("the valid control request was not signed")
	}
}

func TestServerConstructionAndSocketChecks(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{0x74}, ed25519.SeedSize))
	if _, err := NewServer(key, nil, time.Second); err == nil {
		t.Fatal("a server without peer authorization was built")
	}
	broken := append(ed25519.PrivateKey(nil), key...)
	broken[40] ^= 1
	if _, err := NewServer(broken, admitAll, time.Second); err == nil {
		t.Fatal("a key with an inconsistent public half was accepted")
	}
	if _, err := AllowUIDs(); err == nil {
		t.Fatal("an empty admitted-user list was accepted")
	}
	open := socketDir(t)
	if err := os.Chmod(open, 0o777); err != nil {
		t.Fatal(err)
	}
	if _, err := Listen(filepath.Join(open, "sign.sock")); err == nil {
		t.Fatal("a socket was created in a world-writable directory")
	}
	if _, err := Listen("relative.sock"); err == nil {
		t.Fatal("a relative socket path was accepted")
	}
	path := startServer(t, key, admitAll)
	if _, err := Listen(path); err == nil {
		t.Fatal("a live signer socket was displaced")
	}
}

func mustRequest(t *testing.T, message []byte) []byte {
	t.Helper()
	raw, err := json.Marshal(request{Schema: RequestSchema, Message: message})
	if err != nil {
		t.Fatal(err)
	}
	return raw
}
