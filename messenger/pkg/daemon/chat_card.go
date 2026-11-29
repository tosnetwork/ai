package daemon

import (
	"context"
	"errors"

	"github.com/tosnetwork/ai/messenger/internal/securefile"
)

// cardLane is the part of the builtin chat lane card provisioning uses.
type cardLane interface {
	CurrentCard(context.Context) ([]byte, error)
	Close() error
}

// WriteChatCard provisions relay_carriage.card_path before the first start:
// it opens the configured builtin chat lane, has the lane issue its current
// chat key card through the pinned controller signer, and writes the card
// packet as a new mode-0600 file. It publishes no hint and contacts no relay;
// the lane keeps the card's private key in its own state directory, where
// the daemon later finds the same card. The daemon must not be running: the
// lane's state directory has one writer.
func WriteChatCard(ctx context.Context, config Config) ([]byte, error) {
	return writeChatCard(ctx, config, func(ctx context.Context, config Config) (cardLane, error) {
		// The lane reads finalized state through the daemon's checkpoint, so
		// the state directory is marked as a journal root first, as startup
		// does.
		if err := prepareStateDir(config.StateDir); err != nil {
			return nil, err
		}
		d := &Daemon{config: config}
		lane, err := d.openBuiltinCarrier(ctx, nil)
		if err != nil {
			return nil, err
		}
		return lane, nil
	})
}

func writeChatCard(ctx context.Context, config Config, open func(context.Context, Config) (cardLane, error)) ([]byte, error) {
	if ctx == nil || open == nil {
		return nil, errors.New("chat card provisioning needs a context and a lane")
	}
	if err := config.Validate(); err != nil {
		return nil, err
	}
	relay := config.RelayCarriage
	if config.Transport != TransportAgentPacketRelay || relay == nil || relay.Builtin == nil {
		return nil, errors.New("chat card provisioning needs the agent-packet-relay transport with the builtin carrier")
	}
	if err := securefile.CheckNew(relay.CardPath); err != nil {
		return nil, errors.New("chat card path: " + err.Error())
	}
	// Disclosure of the public contact needs this installation's relay
	// evidence, which only the daemon publishes; issuing a card does not.
	quiet := config
	carriage := *relay
	builtin := *relay.Builtin
	builtin.PublicContact = false
	carriage.Builtin = &builtin
	quiet.RelayCarriage = &carriage
	ctx, cancel := context.WithTimeout(ctx, builtinOpenTimeout)
	defer cancel()
	lane, err := open(ctx, quiet)
	if err != nil {
		return nil, errors.New("open the builtin chat lane: " + err.Error())
	}
	card, cardErr := lane.CurrentCard(ctx)
	closeErr := lane.Close()
	if cardErr != nil {
		return nil, errors.Join(errors.New("issue the chat card: "+cardErr.Error()), closeErr)
	}
	if closeErr != nil {
		return nil, closeErr
	}
	if err := checkCardShape(card, config.AgentID); err != nil {
		return nil, errors.New("issued chat card does not belong to this installation's Agent: " + err.Error())
	}
	if err := securefile.WriteNew(relay.CardPath, card); err != nil {
		return nil, err
	}
	return card, nil
}
