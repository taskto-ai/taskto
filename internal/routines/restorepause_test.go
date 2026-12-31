package routines

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"os"
	"path/filepath"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/db"
	"taskto.ai/taskto/internal/notifications"
)

func (w *codingWorld) restoreNotices(user int64) int64 {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ? AND json_extract(ref, '$.result') = 'restore'`,
		user, notifications.KindRoutineDisabled)
}

func (w *codingWorld) got(user int64, r Routine) Routine {
	w.t.Helper()
	got, err := w.svc.Get(w.t.Context(), w.ws, user, r.ID)
	if err != nil {
		w.t.Fatal(err)
	}
	return got
}

func TestARestorePausesEveryActiveRoutineAndTellsEachOwnerOnce(t *testing.T) {
	w := newCodingWorld(t)
	first, second := w.create(w.ann, "First"), w.create(w.ann, "Second")
	coding, plain := w.active(nil), w.create(w.bob, "Plain")
	w.at("2026-12-01T11:30:00Z")
	w.restored()
	for _, r := range []struct {
		owner   int64
		routine Routine
	}{{w.ann, first}, {w.ann, second}, {w.bob, coding}, {w.bob, plain}} {
		got := w.got(r.owner, r.routine)
		if got.PausedAt == nil || got.PausedReason != PauseRestore || got.NextRunAt != nil || got.Version != r.routine.Version+1 {
			t.Fatalf("%s = %+v", r.routine.Title, got)
		}
		w.noRunJob(r.routine, r.owner)
	}
	w.startsAgain()
	w.at("2026-12-02T11:00:05Z")
	w.startsAgain()
	if n := w.scalar(`SELECT count(*) FROM routine_runs`); n != 0 || len(w.st.starts) != 0 {
		t.Fatalf("%d runs and %d starts after the restore", n, len(w.st.starts))
	}
	for _, owner := range []int64{w.ann, w.bob} {
		if n := w.restoreNotices(owner); n != 1 {
			t.Fatalf("%d notices for one owner", n)
		}
	}
	if n := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'routines_paused_by_restore' AND workspace_id = ? AND actor_id IS NULL
		AND json_extract(details, '$.routines') = 4`, w.ws); n != 1 {
		t.Fatalf("%d audit events", n)
	}
}

func TestARoutineTurnedOnAfterARestoreGoesOnWithItsNextOccurrence(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.at("2026-12-01T11:30:00Z")
	w.restored()
	no := false
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Paused: &no}); err != nil {
		t.Fatal(err)
	}
	w.startsAgain()
	if runs := w.runs(r.ID); len(runs) != 0 || len(w.st.starts) != 0 {
		t.Fatalf("a missed occurrence ran: %+v", runs)
	}
	if j := w.runJob(r, w.bob); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
	w.at("2026-12-02T11:00:05Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunRunning {
		t.Fatalf("the next occurrence = %+v", run)
	}
}

func TestARestoreLeavesARoutineThatWasPausedAsItWas(t *testing.T) {
	w := newCodingWorld(t)
	for _, reason := range []string{"", PauseCalls, PauseFailures, PauseAdmin} {
		r := w.create(w.ann, "Paused "+reason)
		w.exec(`UPDATE routines SET paused_at = '2026-11-01T00:00:00.000Z', paused_reason = ? WHERE id = ?`, reason, r.ID)
	}
	w.restored()
	if n := w.scalar(`SELECT count(DISTINCT paused_reason) FROM routines WHERE paused_at = '2026-11-01T00:00:00.000Z' AND version = 1 AND paused_reason <> 'restore'`); n != 4 {
		t.Fatalf("%d of 4 reasons kept", n)
	}
	if n := w.restoreNotices(w.ann); n != 0 {
		t.Fatalf("%d notices though nothing was paused", n)
	}
	if n := w.scalar(`SELECT count(*) FROM audit_events WHERE action = 'routines_paused_by_restore'`); n != 0 {
		t.Fatalf("%d audit events though nothing was paused", n)
	}
}

