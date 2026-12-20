package retention_test

import (
	"context"
	"database/sql"
	"fmt"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/db/dbtest"
	"taskto.ai/taskto/internal/retention"
)

const day = 24 * time.Hour

var now = time.Date(2026, 12, 20, 9, 0, 0, 0, time.UTC)

func resolved(server retention.Decision, windows ...retention.SpaceWindow) []any {
	return retention.Resolve(server, windows, now).Args()
}

func TestTheServersCutoffIsTheDefaultAndOffLeavesNone(t *testing.T) {
	args := resolved(retention.Decision{Keep: 90 * day})
	if args[1] != retention.Stamp(now.Add(-90*day)) {
		t.Fatalf("the default cutoff is %v", args[1])
	}
	if !retention.Resolve(retention.Decision{}, nil, now).None() {
		t.Fatal("a server that keeps for ever with no window has a cutoff")
	}
	if args := resolved(retention.Decision{}, window(1, 30)); args[1] != nil || !strings.Contains(args[0].(string), `"space":1`) {
		t.Fatalf("a window under a server that keeps for ever: %v", args)
	}
}

func window(space int64, days int) retention.SpaceWindow {
	return retention.SpaceWindow{Space: space, Generation: 1, Keep: time.Duration(days) * day, ChangedAt: now.Add(-10 * day), Version: 1, Finished: 1}
}

func TestAWindowNotShorterThanTheServersIsLeftOut(t *testing.T) {
	for _, days := range []int{90, 120} {
		if got := resolved(retention.Decision{Keep: 90 * day}, window(1, days))[0]; got != "[]" {
			t.Fatalf("a window of %d days under a server of 90 is applied: %v", days, got)
		}
	}
	if got := resolved(retention.Decision{Keep: 90 * day}, window(1, 89))[0]; got == "[]" {
		t.Fatal("a window of 89 days under a server of 90 is left out")
	}
}

func TestAWindowInItsFirstPassIsBoundedAtItsConfirmedMomentAndThenAtNow(t *testing.T) {
	w := window(1, 30)
	w.Finished = 0
	w.ChangedAt = now.Add(-2 * day)
	want := `"cutoff":"` + retention.Stamp(now.Add(-2*day-30*day)) + `"`
	if got := resolved(retention.Decision{Keep: 90 * day}, w)[0].(string); !strings.Contains(got, want) {
		t.Fatalf("the first pass cuts at %v, want %s", got, want)
	}
	w.Finished = 1
	want = `"cutoff":"` + retention.Stamp(now.Add(-30*day)) + `"`
	if got := resolved(retention.Decision{Keep: 90 * day}, w)[0].(string); !strings.Contains(got, want) {
		t.Fatalf("a finished window cuts at %v, want %s", got, want)
	}
}

func TestTheLaterOfTheServersAndTheWindowsCutoffWins(t *testing.T) {
	w := window(1, 30)
	w.Finished = 0
	w.ChangedAt = now.Add(-2 * day)
	server := retention.Decision{Keep: 60 * day, AsOf: now.Add(-1 * day), Revision: 1}
	want := `"cutoff":"` + retention.Stamp(now.Add(-2*day-30*day)) + `"`
	if got := resolved(server, w)[0].(string); !strings.Contains(got, want) {
		t.Fatalf("got %v, want %s", got, want)
	}
	server = retention.Decision{Keep: 45 * day, AsOf: now.Add(-1 * day), Revision: 1}
	w.ChangedAt = now.Add(-40 * day)
	want = `"cutoff":"` + retention.Stamp(now.Add(-1*day-45*day)) + `"`
	if got := resolved(server, w)[0].(string); !strings.Contains(got, want) {
		t.Fatalf("a window confirmed long ago, still pending, got %v, want the server's later cutoff %s", got, want)
	}
}

type fixture struct {
	t     *testing.T
	db    *sql.DB
	ws    int64
	space int64
	user  int64
}

func newFixture(t *testing.T) *fixture {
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
	f := &fixture{t: t, db: d}
	f.ws = f.scalar(`INSERT INTO workspaces (name) VALUES ('One') RETURNING id`)
	f.user = f.scalar(`INSERT INTO users (email, name, password_hash) VALUES ('ann@example.com', 'Ann', 'x') RETURNING id`)
	f.space = f.shared("Team")
	return f
}

func (f *fixture) scalar(q string, args ...any) int64 {
	f.t.Helper()
	var v int64
	if err := f.db.QueryRow(q, args...).Scan(&v); err != nil {
		f.t.Fatal(err)
	}
	return v
}

