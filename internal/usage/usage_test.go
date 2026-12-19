package usage

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"
	"unicode/utf16"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/providers"
)

func open(t *testing.T) *sql.DB {
	t.Helper()
	ctx := context.Background()
	d, err := db.Open(ctx, filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	if _, err := dbtest.Migrate(ctx, d); err != nil {
		t.Fatal(err)
	}
	return d
}

func user(t *testing.T, d *sql.DB, email string) int64 {
	t.Helper()
	r, err := d.Exec(`INSERT INTO users (email, name, password_hash) VALUES (?, 'A', '')`, email)
	if err != nil {
		t.Fatal(err)
	}
	id, err := r.LastInsertId()
	if err != nil {
		t.Fatal(err)
	}
	return id
}

func TestRecordAggregatesByUTCDateAndDailyScopesTheOwner(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	ws, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	workspace, _ := ws.LastInsertId()
	one, two := user(t, d, "one@example.test"), user(t, d, "two@example.test")
	first := time.Date(2026, 11, 27, 23, 30, 0, 0, time.FixedZone("west", -5*60*60))
	for _, entry := range []Entry{
		{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 4, Output: 2, Turns: 1, At: first},
		{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 6, Output: 3, Turns: 1, At: first.Add(time.Minute)},
		{User: one, Workspace: workspace, Source: "agent", Engine: "provider-a", Input: 7, Output: 5, Turns: 1, At: first.Add(2 * time.Hour)},
		{User: two, Workspace: workspace, Source: "cli", Engine: "codex", Input: 900, Output: 800, Turns: 1, At: first},
	} {
		if err := Record(ctx, d, entry); err != nil {
			t.Fatal(err)
		}
	}
	got, err := Daily(ctx, d, one, workspace, time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC), time.Date(2026, 11, 28, 0, 0, 0, 0, time.UTC))
	if err != nil {
		t.Fatal(err)
	}
	if len(got) != 2 || got[0] != (Day{Day: "2026-11-28", Source: "agent", Engine: "provider-a", InputTokens: 7, OutputTokens: 5, Turns: 1}) || got[1] != (Day{Day: "2026-11-28", Source: "cli", Engine: "codex", InputTokens: 10, OutputTokens: 5, Turns: 2}) {
		t.Fatalf("Daily = %+v", got)
	}
	got, err = Daily(ctx, d, two, workspace, first, first.Add(24*time.Hour))
	if err != nil || len(got) != 1 || got[0].InputTokens != 900 {
		t.Fatalf("other user's Daily = %+v, %v", got, err)
	}
}

