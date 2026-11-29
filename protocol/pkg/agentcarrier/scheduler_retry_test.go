package agentcarrier

import (
	"bytes"
	"context"
	"errors"
	"testing"
	"time"
)

func TestRestartReportsThePersistedNoRouteRetry(t *testing.T) {
	f := newFixture(t)
	s, r, dirs := schedulerFixture(t, f)
	defer func() {
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	}()
	dirs[relayTwo].records = map[[32]byte][]byte{}
	if _, e := f.lane.Queue(t.Context(), "restart-wake", f.message(f.alice, f.bob), start+7200); e != nil {
		t.Fatal(e)
	}
	view, e := s.Advance(t.Context(), "restart-wake", Route{})
	if e != nil || view.NextAttempt != start+30 {
		t.Fatal(view, e)
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = OpenScheduler(f.lane, r)
	if e != nil {
		t.Fatal(e)
	}
	f.clock.n.Store(int64(start + 1))
	before := dirs[relayOne].reads
	view, e = s.Advance(t.Context(), "restart-wake", Route{})
	if e != nil || view.NextAttempt != start+30 || dirs[relayOne].reads != before {
		t.Fatal("restart changed the saved wake-up", view, e)
	}
}
func TestFirstSealUnavailableKeepsThirtySecondRetry(t *testing.T) {
	f := newFixture(t)
	s, r, _ := schedulerFixture(t, f)
	defer func() {
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	}()
	if _, e := f.lane.Queue(t.Context(), "first-wake", f.message(f.alice, f.bob), start+7200); e != nil {
		t.Fatal(e)
	}
	factory := f.lane.config.Relay
	f.lane.config.Relay = func(url string) (Relay, error) { f.bob.cardDown.Store(true); return factory(url) }
	view, e := s.Advance(t.Context(), "first-wake", Route{})
	if e != nil || view.NextAttempt != start+30 || view.Copies != 0 {
		t.Fatal("unset generation became an immediate wake-up", view, e)
	}
	saved, e := s.snapshot(t.Context(), "first-wake")
	if e != nil || len(saved.Generations) != 0 {
		t.Fatal("failure did not precede the first seal", e)
	}
	if len(f.relays[relayOne].deposits) != 0 || len(f.relays[relayTwo].deposits) != 0 {
		t.Fatal("unavailable card reached transport")
	}
	if e = s.Close(); e != nil {
		t.Fatal(e)
	}
	s, e = OpenScheduler(f.lane, r)
	if e != nil {
		t.Fatal(e)
	}
	f.clock.n.Store(int64(start + 1))
	f.bob.cardDown.Store(false)
	f.lane.config.Relay = factory
	ctx, cancel := context.WithCancel(t.Context())
	defer cancel()
	waited := false
	s.wait = func(_ context.Context, d time.Duration) error {
		waited = true
		if d != 29*time.Second {
			t.Fatal("saved first-seal retry was lost", d)
		}
		cancel()
		return ctx.Err()
	}
	if _, e = s.RunDelivery(ctx, "first-wake", nil); !errors.Is(e, context.Canceled) || !waited {
		t.Fatal("driver did not wait for saved retry", e)
	}
}
func TestDueGenerationUnavailableWaitsAndRecovers(t *testing.T) {
	f := newFixture(t)
	s, _, _ := schedulerFixture(t, f)
	defer func() {
		if e := s.Close(); e != nil {
			t.Error(e)
		}
	}()
	if _, e := f.lane.Queue(t.Context(), "due-retry", f.message(f.alice, f.bob), start+10000); e != nil {
		t.Fatal(e)
	}
	if view, e := s.Advance(t.Context(), "due-retry", Route{}); e != nil || view.Copies != 2 {
		t.Fatal(view, e)
	}
	original := bytes.Clone(f.relays[relayOne].deposits[0])
	f.clock.n.Store(int64(start + 2880))
	factory := f.lane.config.Relay
	f.lane.config.Relay = func(url string) (Relay, error) { f.bob.cardDown.Store(true); return factory(url) }
	waits := []time.Duration{}
	s.wait = func(ctx context.Context, d time.Duration) error {
		waits = append(waits, d)
		if len(waits) > 3 {
			t.Fatal("transient generation did not recover", waits)
		}
		if len(waits) <= 2 {
			expected := time.Duration(30*len(waits)) * time.Second
			if d != expected {
				t.Fatal("generation retry not bounded and exponential", waits)
			}
			m, e := s.loadMustForRetry(ctx, "due-retry")
			if e != nil {
				t.Fatal(e)
			}
			now := uint64(f.clock.Now().Unix())
			if m.ResolveAfter != now+uint64(d/time.Second) || m.ResolvedGeneration != m.NextGeneration {
				t.Fatal("retry not durable or generation not marked attempted", m.ResolveAfter, m.NextGeneration, m.ResolvedGeneration)
			}
			if len(f.relays[relayOne].deposits) != 1 || !bytes.Equal(original, f.relays[relayOne].deposits[0]) {
				t.Fatal("unverified generation was sent")
			}
			if len(waits) == 2 {
				f.lane.config.Relay = factory
				f.bob.cardDown.Store(false)
			}
		} else {
			r, e := s.snapshot(ctx, "due-retry")
			if e != nil || copies(r) != 2 || len(r.Generations) != 1 || r.Generations[0].Number != 2 {
				t.Fatal("generation did not recover", e)
			}
			if e = f.lane.Complete(ctx, "due-retry"); e != nil {
				return e
			}
		}
		f.clock.n.Add(int64(d / time.Second))
		return nil
	}
	view, e := s.RunDelivery(t.Context(), "due-retry", nil)
	if e != nil || view.State != "complete" || len(waits) != 3 {
		t.Fatal("transient stopped the driver", view, e, waits)
	}
}
func (s *Scheduler) loadMustForRetry(ctx context.Context, id string) (schedule, error) {
	r, e := s.snapshot(ctx, id)
	if e != nil {
		return schedule{}, e
	}
	return s.load(r)
}

func TestRetryDriverKeepsConfigurationStorageAndCancellationTerminal(t *testing.T) {
	for _, terminal := range []error{ErrConfig, ErrStorage, context.Canceled} {
		t.Run(terminal.Error(), func(t *testing.T) {
			f := newFixture(t)
			s, _, _ := schedulerFixture(t, f)
			defer func() {
				if e := s.Close(); e != nil {
					t.Error(e)
				}
			}()
			ctx, cancel := context.WithCancel(t.Context())
			defer cancel()
			s.wait = func(context.Context, time.Duration) error { t.Fatal("terminal failure retried"); return nil }
			_, e := s.RunDelivery(ctx, "unused", func(context.Context) (Route, error) {
				if errors.Is(terminal, context.Canceled) {
					cancel()
				}
				return Route{}, terminal
			})
			if !errors.Is(e, terminal) {
				t.Fatal("terminal failure swallowed", e)
			}
		})
	}
}

func TestRetryWakeNeverOutlivesDelivery(t *testing.T) {
	r := delivery{Deadline: start + 20}
	for _, m := range []schedule{
		{ResolveAfter: start + 30, NextGeneration: start + 600},
		{ResolveAfter: start + 30},
		{NextGeneration: start + 600, ResolvedGeneration: start + 600, Targets: []relayRetry{{URL: relayOne, After: start + 60}}},
	} {
		if got := nextCarriageAttempt(r, m, start); got != r.Deadline {
			t.Fatal("wake exceeded delivery deadline", got)
		}
	}
}