func (f *fixture) exec(q string, args ...any) error {
	_, err := f.db.Exec(q, args...)
	return err
}

func (f *fixture) must(q string, args ...any) {
	f.t.Helper()
	if err := f.exec(q, args...); err != nil {
		f.t.Fatal(err)
	}
}

func (f *fixture) shared(name string) int64 {
	return f.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', ?) RETURNING id`, f.ws, name)
}

func (f *fixture) window(space int64, days int) {
	f.must(`INSERT INTO space_retention (space_id, workspace_id, space_generation, keep_days, version, updated_at)
		SELECT id, workspace_id, generation, ?, 1, ? FROM spaces WHERE id = ?`, days, retention.Stamp(now.Add(-day)), space)
}

func (f *fixture) windows() []retention.SpaceWindow {
	f.t.Helper()
	got, err := retention.SpaceWindows(context.Background(), f.db)
	if err != nil {
		f.t.Fatal(err)
	}
	return got
}

func TestTheWindowsOfAPrivateSpaceAClearedWindowAndAHeldSpaceAreReadAsTheyAre(t *testing.T) {
	f := newFixture(t)
	f.window(f.space, 30)
	cleared := f.shared("Cleared")
	f.window(cleared, 30)
	f.must(`UPDATE space_retention SET keep_days = NULL, version = 2 WHERE space_id = ?`, cleared)
	held := f.shared("Held")
	f.window(held, 20)
	f.must(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation) SELECT workspace_id, 'space', id, generation FROM spaces WHERE id = ?`, held)
	got := f.windows()
	if len(got) != 2 || got[0].Space != f.space || got[0].Held || got[1].Space != held || !got[1].Held {
		t.Fatalf("windows: %+v", got)
	}
	if !got[0].Pending() || got[0].Keep != 30*day {
		t.Fatalf("a window nothing has swept is not pending: %+v", got[0])
	}
}

func TestEndingAPassMarksOnlyTheVersionItReadAndNeverAHeldSpacesWindow(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.window(f.space, 30)
	held := f.shared("Held")
	f.window(held, 30)
	f.must(`INSERT INTO legal_holds (workspace_id, kind, space_id, space_generation) SELECT workspace_id, 'space', id, generation FROM spaces WHERE id = ?`, held)
	read := retention.Resolve(retention.Decision{Keep: 90 * day}, f.windows(), now)
	f.must(`UPDATE space_retention SET keep_days = 25, version = 2, updated_by = ? WHERE space_id = ?`, f.user, f.space)
	if err := read.End(ctx, f.db, now); err != nil {
		t.Fatal(err)
	}
	if got := f.scalar(`SELECT finished_version FROM space_retention_passes WHERE space_id = ?`, f.space); got != 1 {
		t.Fatalf("a pass that read version 1 ended version %d", got)
	}
	if n := f.scalar(`SELECT count(*) FROM space_retention_passes WHERE space_id = ?`, held); n != 0 {
		t.Fatal("a pass ended a held space's window")
	}
	if !f.windows()[0].Pending() {
		t.Fatal("a window changed while the pass ran is no longer pending")
	}
	again := retention.Resolve(retention.Decision{Keep: 90 * day}, f.windows(), now)
	if err := again.End(ctx, f.db, now); err != nil {
		t.Fatal(err)
	}
	if f.windows()[0].Pending() {
		t.Fatal("the second pass did not end the version")
	}
}

func TestASpaceThatGetsTheIdBackInheritsNoWindowAndNoPass(t *testing.T) {
	ctx := context.Background()
	f := newFixture(t)
	f.window(f.space, 30)
	read := retention.Resolve(retention.Decision{Keep: 90 * day}, f.windows(), now)
	if err := read.End(ctx, f.db, now); err != nil {
		t.Fatal(err)
	}
	was := f.scalar(`SELECT generation FROM spaces WHERE id = ?`, f.space)
	f.must(`DELETE FROM spaces WHERE id = ?`, f.space)
	f.must(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Again')`, f.space, f.ws)
	if got := f.scalar(`SELECT generation FROM spaces WHERE id = ?`, f.space); got == was {
		t.Fatal("the space has the generation it had")
	}
	if len(f.windows()) != 0 {
		t.Fatalf("a window of the old space is read for the new one: %+v", f.windows())
	}
	if n := f.scalar(`SELECT count(*) FROM space_retention_passes`); n != 0 {
		t.Fatal("the pass of the old space is still there")
	}
	if err := f.exec(`INSERT INTO space_retention_passes (space_id, space_generation, finished_version) VALUES (?, ?, 1)`, f.space, was); err == nil {
		t.Fatal("a pass was written for the generation the space no longer has")
	}
}