func TestOnlyTheOwnerTurnsOnWhatARestorePaused(t *testing.T) {
	w := newCodingWorld(t)
	coding, plain := w.active(nil), w.create(w.bob, "Plain")
	w.restored()
	ctx, no := t.Context(), false
	for _, r := range []Routine{coding, plain} {
		if _, err := w.svc.SetEnabled(ctx, w.ws, w.ann, r.ID, true); code(err) != apierr.CodeRoutineRestorePaused {
			t.Fatalf("an admin turned on %s: %v", r.Title, err)
		}
		if _, err := w.svc.Update(ctx, w.ws, w.ann, r.ID, Patch{Paused: &no}); code(err) != apierr.CodeRoutineNotFound {
			t.Fatalf("another member turned on %s: %v", r.Title, err)
		}
		if got := w.got(w.bob, r); got.PausedReason != PauseRestore {
			t.Fatalf("after the refusals %s = %+v", r.Title, got)
		}
		title := r.Title + " renamed"
		if _, err := w.svc.Update(ctx, w.ws, w.bob, plain.ID, Patch{Title: &title}); err != nil {
			t.Fatal(err)
		}
		on, err := w.svc.Update(ctx, w.ws, w.bob, r.ID, Patch{Paused: &no})
		if err != nil || on.PausedAt != nil || on.PausedReason != "" || on.NextRunAt == nil {
			t.Fatalf("turning on %s = %+v, %v", r.Title, on, err)
		}
		w.runJob(r, w.bob)
	}
}

func TestARestoreDropsARunOfTheBuiltInAgentThatWasNotSent(t *testing.T) {
	w := newCodingWorld(t)
	scheduled, manual := w.create(w.ann, "Scheduled"), w.create(w.bob, "Manual")
	yes := true
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, manual.ID, Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	w.st.startErr = conversations.ErrRuntimeDown
	w.at(firstDue)
	w.runDue()
	if _, err := w.svc.RunNow(t.Context(), w.ws, w.bob, manual.ID); err != nil {
		t.Fatal(err)
	}
	if run := w.onlyRun(scheduled.ID); run.state != RunStarting {
		t.Fatalf("run = %+v", run)
	}
	w.st.startErr = nil
	starts := len(w.st.starts)
	w.restored()
	if n := w.countJobs(KindFinish); n != 0 {
		t.Fatalf("%d jobs of runs that were dropped", n)
	}
	w.at("2026-12-01T11:10:00Z")
	w.startsAgain()
	if len(w.st.starts) != starts || w.runCount(scheduled.ID)+w.runCount(manual.ID) != 0 {
		t.Fatalf("%d starts more, runs %+v %+v", len(w.st.starts)-starts, w.runs(scheduled.ID), w.runs(manual.ID))
	}
}

func TestARestoreFollowsARunOfTheBuiltInAgentThatWasSent(t *testing.T) {
	for name, state := range map[string]string{"recorded": RunRunning, "the answer lost": RunStarting} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.create(w.ann, "Sent")
			w.st.lostReply = state == RunStarting
			w.at(firstDue)
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != state {
				t.Fatalf("run = %+v", run)
			}
			starts := len(w.st.starts)
			w.restored()
			if run := w.onlyRun(r.ID); run.state != RunRunning {
				t.Fatalf("after the restore run = %+v", run)
			}
			w.st.outcome = conversations.Outcome{Settled: true, Status: settledStatus}
			w.at("2026-12-01T11:10:00Z")
			w.startsAgain()
			w.at("2026-12-01T11:12:00Z")
			w.startsAgain()
			if run := w.onlyRun(r.ID); run.state != RunDone || w.st.submitted != 1 || len(w.st.starts) != starts {
				t.Fatalf("run = %+v, %d turns sent, %d starts more", run, w.st.submitted, len(w.st.starts)-starts)
			}
			if got := w.got(w.ann, r); got.PausedReason != PauseRestore {
				t.Fatalf("routine = %+v", got)
			}
		})
	}
}

