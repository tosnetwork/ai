package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"testing"
)

func privateDir(t *testing.T) string {
	t.Helper()
	directory := t.TempDir()
	if err := os.Chmod(directory, 0o700); err != nil {
		t.Fatal(err)
	}
	return directory
}

// The key keygen writes is exactly the key sign reads, and only its public
// half is printed.
func TestOwnerKeygenWritesTheKeySignReads(t *testing.T) {
	path := filepath.Join(privateDir(t), "owner.key")
	var output bytes.Buffer
	if err := keygenCommand([]string{"-key-out", path}, bytes.NewReader(bytes.Repeat([]byte{9}, 32)), &output); err != nil {
		t.Fatal(err)
	}
	var printed struct {
		OwnerPublicKey string `json:"owner_public_key"`
	}
	if err := json.Unmarshal(output.Bytes(), &printed); err != nil {
		t.Fatal(err)
	}
	key, err := readPrivateKey(path)
	if err != nil {
		t.Fatalf("sign cannot read the generated key: %v", err)
	}
	if printed.OwnerPublicKey != hex.EncodeToString(key.Public().(ed25519.PublicKey)) {
		t.Fatal("the printed public key is not the key's")
	}
	if bytes.Contains(output.Bytes(), []byte(hex.EncodeToString(key.Seed()))) {
		t.Fatal("keygen printed private key material")
	}
	info, err := os.Stat(path)
	if err != nil || info.Mode().Perm() != 0o600 {
		t.Fatalf("owner key mode: %v %v", info, err)
	}
}

func TestOwnerKeygenRefusals(t *testing.T) {
	directory := privateDir(t)
	existing := filepath.Join(directory, "owner.key")
	if err := os.WriteFile(existing, []byte("keep"), 0o600); err != nil {
		t.Fatal(err)
	}
	entropy := func() *bytes.Reader { return bytes.NewReader(bytes.Repeat([]byte{9}, 32)) }
	if err := keygenCommand([]string{"-key-out", existing}, entropy(), &bytes.Buffer{}); err == nil {
		t.Fatal("an existing key file was overwritten")
	}
	if raw, _ := os.ReadFile(existing); string(raw) != "keep" {
		t.Fatal("the existing key file changed")
	}
	shared := t.TempDir()
	if err := os.Chmod(shared, 0o750); err != nil {
		t.Fatal(err)
	}
	if err := keygenCommand([]string{"-key-out", filepath.Join(shared, "owner.key")}, entropy(), &bytes.Buffer{}); err == nil {
		t.Fatal("a key was written into a directory its group can read")
	}
	if err := keygenCommand(nil, entropy(), &bytes.Buffer{}); err == nil {
		t.Fatal("keygen ran without an output path")
	}
	if err := keygenCommand([]string{"-key-out", filepath.Join(directory, "short.key")}, bytes.NewReader([]byte{1}), &bytes.Buffer{}); err == nil {
		t.Fatal("keygen accepted short entropy")
	}
	if _, err := os.Lstat(filepath.Join(directory, "short.key")); err == nil {
		t.Fatal("a failed keygen left a file")
	}
}
