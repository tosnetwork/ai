package main

import (
	"bytes"
	"crypto/ed25519"
	"encoding/hex"
	"encoding/json"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"github.com/tosnetwork/ai/messenger/pkg/localapi"
)

// A v1 envelope was prepared against the request layout that still signed
// mandate fields. It is refused rather than signed against the v2 preimage,
// even when its signing bytes match the current request.
func TestRetiredV1EnvelopeIsRefused(t *testing.T) {
	request := localapi.Request{
		Schema: localapi.RequestSchema, Op: localapi.OpGrantAction,
		ActionID: "act_" + strings.Repeat("a", 64), Challenge: strings.Repeat("b", 64),
	}
	preimage, err := localapi.DecisionBytes(request, request.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	current := decisionEnvelope{Schema: decisionSchema, Request: request, SigningBytesHex: hex.EncodeToString(preimage)}
	if err := validateEnvelope(current, false); err != nil {
		t.Fatalf("the current envelope was refused: %v", err)
	}
	retired := current
	retired.Schema = "tos.messaging.owner-decision.v1"
	err = validateEnvelope(retired, false)
	if err == nil || !strings.Contains(err.Error(), "unsupported owner decision") {
		t.Fatalf("a v1 owner envelope was not refused as unsupported: %v", err)
	}
}

func TestOfflineSignProducesBoundDecision(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	request := localapi.Request{
		Schema: localapi.RequestSchema, Op: localapi.OpGrantAction,
		ActionID: "act_" + strings.Repeat("a", 64), Challenge: strings.Repeat("b", 64),
	}
	preimage, err := localapi.DecisionBytes(request, request.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	envelope := decisionEnvelope{Schema: decisionSchema, Request: request, SigningBytesHex: hex.EncodeToString(preimage)}
	directory := t.TempDir()
	decisionPath := filepath.Join(directory, "decision.json")
	keyPath := filepath.Join(directory, "owner.key")
	raw, _ := json.Marshal(envelope)
	if err := os.WriteFile(decisionPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := run([]string{"sign", "-key", keyPath, "-decision", decisionPath}, nil, &output); err != nil {
		t.Fatal(err)
	}
	var signed decisionEnvelope
	if err := json.Unmarshal(output.Bytes(), &signed); err != nil {
		t.Fatal(err)
	}
	signature, err := hex.DecodeString(signed.Request.OwnerSignature)
	if err != nil || !ed25519.Verify(key.Public().(ed25519.PublicKey), preimage, signature) {
		t.Fatal("offline signature does not authorize the exact decision")
	}
}

func TestOfflineSignRejectsLooseKeyAndTamperedDecision(t *testing.T) {
	directory := t.TempDir()
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{9}, ed25519.SeedSize))
	keyPath := filepath.Join(directory, "owner.key")
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readPrivateKey(keyPath); err == nil {
		t.Fatal("world-readable owner key accepted")
	}
	envelope := decisionEnvelope{
		Schema:          decisionSchema,
		Request:         localapi.Request{Op: localapi.OpDenyAction, ActionID: "act_" + strings.Repeat("c", 64), Challenge: strings.Repeat("d", 64), Reason: "no"},
		SigningBytesHex: "00",
	}
	if err := validateEnvelope(envelope, false); err == nil {
		t.Fatal("tampered signing preimage accepted")
	}
}

// The invite token is read only from a private file or standard input, never
// from the command line.
func TestInviteTokenComesFromAPrivateFileOrStdin(t *testing.T) {
	directory := t.TempDir()
	token := "invite_" + strings.Repeat("A", 43)
	private := filepath.Join(directory, "token")
	if err := os.WriteFile(private, []byte(token+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	if read, err := readToken(private, nil); err != nil || read != token {
		t.Fatalf("private token file: %q %v", read, err)
	}
	loose := filepath.Join(directory, "loose")
	if err := os.WriteFile(loose, []byte(token), 0o644); err != nil {
		t.Fatal(err)
	}
	if _, err := readToken(loose, nil); err == nil {
		t.Fatal("a world-readable token file was accepted")
	}
	if read, err := readToken("-", strings.NewReader(token+"\n")); err != nil || read != token {
		t.Fatalf("token on standard input: %q %v", read, err)
	}
	for _, bad := range []string{"", "two\nlines", strings.Repeat("x", maxTokenBytes+1)} {
		if _, err := readToken("-", strings.NewReader(bad)); err == nil {
			t.Fatalf("token %q accepted", bad)
		}
	}
	if err := run([]string{"-socket", "/nonexistent.sock", "prepare-present-invite", "-recipient", "agent_" + strings.Repeat("a", 64),
		"-token", token, "-expires-at", "1900000000"}, nil, &bytes.Buffer{}); err == nil {
		t.Fatal("a token on the command line was accepted")
	}
}

// An owner admission or refusal of a held inbound Event is an offline-signed
// decision like a grant, and a malformed Event identifier or unknown refusal
// code is refused before any challenge is requested.
func TestAdmissionDecisionsSignOfflineAndCheckTheirEvent(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{5}, ed25519.SeedSize))
	event := "evt_" + strings.Repeat("e", 64)
	for _, request := range []localapi.Request{
		{Schema: localapi.RequestSchema, Op: localapi.OpAdmit, EventID: event, Challenge: strings.Repeat("b", 64)},
		{Schema: localapi.RequestSchema, Op: localapi.OpRefuse, EventID: event, Challenge: strings.Repeat("c", 64)},
	} {
		preimage, err := localapi.DecisionBytes(request, request.Challenge)
		if err != nil {
			t.Fatal(err)
		}
		directory := t.TempDir()
		decisionPath := filepath.Join(directory, "decision.json")
		keyPath := filepath.Join(directory, "owner.key")
		raw, _ := json.Marshal(decisionEnvelope{Schema: decisionSchema, Request: request, SigningBytesHex: hex.EncodeToString(preimage)})
		if err := os.WriteFile(decisionPath, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
			t.Fatal(err)
		}
		var output bytes.Buffer
		if err := run([]string{"sign", "-key", keyPath, "-decision", decisionPath}, nil, &output); err != nil {
			t.Fatalf("%s: %v", request.Op, err)
		}
		var signed decisionEnvelope
		if err := json.Unmarshal(output.Bytes(), &signed); err != nil || validateEnvelope(signed, true) != nil {
			t.Fatalf("%s: signed decision is not a valid envelope: %v", request.Op, err)
		}
		signature, err := hex.DecodeString(signed.Request.OwnerSignature)
		if err != nil || !ed25519.Verify(key.Public().(ed25519.PublicKey), preimage, signature) {
			t.Fatalf("%s: the signature does not authorize the exact decision", request.Op)
		}
	}
	socket := filepath.Join(t.TempDir(), "absent.sock")
	for _, args := range [][]string{
		{"prepare-admit"},
		{"prepare-admit", "evt_short"},
		{"prepare-admit", event, "extra"},
		{"prepare-refuse", "evt_" + strings.Repeat("E", 64)},
		{"prepare-refuse", "-code", "not-a-code", event},
		{"awaiting", "extra"},
	} {
		err := run(append([]string{"-socket", socket}, args...), nil, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("%v: expected a usage refusal before any socket call, got %v", args, err)
		}
	}
}

// A contacts.add decision signs offline like every owner decision, its
// signature cannot be presented as a removal of the same Agent, and the
// command refuses a malformed invocation before any socket call.
func TestAddContactDecisionSignsOfflineAndIsNotARemoval(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{3}, ed25519.SeedSize))
	agent := "agent_" + strings.Repeat("4", 64)
	request := localapi.Request{Schema: localapi.RequestSchema, Op: localapi.OpAddContact, ContactAgentID: agent,
		Challenge: strings.Repeat("d", 64)}
	preimage, err := localapi.DecisionBytes(request, request.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	decisionPath := filepath.Join(directory, "decision.json")
	keyPath := filepath.Join(directory, "owner.key")
	raw, _ := json.Marshal(decisionEnvelope{Schema: decisionSchema, Request: request, SigningBytesHex: hex.EncodeToString(preimage)})
	if err := os.WriteFile(decisionPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	var output bytes.Buffer
	if err := run([]string{"sign", "-key", keyPath, "-decision", decisionPath}, nil, &output); err != nil {
		t.Fatal(err)
	}
	var signed decisionEnvelope
	if err := json.Unmarshal(output.Bytes(), &signed); err != nil || validateEnvelope(signed, true) != nil {
		t.Fatalf("signed decision is not a valid envelope: %v", err)
	}
	signature, err := hex.DecodeString(signed.Request.OwnerSignature)
	if err != nil || !ed25519.Verify(key.Public().(ed25519.PublicKey), preimage, signature) {
		t.Fatal("the signature does not authorize the exact decision")
	}
	removal := request
	removal.Op = localapi.OpRemoveContact
	removalPreimage, err := localapi.DecisionBytes(removal, removal.Challenge)
	if err != nil || ed25519.Verify(key.Public().(ed25519.PublicKey), removalPreimage, signature) {
		t.Fatal("an add signature also authorizes a removal", err)
	}
	socket := filepath.Join(t.TempDir(), "absent.sock")
	for _, args := range [][]string{
		{"prepare-add-contact"},
		{"prepare-add-contact", "-agent", agent, "extra"},
	} {
		err := run(append([]string{"-socket", socket}, args...), nil, &bytes.Buffer{})
		if err == nil || !strings.Contains(err.Error(), "usage:") {
			t.Fatalf("%v: expected a usage refusal before any socket call, got %v", args, err)
		}
	}
}

// -out writes a new mode-0600 file and refuses to overwrite one.
func TestOutputFileIsPrivateAndNew(t *testing.T) {
	key := ed25519.NewKeyFromSeed(bytes.Repeat([]byte{7}, ed25519.SeedSize))
	request := localapi.Request{Schema: localapi.RequestSchema, Op: localapi.OpGrantAction,
		ActionID: "act_" + strings.Repeat("a", 64), Challenge: strings.Repeat("b", 64)}
	preimage, err := localapi.DecisionBytes(request, request.Challenge)
	if err != nil {
		t.Fatal(err)
	}
	directory := t.TempDir()
	decisionPath := filepath.Join(directory, "decision.json")
	keyPath := filepath.Join(directory, "owner.key")
	raw, _ := json.Marshal(decisionEnvelope{Schema: decisionSchema, Request: request, SigningBytesHex: hex.EncodeToString(preimage)})
	if err := os.WriteFile(decisionPath, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(keyPath, []byte(hex.EncodeToString(key)+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	signedPath := filepath.Join(directory, "signed.json")
	var stdout bytes.Buffer
	if err := run([]string{"-out", signedPath, "sign", "-key", keyPath, "-decision", decisionPath}, nil, &stdout); err != nil {
		t.Fatal(err)
	}
	info, err := os.Stat(signedPath)
	if err != nil || info.Mode().Perm() != 0o600 || stdout.Len() != 0 {
		t.Fatalf("signed output: %v %v stdout=%d", info, err, stdout.Len())
	}
	if err := run([]string{"-out", signedPath, "sign", "-key", keyPath, "-decision", decisionPath}, nil, &stdout); err == nil {
		t.Fatal("an existing output file was overwritten")
	}
	failed := filepath.Join(directory, "failed.json")
	if err := run([]string{"-out", failed, "sign", "-key", keyPath, "-decision", signedPath}, nil, &stdout); err == nil {
		t.Fatal("signing a signed decision succeeded")
	}
	if _, err := os.Stat(failed); !os.IsNotExist(err) {
		t.Fatal("a failed command left its output file")
	}
}
