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
					t.Fatalf("probe deadline is outside its five-second budget: %v", deadline)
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
