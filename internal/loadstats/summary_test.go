package loadstats

import (
	"context"
	"encoding/json"
	"errors"
	"slices"
	"testing"
	"time"
)

func summaryOf(t *testing.T, src Sources) map[string]any {
	t.Helper()
	now := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC)
	s := New(func() time.Time { return now })
	s.SetSources(src)
	raw, err := json.Marshal(s.Summary(t.Context()))
	if err != nil {
		t.Fatal(err)
	}
	var out map[string]any
	if err := json.Unmarshal(raw, &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func gives[T any](v T, err error) func(context.Context, time.Time) (T, error) {
	return func(context.Context, time.Time) (T, error) { return v, err }
}

func fullSources(sampleAge time.Duration) Sources {
	cpu := 12.5
	at := time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC).Add(-sampleAge)
	return Sources{
		Queues:              gives(Queues{Jobs: []JobQueue{{Kind: "secret.kind", Overdue: 2}, {Kind: "other.kind", Overdue: 3}}, AppEffects: Queue{Overdue: 50}}, nil),
		Turns:               gives(Turns{Running: 88, Queued: 66}, nil),
		AgentTurns:          gives(AgentTurns{Running: 3, Max: 10}, nil),
		CLITurns:            gives(CLITurns{Running: 2, Waiting: 4, MaxTurns: 8, MaxTurnsPerPerson: 3, BusiestPerson: 77}, nil),
		Streams:             gives(Streams{Open: 99}, nil),
		ConversationStreams: gives(ConversationStreams{BusiestPerson: 77}, nil),
		Browsers:            gives(Browsers{Running: 1, Max: 6}, nil),
		Backup:              gives(Backup{Health: "late"}, nil),
		Host:                gives(Host{Samples: []HostSample{{At: at.Add(-time.Minute), Load1: 9}, {At: at, CPUPercent: &cpu, MemUsedBytes: 1, MemTotalBytes: 4, Load1: 0.5}}}, nil),
	}
}

func TestTheSummaryHoldsOnlyItsClosedFields(t *testing.T) {
	got, err := json.Marshal(summaryOf(t, fullSources(10*time.Second)))
	if err != nil {
		t.Fatal(err)
	}
	const want = `{"at":"2030-01-02T03:04:05Z","backup":"late","browsers":{"max":6,"running":1},"cli_turns":{"max":8,"running":2,"waiting":4},` +
		`"cpu_percent":12.5,"jobs_overdue":5,"load1":0.5,"memory_percent":25,"turns":{"max":10,"running":3}}`
	if string(got) != want {
		t.Fatalf("the summary is\n%s, want\n%s", got, want)
	}
}

func TestAFigureThatCannotBeReadIsNullInTheSummary(t *testing.T) {
	down := errors.New("down")
	for name, tc := range map[string]struct {
		fail func(*Sources)
		null []string
	}{
		"queues":   {func(s *Sources) { s.Queues = gives(Queues{}, down) }, []string{"jobs_overdue"}},
		"turns":    {func(s *Sources) { s.AgentTurns = gives(AgentTurns{}, down) }, []string{"turns"}},
		"cli":      {func(s *Sources) { s.CLITurns = gives(CLITurns{}, down) }, []string{"cli_turns"}},
		"browsers": {func(s *Sources) { s.Browsers = gives(Browsers{}, down) }, []string{"browsers"}},
		"backup":   {func(s *Sources) { s.Backup = gives(Backup{}, down) }, []string{"backup"}},
		"host":     {func(s *Sources) { s.Host = gives(Host{}, down) }, []string{"cpu_percent", "load1", "memory_percent"}},
		"no samples": {func(s *Sources) { s.Host = gives(Host{}, nil) },
			[]string{"cpu_percent", "load1", "memory_percent"}},
		"an old sample": {func(s *Sources) { s.Host = fullSources(50 * time.Second).Host }, []string{"cpu_percent", "load1", "memory_percent"}},
		"no cpu figure, no memory total": {func(s *Sources) {
			s.Host = gives(Host{Samples: []HostSample{{At: time.Date(2030, 1, 2, 3, 4, 5, 0, time.UTC), Load1: 1}}}, nil)
		}, []string{"cpu_percent", "memory_percent"}},
	} {
		src := fullSources(10 * time.Second)
		tc.fail(&src)
		null := []string{}
		for field, v := range summaryOf(t, src) {
			if v == nil {
				null = append(null, field)
			}
		}
		slices.Sort(null)
		if !slices.Equal(null, tc.null) {
			t.Errorf("%s: null fields %v, want %v", name, null, tc.null)
		}
	}
}

func TestTurnsWithNoLimitSayNoneInTheSummary(t *testing.T) {
	src := fullSources(10 * time.Second)
	src.AgentTurns = gives(AgentTurns{}, nil)
	turns := summaryOf(t, src)["turns"].(map[string]any)
	if limit, given := turns["max"]; turns["running"] != float64(0) || !given || limit != nil {
		t.Fatalf("turns = %v, want none running and a null max", turns)
	}
}
