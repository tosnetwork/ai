package main

import (
	"context"
	"crypto/ed25519"
	"crypto/rand"
	"encoding/hex"
	"encoding/json"
	"errors"
	"flag"
	"io"

	"github.com/tosnetwork/ai/messenger/internal/ids"
	"github.com/tosnetwork/ai/messenger/internal/securefile"
	"github.com/tosnetwork/ai/messenger/pkg/daemon"
	"github.com/tosnetwork/tosutils-go/adnl/keys"
	"github.com/tosnetwork/tosutils-go/tl"
)

var randomSource io.Reader = rand.Reader

func commandFlags(name string) *flag.FlagSet {
	set := flag.NewFlagSet(name, flag.ContinueOnError)
	set.SetOutput(io.Discard)
	return set
}

// deviceIDCommand prints a fresh random device identifier. A device ID names
// one device's prekey contributions; it is public and carries no key.
func deviceIDCommand(args []string, random io.Reader, output io.Writer) error {
	set := commandFlags("device-id")
	if err := set.Parse(args); err != nil || set.NArg() != 0 {
		return errors.New("usage: device-id")
	}
	raw := make([]byte, 32)
	if _, err := io.ReadFull(random, raw); err != nil {
		return errors.New("device identifier entropy unavailable")
	}
	id, err := ids.Format("dev_", raw)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(struct {
		DeviceID string `json:"device_id"`
	}{id})
}

// adnlKeygenCommand creates an ADNL Ed25519 identity as a new 32-byte seed
// file and prints its ADNL ID. A relay-only installation advertises the
// delegation's ADNL ID as its descriptor route; the key is distinct from the
// Endpoint key and kept for a later direct path.
func adnlKeygenCommand(args []string, random io.Reader, output io.Writer) error {
	set := commandFlags("adnl-keygen")
	path := set.String("key-out", "", "new ADNL seed file, mode 0600, in a directory only this account can open")
	if err := set.Parse(args); err != nil || set.NArg() != 0 || *path == "" {
		return errors.New("usage: adnl-keygen -key-out FILE")
	}
	if err := securefile.CheckNew(*path); err != nil {
		return err
	}
	seed := make([]byte, ed25519.SeedSize)
	defer clear(seed)
	if _, err := io.ReadFull(random, seed); err != nil {
		return errors.New("ADNL key entropy unavailable")
	}
	key := ed25519.NewKeyFromSeed(seed)
	defer clear(key)
	id, err := tl.Hash(keys.PublicKeyED25519{Key: key.Public().(ed25519.PublicKey)})
	if err != nil {
		return err
	}
	if err := securefile.WriteNew(*path, seed); err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(struct {
		ADNLID string `json:"adnl_id"`
	}{"adnl:" + hex.EncodeToString(id)})
}

// chatCardCommand writes relay_carriage.card_path before the first start.
func chatCardCommand(ctx context.Context, args []string, output io.Writer) error {
	set := commandFlags("chat-card")
	configPath := set.String("config", "", "the daemon configuration (schema v10, agent-packet-relay transport)")
	if err := set.Parse(args); err != nil || set.NArg() != 0 || *configPath == "" {
		return errors.New("usage: chat-card -config FILE")
	}
	config, err := daemon.LoadConfig(*configPath)
	if err != nil {
		return err
	}
	card, err := daemon.WriteChatCard(ctx, config)
	if err != nil {
		return err
	}
	return json.NewEncoder(output).Encode(struct {
		CardPath  string `json:"card_path"`
		CardBytes int    `json:"card_bytes"`
	}{config.RelayCarriage.CardPath, len(card)})
}
