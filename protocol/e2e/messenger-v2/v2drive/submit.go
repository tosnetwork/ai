package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/nativeclient"
	"github.com/tosnetwork/ai/protocol/pkg/nativewallet"
)

// submit sends one signed action (the JSON `tos-service-wallet --action`
// writes) to the Native RPC gateway, the same SubmitNativeAction path the
// wallet's transport-delegate uses. The bearer token comes from
// TOS_SERVICE_RELAY_TOKEN in the environment, never from an argument. It
// prints the gateway's answer without the token; success here is relay
// acceptance only, never finalization, which the caller reads separately.
func submit(args []string, stdout io.Writer) error {
	set := flag.NewFlagSet("submit", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	path := set.String("signed", "", "absolute path of the SignedNativeActionV1 JSON")
	gateway := set.String("gateway", "", "Native RPC gateway base URL (numeric loopback)")
	insecure := set.Bool("insecure", false, "plaintext loopback gateway (test networks only)")
	timeout := set.Duration("timeout", time.Minute, "submission deadline")
	if err := set.Parse(args); err != nil {
		return err
	}
	if set.NArg() != 0 || !filepath.IsAbs(*path) || filepath.Clean(*path) != *path {
		return errors.New("submit needs an absolute -signed path")
	}
	token := os.Getenv("TOS_SERVICE_RELAY_TOKEN")
	if token == "" {
		return errors.New("TOS_SERVICE_RELAY_TOKEN is not set")
	}
	raw, err := readBounded(*path, 1<<20)
	if err != nil {
		return err
	}
	var signed nativev1.SignedNativeActionV1
	if err := (protojson.UnmarshalOptions{}).Unmarshal(raw, &signed); err != nil || signed.Action == nil || len(signed.AuthoritySignatures) == 0 {
		return errors.New("not a signed NativeActionV1 submission")
	}
	client, err := nativeclient.New(nativeclient.Config{BaseURL: *gateway, BearerToken: token, Insecure: *insecure})
	if err != nil {
		return err
	}
	defer client.Close()
	ctx, cancel := context.WithTimeout(context.Background(), *timeout)
	defer cancel()
	_, built, err := nativewallet.ReviewAction(signed.Action)
	if err != nil {
		return fmt.Errorf("action does not review: %w", err)
	}
	// The same request identity the wallet's transport issuer uses: one
	// idempotency key per action, so a resubmission is deduplicated.
	requestID := "pr15-" + strings.TrimPrefix(built.HashString, "sha256:")
	deadline, _ := ctx.Deadline()
	response, err := client.SubmitNativeAction(ctx, &nativev1.SubmitNativeActionRequest{Submission: &signed,
		Context: &nativev1.RequestContext{RequestId: requestID, IdempotencyKey: requestID, CallerId: signed.Action.TargetObjectId, DeadlineUnixMillis: deadline.UnixMilli()}})
	if err != nil {
		return fmt.Errorf("gateway refused: %w", err)
	}
	return json.NewEncoder(stdout).Encode(map[string]any{"action_hash": response.GetActionHash(), "relay_accepted": response.GetRelayAccepted()})
}
