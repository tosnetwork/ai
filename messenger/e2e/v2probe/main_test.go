package main

import (
	"bytes"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/json"
	"strings"
	"testing"

	"github.com/tosnetwork/ai/messenger/pkg/localapi"
	"github.com/tosnetwork/ai/protocol/pkg/nativecore"
)

func TestCatalogUsesProductionAuthorityAndInterfaces(t *testing.T) {
	var out bytes.Buffer
	if err := run(nil, bytes.NewReader(nil), &out); err != nil {
		t.Fatal(err)
	}
	var c catalog
	if err := json.Unmarshal(out.Bytes(), &c); err != nil {
		t.Fatal(err)
	}
	if c.Schema != localapi.RequestSchema || len(c.Tools) != 5 || c.Registry != nativecore.RegistryV2CodeHash {
		t.Fatalf("bad catalog: %+v", c)
	}
	for _, op := range c.Owner {
		if !localapi.Deciding(op) || localapi.Permits(localapi.PrincipalRuntime, op) {
			t.Fatalf("owner operation on runtime: %s", op)
		}
	}
}
func TestProbeRefusesUnknownAndOwnerRequestsBeforeConnecting(t *testing.T) {
	for _, raw := range []string{`{}`, `{"schema":"bogus","op":"inbox.pending"}`, `{"schema":"tos.messaging.local-request.v15","op":"inbox.pending","extra":true}`, `{"schema":"tos.messaging.local-request.v15","op":"rooms.create"}`} {
		if _, err := request([]byte(raw)); err == nil {
			t.Fatalf("accepted %s", raw)
		}
	}
	if err := run([]string{"-socket", "/unreachable"}, bytes.NewReader(nil), &bytes.Buffer{}); err == nil {
		t.Fatal("catalog must refuse socket")
	}
}

func TestValidOwnerDecisionCannotUseRuntimeProbe(t *testing.T) {
	_, key, err := ed25519.GenerateKey(rand.Reader)
	if err != nil {
		t.Fatal(err)
	}
	r := localapi.Request{Schema: localapi.RequestSchema, Op: localapi.OpCreateRoom, RoomID: "room_" + strings.Repeat("1", 64), Challenge: strings.Repeat("2", 64)}
	r.OwnerSignature, err = localapi.SignDecision(r, r.Challenge, key)
	if err != nil {
		t.Fatal(err)
	}
	raw, err := json.Marshal(r)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := localapi.DecodeRequest(raw); err != nil {
		t.Fatalf("fixture not a valid owner request: %v", err)
	}
	if _, err := request(raw); err == nil || !strings.Contains(err.Error(), "runtime probe refuses owner") {
		t.Fatalf("owner decision reached client: %v", err)
	}
}
