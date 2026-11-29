// Command tos-messenger-provision prepares one tos-messengerd installation
// for an existing finalized Registry v2 Agent:
//
//	endpoint-delegate  commit the Messaging Endpoint delegation on chain and
//	                   write its exact bytes (the daemon's delegation_path)
//	device-id          print a fresh device identifier (device_id)
//	adnl-keygen        create the ADNL identity a relay-only delegation
//	                   commits as its route (adnl_id)
//	chat-card          issue the builtin chat lane's key card (card_path)
//
// The Endpoint key itself is made and held by tos-endpoint-signer and the
// owner's decision key by tos-messenger-owner keygen, each under its own
// account. See docs/RUNNING.md, "Provisioning an installation".
package main

import (
	"context"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"syscall"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], os.Stdin, os.Stdout, os.Stderr); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "tos-messenger-provision:", err)
		os.Exit(1)
	}
}

const usage = "usage: tos-messenger-provision <endpoint-delegate|device-id|adnl-keygen|chat-card> ..."

func run(ctx context.Context, args []string, input io.Reader, output, review io.Writer) error {
	if len(args) == 0 {
		return errors.New(usage)
	}
	switch args[0] {
	case "endpoint-delegate":
		return endpointCommand(ctx, args[1:], input, output, review, issueEndpoint)
	case "device-id":
		return deviceIDCommand(args[1:], randomSource, output)
	case "adnl-keygen":
		return adnlKeygenCommand(args[1:], randomSource, output)
	case "chat-card":
		return chatCardCommand(ctx, args[1:], output)
	default:
		return errors.New(usage)
	}
}
