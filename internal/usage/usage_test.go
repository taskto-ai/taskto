package usage

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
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
