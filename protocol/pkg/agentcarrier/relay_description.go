package agentcarrier

import (
	"context"
	"errors"
	"fmt"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
)

const (
	// RelayDescriptionFreshness bounds reuse of a successful payment preflight probe.
	RelayDescriptionFreshness = 60 * time.Second
	relayDescriptionTimeout   = 5 * time.Second
	maxRelayDescriptionCache  = 64
)

func (l *Lane) describeRelay(ctx context.Context, url string) (Relay, agentpacketrelay.V2Description, error) {
	var description agentpacketrelay.V2Description
	client, err := l.config.Relay(url)
	if err != nil {
		return nil, description, err
	}
	if client == nil {
		return nil, description, errors.New("relay client unavailable")
	}
	description, err = client.Describe(ctx)
	if err != nil {
		return nil, description, err
	}
	if err := ctx.Err(); err != nil {
		return nil, description, err
	}
	if description.Schema != "tos.service.agent-packet-relay.relay.v2" || description.MaxTTLSeconds == 0 ||
		description.MaxTTLSeconds > 86400 {
		return nil, description, errors.New("invalid V2 relay description")
	}
	return client, description, nil
}

func freshRelayDescription(now, checked time.Time) bool {
	return !now.Before(checked) && now.Sub(checked) < RelayDescriptionFreshness
}

// CheckRelayDescriptions requires at least one relay to pass the same
// description check as delivery. Callers supply their configured relays or
// those from a verified hint. Only successful preflight probes are cached.
func (l *Lane) CheckRelayDescriptions(ctx context.Context, relays []string) error {
	if err := ctx.Err(); err != nil {
		return err
	}
	now := l.config.Now()
	l.mu.Lock()
	for _, url := range relays {
		if checked, ok := l.relayDescriptions[url]; ok && freshRelayDescription(now, checked) {
			l.mu.Unlock()
			return nil
		}
	}
	l.mu.Unlock()

	var failures []error
	for _, url := range relays {
		call, cancel := context.WithTimeout(ctx, relayDescriptionTimeout)
		_, _, err := l.describeRelay(call, url)
		cancel()
		if err == nil {
			l.rememberRelayDescription(url)
			return nil
		}
		failures = append(failures, fmt.Errorf("%s: %w", url, err))
	}
	if len(failures) == 0 {
		return ErrNoRoute
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, errors.Join(failures...))
}

func (l *Lane) rememberRelayDescription(url string) {
	now := l.config.Now()
	l.mu.Lock()
	defer l.mu.Unlock()
	for key, checked := range l.relayDescriptions {
		if !freshRelayDescription(now, checked) {
			delete(l.relayDescriptions, key)
		}
	}
	if len(l.relayDescriptions) == maxRelayDescriptionCache {
		return
	}
	if l.relayDescriptions == nil {
		l.relayDescriptions = make(map[string]time.Time)
	}
	l.relayDescriptions[url] = now
}
