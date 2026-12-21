package loadstats

import (
	"context"
	"encoding/json"
	"errors"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestAGaugeThatFailsOrHasNoSourceIsNullAndTheOthersAreKept(t *testing.T) {
	clock := &tick{at: time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)}
	s := New(clock.now)
	var asked time.Time
	s.SetSources(Sources{
		Turns: func(_ context.Context, now time.Time) (Turns, error) {
			asked = now
			return Turns{Running: 2, Queued: 1}, nil
		},
		Streams:  func(context.Context, time.Time) (Streams, error) { return Streams{}, errors.New("the hub is gone") },
		Browsers: func(context.Context, time.Time) (Browsers, error) { return Browsers{Running: 0, Max: 4}, nil },
		ConversationStreams: func(context.Context, time.Time) (ConversationStreams, error) {
			return ConversationStreams{Open: 0, BusiestPerson: 0, MaxPerPerson: 16}, nil
		},
	})
	g := s.Gauges(context.Background())
	if g.Turns == nil || g.Turns.Running != 2 || g.Turns.Queued != 1 {
		t.Fatalf("turns = %+v", g.Turns)
	}
	if !asked.Equal(clock.now()) {
		t.Fatalf("the source was given %v, not the injected clock", asked)
	}
	if g.Streams != nil || g.Queues != nil || g.Backup != nil || g.Host != nil || g.CLITurns != nil {
		t.Fatalf("a failing or missing source was reported as a figure: %+v", g)
	}
	if g.Browsers == nil || g.Browsers.Running != 0 || g.Browsers.Max != 4 {
		t.Fatalf("a measured zero was lost: %+v", g.Browsers)
	}
	raw, err := json.Marshal(g)
	if err != nil {
		t.Fatal(err)
	}
	for _, want := range []string{`"streams":null`, `"queues":null`, `"browsers":{"running":0,"max":4}`, `"conversation_streams":{"open":0,"busiest_person":0,"max_per_person":16}`} {
		if !strings.Contains(string(raw), want) {
			t.Errorf("%s is not in %s", want, raw)
		}
	}
}

func TestAGaugeSourceIsGivenAContextThatEndsWithTheRequest(t *testing.T) {
	s := New(nil)
	ctx, cancel := context.WithCancel(context.Background())
	var seen error
	s.SetSources(Sources{Turns: func(ctx context.Context, _ time.Time) (Turns, error) {
		cancel()
		seen = ctx.Err()
		return Turns{}, ctx.Err()
	}})
	if g := s.Gauges(ctx); g.Turns != nil || seen == nil {
		t.Fatalf("turns %+v, ctx error %v", g.Turns, seen)
	}
}

func TestReportWithGaugesKeepsItsListsNonNull(t *testing.T) {
	s := New(nil)
	s.SetSources(Sources{
		Queues: func(context.Context, time.Time) (Queues, error) { return Queues{Jobs: []JobQueue{}}, nil },
		Host:   func(context.Context, time.Time) (Host, error) { return Host{Samples: []HostSample{}}, nil },
	})
	report := s.Report()
	report.Gauges = s.Gauges(context.Background())
	nonnull.Require(t, report)
}