func TestARunWhoseMessageTheRestoredAgentDoesNotKnowEndsAsUnknown(t *testing.T) {
	w := newCodingWorld(t)
	r := w.create(w.ann, "Sent")
	w.st.lostReply = true
	w.at(firstDue)
	w.runDue()
	w.restored()
	w.st.outcomeErr = conversations.ErrGone
	w.at("2026-12-01T11:10:00Z")
	w.startsAgain()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %+v", run)
	}
	if len(w.st.starts) != 1 || len(w.st.stops) != 0 {
		t.Fatalf("%d starts, %d stops", len(w.st.starts), len(w.st.stops))
	}
	if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?`, w.ann, notifications.KindRoutineFailed); n != 1 {
		t.Fatalf("%d notices of the run", n)
	}
}

func TestARestoreStillEndsTheUnsentRunOfACodingAgentAndSaysSo(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.st.startErr = conversations.ErrRuntimeDown
	w.at(firstDue)
	w.runDue()
	w.restored()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %+v", run)
	}
}

func TestARestoreEndsAScheduleWithNoOtherRun(t *testing.T) {
	for name, tc := range map[string]struct {
		run, unsent bool
		told        int64
	}{"its last run missed": {told: 1}, "its last run going": {run: true}, "its last run not sent": {run: true, unsent: true, told: 1}} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			in := input("Once")
			in.OnceOn, in.Calendar.Days = "2026-12-01", nil
			r, err := w.svc.Create(t.Context(), w.ws, w.ann, in)
			if err != nil {
				t.Fatal(err)
			}
			w.at("2026-12-01T11:30:00Z")
			if tc.unsent {
				w.st.startErr = conversations.ErrRuntimeDown
			}
			if tc.run {
				w.runDue()
				if n := w.scalar(`SELECT count(*) FROM routines JOIN routine_runs ON routine_runs.id = final_run_id`); n != 1 {
					t.Fatal("the run isn't the schedule's last one")
				}
			}
			w.restored()
			got := w.got(w.ann, r)
			if got.PausedAt == nil || got.PausedReason != "" || !got.Ended {
				t.Fatalf("routine = %+v", got)
			}
			if n := w.restoreNotices(w.ann); n != tc.told {
				t.Fatalf("%d notices, want %d", n, tc.told)
			}
		})
	}
}

func databaseOfMigration(t *testing.T, last string) *sql.DB {
	t.Helper()
	d, err := db.Open(t.Context(), filepath.Join(t.TempDir(), db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(func() { _ = d.Close() })
	names, err := filepath.Glob("../db/migrations/*.sql")
	if err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		if filepath.Base(name)[:4] > last {
			break
		}
		raw, err := os.ReadFile(name)
		if err != nil {
			t.Fatal(err)
		}
		tx, err := d.Begin()
		if err != nil {
			t.Fatal(err)
		}
		if _, err := tx.Exec(string(raw)); err != nil {
			t.Fatalf("%s: %v", name, errors.Join(err, tx.Rollback()))
		}
		if err := tx.Commit(); err != nil {
			t.Fatal(err)
		}
	}
	return d
}

func TestARestorePausesTheRoutinesOfAnOlderBackup(t *testing.T) {
	for _, last := range []string{"0093", "0094", "0296", "0393", "0407"} {
		t.Run(last, func(t *testing.T) {
			t.Parallel()
			d := databaseOfMigration(t, last)
			for _, q := range []string{
				`INSERT INTO users (id, email, name, password_hash) VALUES (1, 'ann@example.com', 'N', 'x')`,
				`INSERT INTO workspaces (id, name) VALUES (1, 'One')`,
				`INSERT INTO memberships (workspace_id, user_id, role) VALUES (1, 1, 'member')`,
			} {
				if _, err := d.Exec(q); err != nil {
					t.Fatal(err)
				}
			}
			hasRoutines := last != "0093"
			if hasRoutines {
				for _, q := range []string{
					`INSERT INTO routines (id, workspace_id, owner_id, title, prompt, calendar, notify)
						VALUES (1, 1, 1, 'Old', 'p', '{"days":["mon"],"at":"08:00","time_zone":"UTC"}', 'agent')`,
					`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (1, 'routine:1:1', 'starting')`,
				} {
					if _, err := d.Exec(q); err != nil {
						t.Fatal(err)
					}
				}
			}
			if last >= "0393" {
				if _, err := d.Exec(`UPDATE routines SET final_run_id = (SELECT id FROM routine_runs)`); err != nil {
					t.Fatal(err)
				}
			}
			asARestore(t, d, func(tx *sql.Tx) error {
				return cmp.Or(PauseRestored(context.Background(), tx), EndRestored(context.Background(), tx))
			})
			if !hasRoutines {
				return
			}
			var active, runs, notices int
			if err := d.QueryRow(`SELECT (SELECT count(*) FROM routines WHERE paused_at IS NULL), (SELECT count(*) FROM routine_runs), (SELECT count(*) FROM notifications)`).Scan(&active, &runs, &notices); err != nil {
				t.Fatal(err)
			}
			if active != 0 || runs != 0 || notices != 1 {
				t.Fatalf("%d active, %d runs, %d notices", active, runs, notices)
			}
		})
	}
}
