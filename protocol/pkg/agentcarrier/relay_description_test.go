package agentcarrier

import (
	"context"
	"errors"
	"strings"
	"testing"
	"time"

	"github.com/tosnetwork/ai/protocol/pkg/agentpacketrelay"
)

type probeRelay struct {
	Relay
	describe func(context.Context) (agentpacketrelay.V2Description, error)
}

func (r probeRelay) Describe(ctx context.Context) (agentpacketrelay.V2Description, error) {
	return r.describe(ctx)
}

func TestRelayDescriptionPreflightOnlyCachesValidSuccess(t *testing.T) {
	now := time.Now()
	attempts := 0
	valid := false
	lane := Lane{config: Config{
		Now: func() time.Time { return now },
		Relay: func(string) (Relay, error) {
			return probeRelay{describe: func(ctx context.Context) (agentpacketrelay.V2Description, error) {
				deadline, ok := ctx.Deadline()
				if !ok || time.Until(deadline) <= 0 || time.Until(deadline) > 5*time.Second {
					return agentpacketrelay.V2Description{}, errors.New("probe deadline is outside its five-second budget")
				}
				attempts++
				if !valid {
					return agentpacketrelay.V2Description{}, errors.New("description failed")
				}
				return agentpacketrelay.V2Description{
					Schema: "tos.service.agent-packet-relay.relay.v2", MaxTTLSeconds: 3600,
				}, nil
			}}, nil
		},
	}}
	urls := []string{"https://relay.invalid"}
	check := func(wantAttempts int, wantError bool) {
		t.Helper()
		err := lane.CheckRelayDescriptions(t.Context(), urls)
		if attempts != wantAttempts || (err != nil) != wantError {
			t.Fatalf("probe attempts=%d, err=%v, want attempts=%d, error=%v", attempts, err, wantAttempts, wantError)
		}
		if wantError && !strings.Contains(err.Error(), urls[0]+": description failed") {
			t.Fatalf("missing relay diagnostic: %v", err)
		}
	}
	check(1, true)
	check(2, true)
	valid = true
	check(3, false)
	valid = false
	now = now.Add(59 * time.Second)
	check(3, false)
	now = now.Add(time.Second)
	check(4, true)
	now = now.Add(-61 * time.Second)
	check(5, true)
}

func TestRelayDescriptionRejectsInvalidTTL(t *testing.T) {
	lane := Lane{config: Config{
		Now: time.Now,
		Relay: func(string) (Relay, error) {
			return probeRelay{describe: func(context.Context) (agentpacketrelay.V2Description, error) {
				return agentpacketrelay.V2Description{Schema: "tos.service.agent-packet-relay.relay.v2"}, nil
			}}, nil
		},
	}}
	if err := lane.CheckRelayDescriptions(t.Context(), []string{"https://relay.invalid"}); !errors.Is(err, ErrUnavailable) {
		t.Fatalf("invalid relay description was accepted: %v", err)
	}
}

func TestParallelRelayDescriptionsReturnFirstSuccess(t *testing.T) {
	started := make(chan struct{}, 4)
	canceled := make(chan struct{}, 4)
	relays := []string{"https://a.invalid", "https://b.invalid", "https://c.invalid", "https://d.invalid"}
	const healthy = "https://healthy.invalid"
	lane := Lane{config: Config{Now: time.Now, Relay: func(url string) (Relay, error) {
		return probeRelay{describe: func(ctx context.Context) (agentpacketrelay.V2Description, error) {
			if url == healthy {
				for range 4 {
					select {
					case <-started:
					case <-ctx.Done():
						return agentpacketrelay.V2Description{}, ctx.Err()
					}
				}
				return agentpacketrelay.V2Description{
					Schema: "tos.service.agent-packet-relay.relay.v2", MaxTTLSeconds: 3600,
				}, nil
			}
			started <- struct{}{}
			<-ctx.Done()
			canceled <- struct{}{}
			return agentpacketrelay.V2Description{}, ctx.Err()
		}}, nil
	}}}
	start := time.Now()
	if err := lane.CheckFreshRelayDescriptions(t.Context(), append(relays, healthy)); err != nil {
		t.Fatalf("healthy relay was blocked by hanging peers: %v", err)
	}
	if elapsed := time.Since(start); elapsed >= 5*time.Second {
		t.Fatalf("did not return promptly on a healthy reply: %v", elapsed)
	}
	timeout := time.After(time.Second)
	for range 4 {
		select {
		case <-canceled:
		case <-timeout:
			t.Fatal("hanging probes were not canceled on success")
		}
	}
}

func TestParallelRelayDescriptionsShareOneDeadline(t *testing.T) {
	started := make(chan struct{}, 4)
	relays := []string{"https://a.invalid", "https://b.invalid", "https://c.invalid", "https://d.invalid"}
	lane := Lane{config: Config{Relay: func(string) (Relay, error) {
		return probeRelay{describe: func(ctx context.Context) (agentpacketrelay.V2Description, error) {
			started <- struct{}{}
			<-ctx.Done()
			return agentpacketrelay.V2Description{}, ctx.Err()
		}}, nil
	}}}
	start := time.Now()
	err := lane.CheckFreshRelayDescriptions(t.Context(), relays)
	if elapsed := time.Since(start); elapsed < 4500*time.Millisecond || elapsed >= 7*time.Second {
		t.Fatalf("hanging probes did not share the five-second deadline: %v", elapsed)
	}
	if len(started) != len(relays) || !errors.Is(err, ErrUnavailable) || !errors.Is(err, context.DeadlineExceeded) {
		t.Fatalf("expected all four probes to start and the set to time out: started=%d, err=%v", len(started), err)
	}
	for _, url := range relays {
		if !strings.Contains(err.Error(), url+": context deadline exceeded") {
			t.Fatalf("missing deadline error for %s: %v", url, err)
		}
	}
}
