package main

import (
	"bytes"
	"database/sql"
	"path/filepath"
	"strconv"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/routines"
	"taskto.ai/taskto/internal/schedule"
)

type routineServer struct {
	svc *routines.Service
	sch *schedule.Service
}

func startRoutines(t *testing.T, d *sql.DB, now time.Time) routineServer {
	t.Helper()
	clock := func() time.Time { return now }
	s := routineServer{svc: routines.New(d).WithClock(clock), sch: schedule.New(d, access.New(d, nil), schedule.Options{Clock: clock})}
	if err := s.svc.Enable(s.sch); err != nil {
		t.Fatal(err)
	}
	if err := s.svc.Reconcile(t.Context()); err != nil {
		t.Fatal(err)
	}
	s.sch.RunDue(t.Context())
	return s
}

func TestARestoredServerRunsNoRoutineUntilItsOwnerTurnsItOn(t *testing.T) {
	ctx := t.Context()
	dir, member := removalsDataDir(t)
	live, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	now := time.Now().UTC()
	before := startRoutines(t, live, now)
	calendar := schedule.Calendar{EveryMin: 60, Zone: "UTC"}
	var made []routines.Routine
	for _, title := range []string{"Paused later", "Deleted later", "Paused before"} {
		r, err := before.svc.Create(ctx, 1, member, routines.Input{Title: title, Prompt: "p", Calendar: calendar, Notify: routines.NotifyAgent})
		if err != nil {
			t.Fatal(err)
		}
		made = append(made, r)
	}
	yes, no := true, false
	if _, err := before.svc.Update(ctx, 1, member, made[2].ID, routines.Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	archive, env := archiveOfDir(t, dir)
	if _, err := before.svc.Update(ctx, 1, member, made[0].ID, routines.Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	if err := before.svc.Delete(ctx, 1, member, made[1].ID); err != nil {
		t.Fatal(err)
	}

	restore := func(dir string) error {
		var stderr bytes.Buffer
		return runRestore(ctx, []string{"-without-removals-log", "-data-dir", dir, archive}, env, nil, &stderr)
	}
	const notices = `SELECT count(*) FROM notifications WHERE kind = 'routine_disabled'`
	first := filepath.Join(t.TempDir(), "first")
	for _, target := range []string{first, filepath.Join(t.TempDir(), "second")} {
		if err := restore(target); err != nil {
			t.Fatal(err)
		}
		d := restoredDB(t, target)
		if n := count(t, d, `SELECT count(*) FROM routines WHERE paused_at IS NOT NULL AND paused_reason = CASE id WHEN ? THEN '' ELSE 'restore' END`, made[2].ID); n != 3 {
			t.Fatalf("%d of 3 routines are paused as they should be before the first start", n)
		}
		if n := count(t, d, notices+` AND user_id = ?`, member); n != 1 {
			t.Fatalf("%d notices", n)
		}
	}

	d := restoredDB(t, first)
	later := now.Add(3 * time.Hour)
	const runs = `SELECT count(*) FROM routine_runs`
	s := startRoutines(t, d, later)
	if n := count(t, d, runs); n != 0 {
		t.Fatalf("the first start ran %d routines", n)
	}
	if _, err := s.svc.Update(ctx, 1, member, made[0].ID, routines.Patch{Paused: &no}); err != nil {
		t.Fatal(err)
	}
	if err := restore(first); err == nil || !strings.Contains(err.Error(), "isn't empty") {
		t.Fatalf("a second restore over the first = %v", err)
	}
	startRoutines(t, d, later.Add(2*time.Hour))
	if n := count(t, d, runs+` WHERE routine_id = ?`, made[0].ID); n != 1 || count(t, d, runs) != 1 {
		t.Fatalf("%d runs of the one routine its owner turned on", n)
	}
	if on, all := count(t, d, `SELECT count(*) FROM routines WHERE paused_at IS NULL AND id = ?`, made[0].ID), count(t, d, notices); on != 1 || all != 1 {
		t.Fatalf("after a restart: %d on, %d notices", on, all)
	}
}

func TestARestoreTellsTheOwnerOfARoutineWhoseLastRunWasNotSent(t *testing.T) {
	ctx := t.Context()
	dir, member := removalsDataDir(t)
	live, err := db.Open(ctx, filepath.Join(dir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer live.Close()
	now := time.Now().UTC()
	s := startRoutines(t, live, now.AddDate(0, 0, -3))
	r, err := s.svc.Create(ctx, 1, member, routines.Input{
		Title: "Once", Prompt: "p", OnceOn: now.AddDate(0, 0, -1).Format(time.DateOnly),
		Calendar: schedule.Calendar{At: "08:00", Zone: "UTC"}, Notify: routines.NotifyAgent,
	})
	if err != nil {
		t.Fatal(err)
	}
	for _, q := range []string{
		`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, 'routine:last', 'starting')`,
		`UPDATE routines SET final_run_id = (SELECT id FROM routine_runs) WHERE id = ?`,
	} {
		if _, err := live.ExecContext(ctx, q, r.ID); err != nil {
			t.Fatal(err)
		}
	}
	archive, env := archiveOfDir(t, dir)
	target := filepath.Join(t.TempDir(), "restored")
	var stderr bytes.Buffer
	if err := runRestore(ctx, []string{"-without-removals-log", "-data-dir", target, archive}, env, nil, &stderr); err != nil {
		t.Fatal(err)
	}
	d := restoredDB(t, target)
	for query, want := range map[string]int64{
		`SELECT count(*) FROM routine_runs`:                                                                                 0,
		`SELECT count(*) FROM routines WHERE paused_at IS NOT NULL AND final_run_id IS NULL`:                                1,
		`SELECT count(*) FROM notifications WHERE kind = 'routine_disabled' AND user_id = ` + strconv.FormatInt(member, 10): 1,
		`SELECT count(*) FROM pragma_foreign_key_check`:                                                                     0,
	} {
		if n := count(t, d, query); n != want {
			t.Errorf("%s = %d, want %d", query, n, want)
		}
	}
}
