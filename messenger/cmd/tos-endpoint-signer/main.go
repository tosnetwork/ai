// Command tos-endpoint-signer holds a Messaging Endpoint Ed25519 key outside
// the Messenger daemon and signs for it over the pkg/signerapi socket.
//
//	tos-endpoint-signer keygen -key-out FILE
//	tos-endpoint-signer serve -key FILE -socket PATH -allow-uid UID[,UID...]
//
// Run it as its own account. The key file is a 32-byte seed, mode 0600,
// owned by that account; the daemon receives only the socket path and, from
// the finalized delegation, the public key. This is a software signer for
// test networks: the seed is a file. Production custody replaces it with a
// hardware or separately custodied signer that serves the same socket.
package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"fmt"
	"io"
	"os"
	"os/signal"
	"strconv"
	"strings"
	"syscall"

	"github.com/tosnetwork/ai/messenger/internal/osguard"
	"github.com/tosnetwork/ai/messenger/internal/securefile"
	"github.com/tosnetwork/ai/messenger/pkg/signerapi"
)

func main() {
	ctx, stop := signal.NotifyContext(context.Background(), os.Interrupt, syscall.SIGTERM)
	defer stop()
	if err := run(ctx, os.Args[1:], rand.Reader, os.Stdout); err != nil && !errors.Is(err, flag.ErrHelp) {
		fmt.Fprintln(os.Stderr, "tos-endpoint-signer:", err)
		os.Exit(1)
	}
}

func run(ctx context.Context, args []string, random io.Reader, output io.Writer) error {
	if len(args) == 0 {
		return errors.New("usage: tos-endpoint-signer <keygen|serve> ...")
	}
	switch args[0] {
	case "keygen":
		return keygen(args[1:], random, output)
	case "serve":
		return serve(ctx, args[1:], output)
	default:
		return errors.New("usage: tos-endpoint-signer <keygen|serve> ...")
	}
}

// keygen writes a new seed and prints the Endpoint public key, the value
// tos-messenger-provision endpoint-delegate takes.
func keygen(args []string, random io.Reader, output io.Writer) error {
	set := flag.NewFlagSet("keygen", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	path := set.String("key-out", "", "new seed file, mode 0600, in a directory only this account can open")
	if err := set.Parse(args); err != nil || set.NArg() != 0 || *path == "" {
		return errors.New("usage: keygen -key-out FILE")
	}
	if err := securefile.CheckNew(*path); err != nil {
		return err
	}
	seed := make([]byte, ed25519.SeedSize)
	defer clear(seed)
	if _, err := io.ReadFull(random, seed); err != nil {
		return errors.New("endpoint key entropy unavailable")
	}
	key := ed25519.NewKeyFromSeed(seed)
	defer clear(key)
	if err := securefile.WriteNew(*path, seed); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(struct {
		EndpointPublicKey string `json:"endpoint_public_key"`
	}{hex.EncodeToString(key.Public().(ed25519.PublicKey))})
}

func serve(ctx context.Context, args []string, output io.Writer) error {
	set := flag.NewFlagSet("serve", flag.ContinueOnError)
	set.SetOutput(io.Discard)
	keyPath := set.String("key", "", "seed file written by keygen")
	socket := set.String("socket", "", "signer socket in an existing directory owned by this account")
	allow := set.String("allow-uid", "", "comma-separated numeric users the signer answers, normally the daemon's")
	timeout := set.Duration("timeout", signerapi.DefaultTimeout, "per-connection deadline, 1s..1m")
	if err := set.Parse(args); err != nil || set.NArg() != 0 || *keyPath == "" || *socket == "" || *allow == "" {
		return errors.New("usage: serve -key FILE -socket PATH -allow-uid UID[,UID...]")
	}
	uids, err := parseUIDs(*allow)
	if err != nil {
		return err
	}
	authorize, err := signerapi.AllowUIDs(uids...)
	if err != nil {
		return err
	}
	key, err := readSeed(*keyPath)
	if err != nil {
		return err
	}
	server, err := signerapi.NewServer(key, authorize, *timeout)
	clear(key)
	if err != nil {
		return err
	}
	defer server.Close()
	listener, err := signerapi.Listen(*socket)
	if err != nil {
		return err
	}
	if _, err := fmt.Fprintf(output, "endpoint_public_key=%s socket=%s\n", hex.EncodeToString(server.Public()), *socket); err != nil {
		_ = listener.Close()
		return err
	}
	defer os.Remove(*socket)
	return server.Serve(ctx, listener)
}

func parseUIDs(text string) ([]uint32, error) {
	var uids []uint32
	for _, part := range strings.Split(text, ",") {
		value, err := strconv.ParseUint(part, 10, 32)
		if err != nil || strconv.FormatUint(value, 10) != part {
			return nil, errors.New("-allow-uid must list numeric users")
		}
		uids = append(uids, uint32(value))
	}
	return uids, nil
}

// readSeed reads a 32-byte seed from a regular file this account owns with
// mode 0600: the same check tos-messenger-owner applies to its key.
func readSeed(path string) (ed25519.PrivateKey, error) {
	raw, info, err := securefile.ReadBoundedRegularInfo(path, ed25519.SeedSize)
	if err != nil {
		return nil, err
	}
	defer clear(raw)
	if !osguard.CurrentUserOwns(info) || info.Mode().Perm() != 0o600 {
		return nil, errors.New("the endpoint key must be owned by this account with mode 0600")
	}
	if len(raw) != ed25519.SeedSize {
		return nil, errors.New("the endpoint key must be a 32-byte seed")
	}
	return ed25519.NewKeyFromSeed(raw), nil
}
