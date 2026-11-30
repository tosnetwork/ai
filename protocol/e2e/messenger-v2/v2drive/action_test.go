package main

import (
	"bytes"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"google.golang.org/protobuf/encoding/protojson"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
)

func TestActionPayloadChoosesExactlyOneSource(t *testing.T) {
	_, delegation, _ := writeOwnerFiles(t, "action")
	for _, bad := range []struct{ kind, policy, delegation, digest string }{
		{"update-policy", "", "", ""},
		{"update-policy", "/x", delegation, ""},
		{"withdraw", "", "", "sha256:00"},
		{"withdraw", "", delegation, "sha256:" + strings.Repeat("0", 64)},
		{"delegate", "", "", "sha256:" + strings.Repeat("0", 64)},
		{"show", "", "", ""},
		{"other", "", "", ""},
	} {
		if _, err := actionPayload(bad.kind, bad.policy, bad.delegation, bad.digest, 0); err == nil {
			t.Fatalf("accepted %+v", bad)
		}
	}
	for _, kind := range []string{"withdraw", "delegate"} {
		set, err := actionPayload(kind, "", delegation, "", 0)
		if err != nil {
			t.Fatal(kind, err)
		}
		a := &nativev1.NativeActionV1{}
		set(a)
		if a.Payload == nil {
			t.Fatal(kind, "no payload")
		}
	}
	for _, kind := range []string{"withdraw", "delegate"} {
		set, err := actionPayload(kind, "", "", "sha256:"+strings.Repeat("a", 64), 2)
		if err != nil {
			t.Fatal(kind, err)
		}
		a := &nativev1.NativeActionV1{}
		set(a)
		epoch := a.GetDelegateAgent().GetAuthorizationEpoch() + a.GetWithdrawAgentDelegation().GetAuthorizationEpoch()
		if epoch != 2 {
			t.Fatal(kind, "explicit epoch not carried", epoch)
		}
	}
}

func TestSubmitRefusesWithoutTokenOrSignatures(t *testing.T) {
	dir := t.TempDir()
	unsigned := filepath.Join(dir, "unsigned.json")
	raw, err := protojson.Marshal(&nativev1.SignedNativeActionV1{Action: &nativev1.NativeActionV1{TargetObjectId: testAgent()}})
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(unsigned, raw, 0o600); err != nil {
		t.Fatal(err)
	}
	t.Setenv("TOS_SERVICE_RELAY_TOKEN", "")
	var out bytes.Buffer
	if err := submit([]string{"-signed", unsigned, "-gateway", "http://127.0.0.1:1", "-insecure"}, &out); err == nil || !strings.Contains(err.Error(), "TOS_SERVICE_RELAY_TOKEN") {
		t.Fatal("submitted without a token", err)
	}
	t.Setenv("TOS_SERVICE_RELAY_TOKEN", "test-token")
	if err := submit([]string{"-signed", unsigned, "-gateway", "http://127.0.0.1:1", "-insecure"}, &out); err == nil || !strings.Contains(err.Error(), "not a signed") {
		t.Fatal("submitted an unsigned action", err)
	}
	if bytes.Contains(out.Bytes(), []byte("test-token")) {
		t.Fatal("printed the token")
	}
}

// The gateway URL follows the relay rule of the other subcommands: a numeric
// IPv4 loopback base URL with a port; plaintext only with -insecure.
func TestSubmitRefusesANonLoopbackGateway(t *testing.T) {
	t.Setenv("TOS_SERVICE_RELAY_TOKEN", "test-token")
	signed := filepath.Join(t.TempDir(), "signed.json")
	for _, bad := range []struct {
		url      string
		insecure bool
	}{
		{"http://127.0.0.1:1", false},
		{"https://127.0.0.1:1", true},
		{"http://localhost:1", true},
		{"http://10.0.0.1:1", true},
		{"http://[::1]:1", true},
		{"http://127.0.0.1", true},
		{"http://127.0.0.1:1/path", true},
		{"http://user@127.0.0.1:1", true},
		{"http://127.0.0.1:1?x=1", true},
	} {
		args := []string{"-signed", signed, "-gateway", bad.url}
		if bad.insecure {
			args = append(args, "-insecure")
		}
		var out bytes.Buffer
		if err := submit(args, &out); err == nil || !strings.Contains(err.Error(), "-gateway") {
			t.Fatal("accepted gateway", bad.url, bad.insecure, err)
		}
	}
	if err := loopbackGateway("https://127.0.0.1:18890", false); err != nil {
		t.Fatal(err)
	}
	if err := loopbackGateway("http://127.0.0.1:18890/", true); err != nil {
		t.Fatal(err)
	}
}

// A signed action is submitted only for a code-pinned approved test network,
// as the builder requires of its transport config.
func TestSubmitRefusesAnUnapprovedNetwork(t *testing.T) {
	t.Setenv("TOS_SERVICE_RELAY_TOKEN", "test-token")
	approved := &nativev1.NetworkDomain{NetworkId: "tos:global-id:3",
		GenesisRootHash: "sha256:65735247a371030abe811aeac0afe357301ce90e161450d26f88b4beb5b4c366",
		GenesisFileHash: "sha256:c3860fe196a2a1b5e4e74a9cf9448624a353ce68a8c4c5f6413347586d688769"}
	if err := approvedActionNetwork(approved); err != nil {
		t.Fatal("the local test network is refused", err)
	}
	other := &nativev1.NetworkDomain{NetworkId: "tos:global-id:3", GenesisRootHash: "sha256:" + strings.Repeat("1", 64),
		GenesisFileHash: approved.GenesisFileHash}
	unlabelled := &nativev1.NetworkDomain{NetworkId: approved.NetworkId,
		GenesisRootHash: strings.TrimPrefix(approved.GenesisRootHash, "sha256:"), GenesisFileHash: approved.GenesisFileHash}
	for name, network := range map[string]*nativev1.NetworkDomain{"other genesis": other, "unlabelled": unlabelled, "none": nil} {
		path := filepath.Join(t.TempDir(), "signed.json")
		raw, err := protojson.Marshal(&nativev1.SignedNativeActionV1{
			Action:              &nativev1.NativeActionV1{TargetObjectId: testAgent(), Network: network},
			AuthoritySignatures: []*nativev1.SignatureV1{{KeyId: "mldsa44:" + strings.Repeat("0", 64)}}})
		if err != nil {
			t.Fatal(err)
		}
		if err := os.WriteFile(path, raw, 0o600); err != nil {
			t.Fatal(err)
		}
		var out bytes.Buffer
		err = submit([]string{"-signed", path, "-gateway", "http://127.0.0.1:1", "-insecure"}, &out)
		if err == nil || strings.Contains(err.Error(), "gateway refused") || strings.Contains(err.Error(), "does not review") {
			t.Fatal(name, "network not refused before submission", err)
		}
	}
}
