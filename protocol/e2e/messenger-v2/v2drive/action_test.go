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
