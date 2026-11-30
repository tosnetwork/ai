package main

import (
	"context"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"net/netip"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"time"

	"google.golang.org/protobuf/encoding/protojson"

	nativev1 "github.com/tosnetwork/ai/protocol/gen/tos/service/v1"
	"github.com/tosnetwork/ai/protocol/pkg/agenttransport"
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
	if err := loopbackGateway(*gateway, *insecure); err != nil {
		return err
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
	if err := approvedActionNetwork(signed.Action.GetNetwork()); err != nil {
		return err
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

// loopbackGateway applies the relay URL rule of the other subcommands to the
// gateway: a base URL on a numeric IPv4 loopback address with a port and no
// path, query or credentials; https, or http only with -insecure.
func loopbackGateway(value string, insecure bool) error {
	scheme := "https"
	if insecure {
		scheme = "http"
	}
	u, err := url.Parse(value)
	if err != nil || u.Scheme != scheme || u.User != nil || u.RawQuery != "" || u.Fragment != "" || (u.Path != "" && u.Path != "/") || u.Port() == "" {
		return fmt.Errorf("-gateway must be an %s base URL with a port and no path, query or credentials", scheme)
	}
	ip, err := netip.ParseAddr(u.Hostname())
	if err != nil || !ip.IsLoopback() || !ip.Is4() {
		return errors.New("-gateway must be a numeric IPv4 loopback address")
	}
	return nil
}

// approvedActionNetwork refuses an action whose network is not a code-pinned
// approved test network, as the builder does for its transport config. The
// action carries its genesis hashes labelled "sha256:".
func approvedActionNetwork(network *nativev1.NetworkDomain) error {
	if network == nil {
		return errors.New("the action names no network")
	}
	root, rootLabelled := strings.CutPrefix(network.GenesisRootHash, "sha256:")
	file, fileLabelled := strings.CutPrefix(network.GenesisFileHash, "sha256:")
	if !rootLabelled || !fileLabelled {
		return errors.New("the action's genesis hashes are not sha256-labelled")
	}
	return agenttransport.ValidateApprovedTestNetwork(&nativev1.NetworkDomain{NetworkId: network.NetworkId,
		GenesisRootHash: root, GenesisFileHash: file})
}
