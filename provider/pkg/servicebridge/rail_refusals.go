package servicebridge

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/url"
	"sort"
	"strings"
	"sync"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacket"
	"github.com/tosnetwork/ai/protocol/pkg/agentpacketseal"
)

// extensionMutex guards the embedding program's command line (command_line.go).
var extensionMutex sync.RWMutex

func saturatingAdd(a, b uint64) uint64 {
	if a > ^uint64(0)-b {
		return ^uint64(0)
	}
	return a + b
}

// The rail carries rail packets over direct sockets and the V2 rail lane only.
// The retired carriers are refused wherever a configuration is read: a
// messenger_socket fallback (it would put rail packets inside chat copies)
// and a chat section (chat is tos-messengerd's own lane).

// ErrNoFallbackTransport refuses a configuration that names messenger_socket.
var ErrNoFallbackTransport = errors.New("servicebridge: messenger_socket is configured, but rail packets " +
	"travel only over direct_peers and the V2 rail lane; remove messenger_socket")

// ErrNoRelayLane refuses a configuration that has a chat section.
var ErrNoRelayLane = errors.New("servicebridge: the configuration has a chat section, but chat is carried " +
	"by tos-messengerd's own lane; remove the chat section")

// LaneSection is a retired chat section, kept only so that a configuration
// naming one decodes and is then refused.
type LaneSection struct{ raw json.RawMessage }

// MarshalJSON implements json.Marshaler.
func (s LaneSection) MarshalJSON() ([]byte, error) {
	if len(s.raw) == 0 {
		return nil, errors.New("servicebridge: empty chat section")
	}
	return s.raw, nil
}

// UnmarshalJSON implements json.Unmarshaler.
func (s *LaneSection) UnmarshalJSON(raw []byte) error {
	s.raw = append(json.RawMessage(nil), raw...)
	return nil
}

func (s *LaneSection) normalized() *LaneSection { return s }

func checkFallbackSocket(socket string) error {
	if socket != "" {
		return ErrNoFallbackTransport
	}
	return nil
}

func validateLaneSection(config NodeConfig) error {
	if config.Chat != nil {
		return ErrNoRelayLane
	}
	return nil
}

// canonicalRelayURLs checks relay base URLs and returns them in the
// ascending byte order a key card and a hint require.
func canonicalRelayURLs(relays []string) ([]string, error) {
	if len(relays) == 0 || len(relays) > agentpacketseal.MaxRelays {
		return nil, fmt.Errorf("servicebridge: configure 1 to %d relay URLs", agentpacketseal.MaxRelays)
	}
	out := append([]string(nil), relays...)
	sort.Strings(out)
	for index, relay := range out {
		// No percent escape at all: the relay client refuses one even
		// where the URL parser would accept it.
		if err := agentpacketseal.CheckRelayURL(relay); err != nil || strings.Contains(relay, "%") ||
			numericHostIsNonCanonical(relay) {
			return nil, fmt.Errorf("servicebridge: relay URL %q is not a canonical base URL: https, or http only to "+
				"127.0.0.1, localhost or ::1; lowercase host; no user, query, fragment, escape or trailing slash",
				relay)
		}
		if index > 0 && out[index-1] == relay {
			return nil, fmt.Errorf("servicebridge: relay URL %q is configured twice", relay)
		}
	}
	return out, nil
}

// decodeOwnCard decodes a card packet of agentID without the finalized
// signature check, which needs chain state and is the preflight's.
func decodeOwnCard(agentID string, cardJSON []byte) (agentpacketseal.KeyCard, error) {
	packet, err := agentpacket.DecodeJSON(cardJSON)
	if err != nil || packet.SenderAgentID != agentID || packet.RecipientAgentID != agentpacketseal.KeyCardAudience ||
		packet.CapabilityID != agentpacketseal.KeyCardCapability || packet.QuoteCommitment != "" {
		return agentpacketseal.KeyCard{}, errors.New("the card is not a key card of this Agent")
	}
	card, err := agentpacketseal.DecodeKeyCard(packet.Payload)
	if err != nil {
		return agentpacketseal.KeyCard{}, errors.New("the card body is not a valid key card")
	}
	return card, nil
}

// numericHostIsNonCanonical reports a relay URL whose host is a numeric
// address in a non-canonical form.
func numericHostIsNonCanonical(relay string) bool {
	parsed, err := url.Parse(relay)
	return err != nil || nonCanonicalNumericHost(strings.ToLower(parsed.Hostname()))
}
