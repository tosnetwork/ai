package buyersdk

import (
	"context"
	"errors"
	"testing"
)

func TestPaymentCheckRunsAfterDurableSendTransition(t *testing.T) {
	for _, rail := range []string{"native", "token"} {
		t.Run(rail, func(t *testing.T) {
			var f *buyerFixture
			var preflights, sent func() int
			if rail == "token" {
				fixture, _, sender := newTokenBuyerFixture(t)
				f = fixture
				preflights = func() int { return sender.preflights }
				sent = func() int { return sender.sent }
			} else {
				f = newBuyerFixture(t, defaultLimits())
				calls := 0
				f.sender.onPreflight = func() { calls++ }
				preflights = func() int { return calls }
				sent = func() int { return len(f.sender.sends) }
			}
			record, err := f.buyer.Prepare(t.Context(), f.request, f.pkg, digest32(1), digest32(2))
			if err != nil {
				t.Fatal(err)
			}
			refused := errors.New("payment route refused")
			calls := 0
			var outcome error = refused
			check := func(context.Context) error {
				calls++
				stored, readErr := f.buyer.Journal().Read(record.RequestHash)
				if readErr != nil || stored.Phase != PhaseSending || preflights() != calls || sent() != 0 {
					t.Fatalf("payment check out of order: phase=%s preflights=%d sends=%d err=%v",
						stored.Phase, preflights(), sent(), readErr)
				}
				return outcome
			}
			result, err := f.buyer.CallWithPreSend(t.Context(), record.RequestHash, check)
			if !errors.Is(err, refused) || result.Phase != PhasePrepared || sent() != 0 || calls != 1 {
				t.Fatalf("refused call phase=%s checks=%d sends=%d err=%v", result.Phase, calls, sent(), err)
			}
			outcome = nil
			result, err = f.buyer.CallWithPreSend(t.Context(), record.RequestHash, check)
			if err != nil || result.Phase != PhaseSubmitted || sent() != 1 || calls != 2 {
				t.Fatalf("retry phase=%s checks=%d sends=%d err=%v", result.Phase, calls, sent(), err)
			}
		})
	}
}