func TestTheEndOfAPassCannotBeReplacedDeletedOrWrittenBackwards(t *testing.T) {
	f := newFixture(t)
	f.window(f.space, 30)
	f.must(`UPDATE space_retention SET version = 2, updated_by = ? WHERE space_id = ?`, f.user, f.space)
	f.must(`UPDATE space_retention SET version = 3, updated_by = ? WHERE space_id = ?`, f.user, f.space)
	generation := f.scalar(`SELECT generation FROM spaces WHERE id = ?`, f.space)
	f.must(`INSERT INTO space_retention_passes (space_id, space_generation, finished_version) VALUES (?, ?, 2)`, f.space, generation)
	for name, q := range map[string]string{
		"insert or replace":      `INSERT OR REPLACE INTO space_retention_passes (space_id, space_generation, finished_version) VALUES (%d, %d, 3)`,
		"a second row":           `INSERT INTO space_retention_passes (space_id, space_generation, finished_version) VALUES (%d, %d, 3)`,
		"a delete":               `DELETE FROM space_retention_passes WHERE space_id = %d AND space_generation = %d`,
		"a step back":            `UPDATE space_retention_passes SET finished_version = 1 WHERE space_id = %d AND space_generation = %d`,
		"no step":                `UPDATE space_retention_passes SET finished_version = 2 WHERE space_id = %d AND space_generation = %d`,
		"past the window":        `UPDATE space_retention_passes SET finished_version = 4 WHERE space_id = %d AND space_generation = %d`,
		"another generation":     `UPDATE space_retention_passes SET space_generation = space_generation + 1 WHERE space_id = %d AND space_generation = %d`,
		"an end for no window":   `INSERT INTO space_retention_passes (space_id, space_generation, finished_version) VALUES (%d, %d, 1)`,
		"an end past the window": `INSERT INTO space_retention_passes (space_id, space_generation, finished_version) VALUES (%d, %d, 9)`,
	} {
		space, gen := f.space, generation
		if strings.Contains(name, "no window") {
			space = f.shared("Bare")
			gen = f.scalar(`SELECT generation FROM spaces WHERE id = ?`, space)
		}
		if err := f.exec(fmt.Sprintf(q, space, gen)); err == nil {
			t.Errorf("%s was accepted", name)
		}
	}
	if got := f.scalar(`SELECT finished_version FROM space_retention_passes WHERE space_id = ?`, f.space); got != 2 {
		t.Fatalf("the pass is at %d after the refused writes", got)
	}
	f.must(`UPDATE space_retention_passes SET finished_version = 3 WHERE space_id = ?`, f.space)
	f.must(`DELETE FROM spaces WHERE id = ?`, f.space)
	if n := f.scalar(`SELECT count(*) FROM space_retention_passes`); n != 0 {
		t.Fatal("a pass outlived its space")
	}
}

func TestASpacesCutoffIsTheOneTheSweepUses(t *testing.T) {
	pending := window(2, 30)
	pending.Finished = 0
	pending.ChangedAt = now.Add(-2 * day)
	c := retention.Resolve(retention.Decision{Keep: 90 * day}, []retention.SpaceWindow{window(1, 30), pending, window(3, 120)}, now)
	for _, tc := range []struct {
		space int64
		want  time.Time
	}{
		{1, now.Add(-30 * day)},
		{2, now.Add(-32 * day)},
		{3, now.Add(-90 * day)},
		{4, now.Add(-90 * day)},
	} {
		if got, ok := c.ForSpace(tc.space, 1); !ok || !got.Equal(tc.want) {
			t.Fatalf("space %d: %v, %v, want %v", tc.space, got, ok, tc.want)
		}
	}
	if _, ok := retention.Resolve(retention.Decision{}, nil, now).ForSpace(4, 1); ok {
		t.Fatal("a server that keeps for ever gave a space a cutoff")
	}
	if got, ok := retention.Resolve(retention.Decision{}, []retention.SpaceWindow{window(1, 30)}, now).ForSpace(1, 1); !ok || !got.Equal(now.Add(-30*day)) {
		t.Fatalf("a window under a server that keeps for ever: %v, %v", got, ok)
	}
}
