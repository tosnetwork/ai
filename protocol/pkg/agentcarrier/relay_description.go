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
	l.relayDescriptionMu.Lock()
	for _, url := range relays {
		if checked, ok := l.relayDescriptions[url]; ok && freshRelayDescription(now, checked) {
			l.relayDescriptionMu.Unlock()
			return nil
		}
	}
	l.relayDescriptionMu.Unlock()

	return l.checkRelayDescriptions(ctx, relays)
}

// CheckFreshRelayDescriptions skips cache lookup and records a valid reply.
func (l *Lane) CheckFreshRelayDescriptions(ctx context.Context, relays []string) error {
	return l.checkRelayDescriptions(ctx, relays)
}

func (l *Lane) checkRelayDescriptions(ctx context.Context, relays []string) error {
	if len(relays) == 0 {
		return ErrNoRoute
	}
	call, cancel := context.WithTimeout(ctx, relayDescriptionTimeout)
	defer cancel()
	type result struct {
		index int
		err   error
	}
	results := make(chan result, len(relays))
	for index, url := range relays {
		go func() {
			err := call.Err()
			if err == nil {
				_, _, err = l.describeRelay(call, url)
			}
			results <- result{index, err}
		}()
	}

	failures := make([]error, len(relays))
	for range relays {
		select {
		case probe := <-results:
			if probe.err == nil && call.Err() == nil {
				cancel()
				l.rememberRelayDescription(relays[probe.index])
				return nil
			}
			failures[probe.index] = probe.err
		case <-call.Done():
			// Preserve errors already reported by completed probes.
			for {
				select {
				case probe := <-results:
					failures[probe.index] = probe.err
				default:
					return relayDescriptionFailure(relays, failures, call.Err())
				}
			}
		}
	}
	return relayDescriptionFailure(relays, failures, call.Err())
}

func relayDescriptionFailure(relays []string, failures []error, incomplete error) error {
	for i, url := range relays {
		if failures[i] == nil {
			failures[i] = incomplete
		}
		failures[i] = fmt.Errorf("%s: %w", url, failures[i])
	}
	return fmt.Errorf("%w: %w", ErrUnavailable, errors.Join(failures...))
}

func (l *Lane) rememberRelayDescription(url string) {
	now := l.config.Now()
	l.relayDescriptionMu.Lock()
	defer l.relayDescriptionMu.Unlock()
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