func TestRecordPrunesOlderThan400DaysAndAccountDeletionCascades(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	res, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	workspace, _ := res.LastInsertId()
	one, two := user(t, d, "one@example.test"), user(t, d, "two@example.test")
	old := time.Now().UTC().AddDate(0, 0, -401)
	if err := Record(ctx, d, Entry{User: one, Workspace: workspace, Source: "cli", Engine: "claude", Input: 1, Turns: 1, At: old}); err != nil {
		t.Fatal(err)
	}
	if err := Record(ctx, d, Entry{User: two, Workspace: workspace, Source: "cli", Engine: "claude", Input: 1, Turns: 1, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var count int
	if err := d.QueryRow(`SELECT count(*) FROM agent_usage_daily WHERE user_id = ?`, one).Scan(&count); err != nil || count != 0 {
		t.Fatalf("old rows = %d, %v", count, err)
	}
	if _, err := d.Exec(`DELETE FROM users WHERE id = ?`, two); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM agent_usage_daily WHERE user_id = ?`, two).Scan(&count); err != nil || count != 0 {
		t.Fatalf("rows after account deletion = %d, %v", count, err)
	}
}

func TestATurnWhoseTotalsFailedIsStillCountedWhenItIsRecordedAgain(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	res, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	workspace, _ := res.LastInsertId()
	one := user(t, d, "one@example.test")
	entry := Entry{User: one, Workspace: workspace + 1000, Source: "cli", Engine: "codex", Input: 5, Output: 2, Turns: 1, At: time.Now(), Turn: "c1-t1"}
	if err := Record(ctx, d, entry); err == nil {
		t.Fatal("recording for a workspace that does not exist succeeded")
	}
	var claimed int
	if err := d.QueryRow(`SELECT count(*) FROM agent_usage_turns WHERE user_id = ?`, one).Scan(&claimed); err != nil || claimed != 0 {
		t.Fatalf("claimed turns after a failed record = %d, %v", claimed, err)
	}
	entry.Workspace = workspace
	if err := Record(ctx, d, entry); err != nil {
		t.Fatal(err)
	}
	var input, turns int64
	if err := d.QueryRow(`SELECT input_tokens, turns FROM agent_usage_daily WHERE user_id = ?`, one).Scan(&input, &turns); err != nil || input != 5 || turns != 1 {
		t.Fatalf("usage after the retry = %d input, %d turns, %v", input, turns, err)
	}
}

func TestRecordCountsATurnOnce(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	res, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	workspace, _ := res.LastInsertId()
	one := user(t, d, "one@example.test")
	entry := Entry{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 5, Output: 2, Turns: 1, At: time.Now(), Turn: "c1-t1"}
	for range 3 {
		if err := Record(ctx, d, entry); err != nil {
			t.Fatal(err)
		}
	}
	entry.Turn = "c1-t2"
	if err := Record(ctx, d, entry); err != nil {
		t.Fatal(err)
	}
	var input, turns int64
	if err := d.QueryRow(`SELECT input_tokens, turns FROM agent_usage_daily WHERE user_id = ?`, one).Scan(&input, &turns); err != nil || input != 10 || turns != 2 {
		t.Fatalf("usage = %d input, %d turns, %v", input, turns, err)
	}
}

func TestATurnReplayedAfterTheOldClaimWindowIsStillCountedOnce(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	res, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	workspace, _ := res.LastInsertId()
	one := user(t, d, "one@example.test")
	start := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	entry := Entry{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 500, Turns: 1, At: start, Turn: "c1-t1"}
	if err := recordAt(ctx, d, entry, start); err != nil {
		t.Fatal(err)
	}
	for i, days := range []int{8, 30, 399} {
		later := start.AddDate(0, 0, days)
		other := Entry{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 1, Turns: 1, At: later, Turn: fmt.Sprintf("other-%d", i)}
		if err := recordAt(ctx, d, other, later); err != nil {
			t.Fatal(err)
		}
		replay := entry
		replay.At = later
		if err := recordAt(ctx, d, replay, later); err != nil {
			t.Fatal(err)
		}
		var input, turns int64
		if err := d.QueryRow(`SELECT sum(input_tokens), sum(turns) FROM agent_usage_daily WHERE user_id = ?`, one).Scan(&input, &turns); err != nil {
			t.Fatal(err)
		}
		if want := int64(500 + i + 1); input != want || turns != int64(i+2) {
			t.Fatalf("after a replay %d days later: %d input and %d turns, want %d and %d", days, input, turns, want, i+2)
		}
	}
}

func TestAClaimIsKeptAsLongAsItsDayAndThenPrunedWithIt(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	res, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	workspace, _ := res.LastInsertId()
	one := user(t, d, "one@example.test")
	start := time.Date(2026, 3, 1, 10, 0, 0, 0, time.UTC)
	if err := recordAt(ctx, d, Entry{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 5, Turns: 1, At: start, Turn: "c1-t1"}, start); err != nil {
		t.Fatal(err)
	}
	claims := func() (n int) {
		t.Helper()
		if err := d.QueryRow(`SELECT count(*) FROM agent_usage_turns WHERE user_id = ?`, one).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	for _, step := range []struct{ days, want int }{{400, 1}, {401, 0}} {
		days, want := step.days, step.want
		now := start.AddDate(0, 0, days)
		if err := recordAt(ctx, d, Entry{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 1, Turns: 1, At: now}, now); err != nil {
			t.Fatal(err)
		}
		if got := claims(); got != want {
			t.Fatalf("claims %d days later = %d, want %d", days, got, want)
		}
		var rows int
		if err := d.QueryRow(`SELECT count(*) FROM agent_usage_daily WHERE user_id = ? AND day = '2026-03-01'`, one).Scan(&rows); err != nil || rows != want {
			t.Fatalf("the day's rows %d days later = %d, %v, want %d like its claim", days, rows, err, want)
		}
	}
}

func TestThePruneCutoffIsAUTCDayWhateverTheZoneOfNow(t *testing.T) {
	east, west := time.FixedZone("far-east", 14*3600), time.FixedZone("far-west", -12*3600)
	for _, c := range []struct {
		name  string
		clock time.Time
	}{
		{"far-east", time.Date(2027, 4, 6, 1, 0, 0, 0, east)},
		{"far-west", time.Date(2027, 4, 5, 23, 30, 0, 0, west)},
	} {
		clock := c.clock
		t.Run(c.name, func(t *testing.T) {
			d := open(t)
			ctx := context.Background()
			res, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
			if err != nil {
				t.Fatal(err)
			}
			workspace, _ := res.LastInsertId()
			one := user(t, d, "one@example.test")
			cutoff := clock.UTC().AddDate(0, 0, -retentionDays)
			days := []time.Time{cutoff.AddDate(0, 0, -1), cutoff}
			for _, day := range days {
				at := time.Date(day.Year(), day.Month(), day.Day(), 12, 0, 0, 0, time.UTC)
				entry := Entry{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 1, Turns: 1, At: at, Turn: "turn-" + day.Format("2006-01-02")}
				if err := recordAt(ctx, d, entry, at); err != nil {
					t.Fatal(err)
				}
			}
			if err := recordAt(ctx, d, Entry{User: one, Workspace: workspace, Source: "cli", Engine: "codex", Input: 1, Turns: 1, At: clock}, clock); err != nil {
				t.Fatal(err)
			}
			for _, table := range []string{"agent_usage_daily", "agent_usage_turns"} {
				for j, day := range days {
					var n int
					if err := d.QueryRow(`SELECT count(*) FROM `+table+` WHERE user_id = ? AND day = ?`, one, day.Format("2006-01-02")).Scan(&n); err != nil {
						t.Fatal(err)
					}
					if n != j {
						t.Fatalf("%s rows of %s with the clock at %s = %d, want %d: the day before the UTC cutoff goes, the cutoff's own day stays", table, day.Format("2006-01-02"), clock, n, j)
					}
				}
			}
		})
	}
}

func workspaceOf(t *testing.T, d *sql.DB) int64 {
	t.Helper()
	res, err := d.Exec(`INSERT INTO workspaces (name) VALUES ('Home')`)
	if err != nil {
		t.Fatal(err)
	}
	id, _ := res.LastInsertId()
	return id
}

func count(n int64) *int64 { return &n }

func TestModelAndFundingSplitTheRowsButNotTheDailyView(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, e := range []Entry{
		{Source: SourceAgent, Engine: "p", Model: "big", Funding: FundingWorkspaceKey, Input: 4, Output: 2, CacheRead: count(3), Turns: 1},
		{Source: SourceAgent, Engine: "p", Model: "big", Funding: FundingWorkspaceKey, Input: 6, Output: 3, CacheRead: count(2), CacheWrite: count(1), Turns: 1},
		{Source: SourceAgent, Engine: "p", Model: "small", Funding: FundingPersonalProvider, Input: 1, Output: 1, Turns: 1},
		{Source: SourceAgent, Engine: "p", Input: 5, Output: 5, Turns: 1},
	} {
		e.User, e.Workspace, e.At = one, workspace, at
		if err := Record(ctx, d, e); err != nil {
			t.Fatal(err)
		}
	}
	days, err := Daily(ctx, d, one, workspace, at, at)
	if err != nil || len(days) != 1 || days[0] != (Day{Day: "2026-12-01", Source: "agent", Engine: "p", InputTokens: 16, OutputTokens: 11, Turns: 4}) {
		t.Fatalf("Daily = %+v, %v", days, err)
	}
	rows, err := Detail(ctx, d, one, workspace, at, at)
	if err != nil || len(rows) != 3 {
		t.Fatalf("Detail = %+v, %v", rows, err)
	}
	unknown, big, small := rows[0], rows[1], rows[2]
	if unknown.Model != nil || unknown.Funding != nil || unknown.CacheReadTokens != nil || unknown.CacheWriteTokens != nil || *unknown.InputTokens != 5 {
		t.Fatalf("the row with no model or funding = %+v, want those unknown, never empty or zero", unknown)
	}
	if *big.Model != "big" || *big.Funding != FundingWorkspaceKey || *big.InputTokens != 10 || *big.CacheReadTokens != 5 || *big.CacheWriteTokens != 1 || big.Turns != 2 {
		t.Fatalf("the workspace key row = %+v", big)
	}
	if *small.Funding != FundingPersonalProvider || small.CacheReadTokens != nil || small.CacheWriteTokens != nil {
		t.Fatalf("the personal row = %+v, want its cache counts unknown", small)
	}
}

func TestACountTheRuntimeDidNotReportIsNullAndAddsNothing(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	entry := Entry{User: one, Workspace: workspace, Source: SourceDictation, Engine: "api", Funding: FundingWorkspaceKey, InputUnreported: true, OutputUnreported: true, Turns: 1, At: at}
	if err := Record(ctx, d, entry); err != nil {
		t.Fatal(err)
	}
	rows, err := Detail(ctx, d, one, workspace, at, at)
	if err != nil || len(rows) != 1 || rows[0].InputTokens != nil || rows[0].OutputTokens != nil || rows[0].Turns != 1 {
		t.Fatalf("an unreported request = %+v, %v, want null tokens and one request", rows, err)
	}
	if err := Record(ctx, d, entry); err != nil {
		t.Fatal(err)
	}
	rows, _ = Detail(ctx, d, one, workspace, at, at)
	if rows[0].InputTokens != nil || rows[0].Turns != 2 {
		t.Fatalf("two unreported requests = %+v, want tokens still null and two requests", rows[0])
	}
	reported := entry
	reported.InputUnreported, reported.OutputUnreported, reported.Input, reported.Output = false, false, 9, 4
	if err := Record(ctx, d, reported); err != nil {
		t.Fatal(err)
	}
	rows, _ = Detail(ctx, d, one, workspace, at, at)
	if *rows[0].InputTokens != 9 || *rows[0].OutputTokens != 4 {
		t.Fatalf("a reported request after unreported ones = %+v, want the reported counts only", rows[0])
	}
	days, err := Daily(ctx, d, one, workspace, at, at)
	if err != nil || len(days) != 1 || days[0].InputTokens != 9 || days[0].Turns != 3 {
		t.Fatalf("Daily = %+v, %v", days, err)
	}
}

func TestInputAndOutputAreReportedOrUnknownEachOnItsOwn(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	base := Entry{User: one, Workspace: workspace, Source: SourceAgent, Turns: 1, At: at}
	for engine, e := range map[string]Entry{
		"neither": {InputUnreported: true, OutputUnreported: true},
		"input":   {InputUnreported: true, Output: 6},
		"output":  {Input: 5, OutputUnreported: true},
		"both":    {Input: 5, Output: 6},
		"zeros":   {},
	} {
		e.User, e.Workspace, e.Source, e.Turns, e.At, e.Engine = base.User, base.Workspace, base.Source, base.Turns, base.At, engine
		if err := Record(ctx, d, e); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := Detail(ctx, d, one, workspace, at, at)
	if err != nil {
		t.Fatal(err)
	}
	type counts struct{ input, output *int64 }
	got := map[string]counts{}
	for _, r := range rows {
		got[r.Engine] = counts{r.InputTokens, r.OutputTokens}
	}
	want := map[string][2]any{
		"neither": {nil, nil},
		"input":   {nil, int64(6)},
		"output":  {int64(5), nil},
		"both":    {int64(5), int64(6)},
		"zeros":   {int64(0), int64(0)},
	}
	for engine, w := range want {
		for i, p := range []*int64{got[engine].input, got[engine].output} {
			switch {
			case w[i] == nil && p != nil:
				t.Errorf("%s count %d = %d, want unknown", engine, i, *p)
			case w[i] != nil && (p == nil || *p != w[i].(int64)):
				t.Errorf("%s count %d = %v, want %v", engine, i, p, w[i])
			}
		}
	}
}

func TestAnEntryOutsideTheClosedListsIsRefusedByGoBeforeTheTable(t *testing.T) {
	d := open(t)
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	base := Entry{User: one, Workspace: workspace, Source: SourceCLI, Engine: "claude", Input: 1, Turns: 1, At: time.Now()}
	if err := base.validate(); err != nil {
		t.Fatalf("the base entry is refused: %v", err)
	}
	for name, mutate := range map[string]func(*Entry){
		"source":             func(e *Entry) { e.Source = "billing" },
		"funding":            func(e *Entry) { e.Funding = "gift" },
		"model length":       func(e *Entry) { e.Model = strings.Repeat("m", MaxModelUnits+1) },
		"model code units":   func(e *Entry) { e.Model = strings.Repeat("\U0001F600", MaxModelUnits/2+1) },
		"model encoding":     func(e *Entry) { e.Model = "bad\xff" },
		"cache read":         func(e *Entry) { e.CacheRead = count(-1) },
		"cache written":      func(e *Entry) { e.CacheWrite = count(-1) },
		"input with a count": func(e *Entry) { e.InputUnreported = true },
		"output with count":  func(e *Entry) { e.Input, e.Output, e.OutputUnreported = 0, 3, true },
	} {
		e := base
		mutate(&e)
		if err := e.validate(); err == nil {
			t.Errorf("an entry with a bad %s passed Go's own validation", name)
		}
		if err := Record(context.Background(), d, e); err == nil {
			t.Errorf("an entry with a bad %s was recorded", name)
		}
	}
	if _, err := d.Exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine, funding) VALUES (?, ?, '2026-12-01', 'cli', 'x', 'gift')`, one, workspace); err == nil {
		t.Error("the table accepted a funding outside the closed list")
	}
	for _, source := range []string{SourceEmbeddings, SourceDictation, SourceSpeech} {
		e := base
		e.Source = source
		if err := Record(context.Background(), d, e); err != nil {
			t.Errorf("source %s: %v", source, err)
		}
	}
}

func TestAModelUpToTheProvidersLimitIsKept(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	long := strings.Repeat("m", providers.MaxModelUnits)
	emoji := strings.Repeat("\U0001F600", providers.MaxModelUnits/2)
	if MaxModelUnits != providers.MaxModelUnits {
		t.Fatalf("usage allows %d code units and providers %d", MaxModelUnits, providers.MaxModelUnits)
	}
	for _, model := range []string{long, emoji} {
		if err := Record(ctx, d, Entry{User: one, Workspace: workspace, Source: SourceAgent, Engine: "p", Model: model, Input: 1, Turns: 1, At: at}); err != nil {
			t.Fatalf("a model of %d code units was refused: %v", len(utf16.Encode([]rune(model))), err)
		}
	}
	rows, err := Detail(ctx, d, one, workspace, at, at)
	if err != nil || len(rows) != 2 {
		t.Fatalf("Detail = %+v, %v", rows, err)
	}
}

func TestDetailScopesTheOwnerAndTheWorkspace(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace, other := workspaceOf(t, d), workspaceOf(t, d)
	one, two := user(t, d, "one@example.test"), user(t, d, "two@example.test")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	for _, e := range []Entry{
		{User: one, Workspace: workspace, Input: 1},
		{User: two, Workspace: workspace, Input: 100},
		{User: one, Workspace: other, Input: 1000},
	} {
		e.Source, e.Engine, e.Turns, e.At = SourceCLI, "claude", 1, at
		if err := Record(ctx, d, e); err != nil {
			t.Fatal(err)
		}
	}
	rows, err := Detail(ctx, d, one, workspace, at, at)
	if err != nil || len(rows) != 1 || *rows[0].InputTokens != 1 {
		t.Fatalf("Detail = %+v, %v, want only the caller's rows of this workspace", rows, err)
	}
}

func TestACountSomeTurnsLeftOutIsKeptAsPartialWhateverTheOrder(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	whole := Entry{User: one, Workspace: workspace, Source: SourceAgent, Engine: "p", Model: "m", Input: 5, Output: 1, CacheRead: count(2), CacheWrite: count(3), Turns: 1, At: at}
	missing := whole
	missing.CacheWrite = nil
	for name, order := range map[string][]Entry{"known first": {whole, missing}, "unknown first": {missing, whole}} {
		if _, err := d.Exec(`DELETE FROM agent_usage_daily`); err != nil {
			t.Fatal(err)
		}
		for _, e := range order {
			if err := Record(ctx, d, e); err != nil {
				t.Fatal(err)
			}
		}
		rows, err := Detail(ctx, d, one, workspace, at, at)
		if err != nil || len(rows) != 1 {
			t.Fatalf("%s: %+v, %v", name, rows, err)
		}
		r := rows[0]
		if *r.CacheWriteTokens != 3 || !r.CacheWritePartial || r.InputPartial || r.OutputPartial || r.CacheReadPartial || *r.CacheReadTokens != 4 || r.Turns != 2 {
			t.Fatalf("%s: row = %+v, want cache write 3 and partial, every other count whole", name, r)
		}
	}
	if err := Record(ctx, d, whole); err != nil {
		t.Fatal(err)
	}
	rows, _ := Detail(ctx, d, one, workspace, at, at)
	if !rows[0].CacheWritePartial {
		t.Fatal("a later whole turn cleared the gap")
	}
}

func TestAnUnreportedInputOrOutputIsPartialToo(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	at := time.Date(2026, 12, 1, 10, 0, 0, 0, time.UTC)
	base := Entry{User: one, Workspace: workspace, Source: SourceAgent, Engine: "p", Model: "m", Input: 5, Output: 1, CacheRead: count(1), CacheWrite: count(1), Turns: 1, At: at}
	gap := base
	gap.Input, gap.InputUnreported, gap.OutputPartial = 0, true, true
	for _, e := range []Entry{base, gap} {
		if err := Record(ctx, d, e); err != nil {
			t.Fatal(err)
		}
	}
	rows, _ := Detail(ctx, d, one, workspace, at, at)
	if r := rows[0]; !r.InputPartial || !r.OutputPartial || r.CacheReadPartial || r.CacheWritePartial || *r.InputTokens != 5 {
		t.Fatalf("row = %+v", r)
	}
}

func TestOnlyTheEnginesThatCountCacheReadsInInputSaySo(t *testing.T) {
	for source, engines := range map[string]map[string]bool{
		SourceCLI:   {"codex": true, "antigravity": true, "claude": false, "grok": false, "opencode": false},
		SourceAgent: {"codex": false, "antigravity": false, "ws1-anthropic": false},
	} {
		for engine, want := range engines {
			if got := CacheReadInInput(source, engine); got != want {
				t.Errorf("%s %s = %v, want %v", source, engine, got, want)
			}
		}
	}
}

func TestWorkspaceSpendWithNoPersonAddsUpAndStaysOutOfEveryPersonsView(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	other := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	at := time.Now()
	spend := Entry{NoPerson: true, Workspace: workspace, Source: SourceEmbeddings, Engine: "embedder", Model: "m", Funding: FundingWorkspaceKey, Input: 5, Output: 0, Turns: 1, At: at}
	for range 3 {
		if err := Record(ctx, d, spend); err != nil {
			t.Fatal(err)
		}
	}
	unknown := spend
	unknown.Input, unknown.InputUnreported, unknown.OutputUnreported = 0, true, true
	if err := Record(ctx, d, unknown); err != nil {
		t.Fatal(err)
	}
	if err := Record(ctx, d, Entry{User: one, Workspace: workspace, Source: SourceEmbeddings, Engine: "embedder", Model: "m", Funding: FundingWorkspaceKey, Input: 1, Turns: 1, At: at}); err != nil {
		t.Fatal(err)
	}
	if err := Record(ctx, d, Entry{NoPerson: true, Workspace: other, Source: SourceEmbeddings, Engine: "embedder", Model: "m", Input: 2, Turns: 1, At: at}); err != nil {
		t.Fatal(err)
	}

	var rows, turns, input int64
	if err := d.QueryRow(`SELECT count(*), sum(turns), sum(input_tokens) FROM agent_usage_daily WHERE user_id IS NULL AND workspace_id = ?`, workspace).Scan(&rows, &turns, &input); err != nil {
		t.Fatal(err)
	}
	if rows != 1 || turns != 4 || input != 15 {
		t.Fatalf("workspace rows = %d, turns %d, input %d, want one row adding up to 4 turns and 15 tokens", rows, turns, input)
	}
	from, to := at.AddDate(0, 0, -1), at.AddDate(0, 0, 1)
	days, err := Daily(ctx, d, one, workspace, from, to)
	if err != nil || len(days) != 1 || days[0].Turns != 1 || days[0].InputTokens != 1 {
		t.Fatalf("the person's daily view = %+v, %v", days, err)
	}
	detail, err := Detail(ctx, d, one, workspace, from, to)
	if err != nil || len(detail) != 1 || detail[0].Turns != 1 {
		t.Fatalf("the person's detail = %+v, %v", detail, err)
	}
}

func TestWorkspaceSpendWithNoPersonIsRefusedWhereItMakesNoSense(t *testing.T) {
	d := open(t)
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	base := Entry{NoPerson: true, Workspace: workspace, Source: SourceEmbeddings, Engine: "embedder", Input: 1, Turns: 1, At: time.Now()}
	for name, mutate := range map[string]func(*Entry){
		"a person as well":  func(e *Entry) { e.User = one },
		"a person's source": func(e *Entry) { e.Source = SourceCLI },
		"dictation":         func(e *Entry) { e.Source = SourceDictation },
		"a turn to claim":   func(e *Entry) { e.Turn = "c1-t1" },
		"no workspace":      func(e *Entry) { e.Workspace = 0 },
		"no person flagged": func(e *Entry) { e.NoPerson = false },
	} {
		e := base
		mutate(&e)
		if err := Record(context.Background(), d, e); err == nil {
			t.Errorf("an entry with %s was recorded", name)
		}
	}
	if _, err := d.Exec(`INSERT INTO agent_usage_daily (user_id, workspace_id, day, source, engine) VALUES (NULL, ?, '2026-12-01', 'cli', 'x')`, workspace); err == nil {
		t.Error("the table accepted a person's source with no person")
	}
	if err := Record(context.Background(), d, base); err != nil {
		t.Fatal(err)
	}
}

func TestWorkspaceSpendSurvivesAPersonsDeletionAndGoesWithItsWorkspace(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace, other := workspaceOf(t, d), workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	for _, ws := range []int64{workspace, other} {
		if err := Record(ctx, d, Entry{NoPerson: true, Workspace: ws, Source: SourceEmbeddings, Engine: "e", Input: 1, Turns: 1, At: time.Now()}); err != nil {
			t.Fatal(err)
		}
	}
	if err := Record(ctx, d, Entry{User: one, Workspace: workspace, Source: SourceCLI, Engine: "claude", Input: 1, Turns: 1, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	if _, err := d.Exec(`DELETE FROM users WHERE id = ?`, one); err != nil {
		t.Fatal(err)
	}
	var n int
	if err := d.QueryRow(`SELECT count(*) FROM agent_usage_daily WHERE workspace_id = ?`, workspace).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows after the person's deletion = %d, %v, want the workspace's one", n, err)
	}
	if _, err := d.Exec(`DELETE FROM workspaces WHERE id = ?`, workspace); err != nil {
		t.Fatal(err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM agent_usage_daily`).Scan(&n); err != nil || n != 1 {
		t.Fatalf("rows after the workspace's deletion = %d, %v, want the other workspace's", n, err)
	}
}

func TestWorkspaceSpendIsPrunedPastRetentionWithoutTouchingPeople(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	old := time.Now().UTC().AddDate(0, 0, -401)
	if err := Record(ctx, d, Entry{NoPerson: true, Workspace: workspace, Source: SourceEmbeddings, Engine: "e", Input: 1, Turns: 1, At: old}); err != nil {
		t.Fatal(err)
	}
	if err := Record(ctx, d, Entry{User: one, Workspace: workspace, Source: SourceCLI, Engine: "claude", Input: 1, Turns: 1, At: old.AddDate(0, 0, 3)}); err != nil {
		t.Fatal(err)
	}
	if err := Record(ctx, d, Entry{NoPerson: true, Workspace: workspace, Source: SourceEmbeddings, Engine: "e", Input: 1, Turns: 1, At: time.Now()}); err != nil {
		t.Fatal(err)
	}
	var stale, kept int
	if err := d.QueryRow(`SELECT count(*) FROM agent_usage_daily WHERE user_id IS NULL AND day < ?`, time.Now().UTC().AddDate(0, 0, -400).Format("2006-01-02")).Scan(&stale); err != nil || stale != 0 {
		t.Fatalf("workspace rows past retention = %d, %v", stale, err)
	}
	if err := d.QueryRow(`SELECT count(*) FROM agent_usage_daily`).Scan(&kept); err != nil || kept != 2 {
		t.Fatalf("rows kept = %d, %v, want the person's recent one and the workspace's new one", kept, err)
	}
}

func TestADailyRowAtTheTopOfTheRangeSaturatesInsteadOfLosingTheTurn(t *testing.T) {
	d := open(t)
	ctx := context.Background()
	workspace := workspaceOf(t, d)
	one := user(t, d, "one@example.test")
	const top = int64(9223372036854775807)
	at := time.Now()
	for _, e := range []Entry{
		{User: one, Workspace: workspace, Source: SourceCLI, Engine: "claude", Input: top, Output: top - 1, CacheRead: count(top), CacheWrite: count(top), Turns: 1, At: at},
		{User: one, Workspace: workspace, Source: SourceCLI, Engine: "claude", Input: 5, Output: 5, CacheRead: count(5), CacheWrite: count(top), Turns: 1, At: at},
		{NoPerson: true, Workspace: workspace, Source: SourceEmbeddings, Engine: "e", Input: top, Turns: top, At: at},
		{NoPerson: true, Workspace: workspace, Source: SourceEmbeddings, Engine: "e", Input: top, Turns: 1, At: at},
	} {
		if err := Record(ctx, d, e); err != nil {
			t.Fatalf("recording %+v: %v", e, err)
		}
	}
	var input, output, read, write, turns int64
	if err := d.QueryRow(`SELECT input_tokens, output_tokens, cache_read_tokens, cache_write_tokens, turns FROM agent_usage_daily WHERE user_id = ?`, one).
		Scan(&input, &output, &read, &write, &turns); err != nil {
		t.Fatal(err)
	}
	if input != top || output != top || read != top || write != top || turns != 2 {
		t.Fatalf("row = %d %d %d %d %d, want every count saturated at the top and the turns added", input, output, read, write, turns)
	}
	var wsTurns int64
	if err := d.QueryRow(`SELECT turns FROM agent_usage_daily WHERE user_id IS NULL`).Scan(&wsTurns); err != nil || wsTurns != top {
		t.Fatalf("workspace turns = %d, %v", wsTurns, err)
	}
}

func TestReportedCountsAreAnIntegerInTheValidRangeOrNothing(t *testing.T) {
	reported := ParseReported([]byte(`{"a": 7, "b": 7.5, "c": -1, "d": 9223372036854775808, "e": "7", "f": null, "g": 1e3, "h": 1099511627776, "i": 1099511627777, "j": 0, "k": true, "t": "tokens", "u": 4}`))
	for name, want := range map[string]*int64{
		"a": count(7), "b": nil, "c": nil, "d": nil, "e": nil, "f": nil, "g": nil, "h": count(1 << 40), "i": nil, "j": count(0), "k": nil, "missing": nil,
	} {
		got := reported.Count(name)
		if (got == nil) != (want == nil) || got != nil && *got != *want {
			t.Errorf("count %s = %v, want %v", name, got, want)
		}
	}
	if !reported.Has("b") || reported.Has("f") || reported.Has("missing") {
		t.Error("Has doesn't tell an invalid count from an absent one")
	}
	if text, ok := reported.Text("t"); !ok || text != "tokens" {
		t.Errorf("text = %q, %v", text, ok)
	}
	if _, ok := reported.Text("u"); ok {
		t.Error("a number was read as text")
	}
	for _, raw := range []string{``, `"lots"`, `[1]`, `7`, `null`} {
		if ParseReported([]byte(raw)).Present() {
			t.Errorf("%q is not a usage object", raw)
		}
	}
}
