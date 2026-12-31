package routines

import (
	"cmp"
	"context"
	"database/sql"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/unattended"
)

func (w *codingWorld) restored() {
	w.t.Helper()
	asARestore(w.t, w.db, func(tx *sql.Tx) error {
		ctx := w.t.Context()
		return cmp.Or(unattended.Restored(ctx, tx), w.svc.pauseRestored(ctx, tx), w.svc.endRestored(ctx, tx))
	})
}

func asARestore(t *testing.T, d *sql.DB, step func(tx *sql.Tx) error) {
	t.Helper()
	ctx := t.Context()
	conn, err := d.Conn(ctx)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = conn.Close() }()
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = OFF`); err != nil {
		t.Fatal(err)
	}
	tx, err := conn.BeginTx(ctx, nil)
	if err != nil {
		t.Fatal(err)
	}
	if err := step(tx); err != nil {
		t.Fatal(errors.Join(err, tx.Rollback()))
	}
	if err := tx.Commit(); err != nil {
		t.Fatal(err)
	}
	var broken int
	if err := conn.QueryRowContext(ctx, `SELECT count(*) FROM pragma_foreign_key_check`).Scan(&broken); err != nil || broken != 0 {
		t.Fatalf("%d references to rows the restore removed, %v", broken, err)
	}
	if _, err := conn.ExecContext(ctx, `PRAGMA foreign_keys = ON`); err != nil {
		t.Fatal(err)
	}
}

func (w *codingWorld) startsAgain() {
	w.t.Helper()
	if err := w.svc.Reconcile(context.Background()); err != nil {
		w.t.Fatal(err)
	}
	w.runDue()
}

func TestARestoreEndsEveryUnfinishedRunOfACodingAgent(t *testing.T) {
	for name, begin := range map[string]func(w *codingWorld, r Routine) *unattended.Work{
		"no conversation yet": func(w *codingWorld, r Routine) *unattended.Work {
			w.st.startErr = conversations.ErrRuntimeDown
			w.at(firstDue)
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != RunStarting {
				t.Fatalf("run = %+v", run)
			}
			w.st.startErr = nil
			return nil
		},
		"the turn not claimed yet": func(w *codingWorld, r Routine) *unattended.Work {
			turn := w.started(r)
			return &turn
		},
		"the turn started": func(w *codingWorld, r Routine) *unattended.Work {
			turn := w.claimedRun(r)
			return &turn
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			turn := begin(w, r)
			starts := len(w.st.starts)
			w.at("2026-12-01T11:10:00Z")
			w.restored()
			run := w.onlyRun(r.ID)
			if run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) || run.finished == nil {
				t.Fatalf("run = %+v", run)
			}
			if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?`, w.bob, notifications.KindRoutineFailed); n != 1 {
				t.Fatalf("%d notices for the owner", n)
			}
			if turn != nil {
				if err := w.allowed(*turn); !errors.Is(err, ErrRunOver) {
					t.Fatalf("allowed = %v", err)
				}
			}
			if turn != nil && name == "the turn started" {
				w.finishTurn(*turn)
			}
			w.at("2026-12-01T11:20:00Z")
			w.startsAgain()
			if again := w.onlyRun(r.ID); again.state != run.state || again.code != run.code || len(w.st.starts) != starts {
				t.Fatalf("after the restore: %+v, %d starts more", again, len(w.st.starts)-starts)
			}
		})
	}
}

func TestARestoreKeepsNoMoreRunsThanUsual(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	for i := range MaxRuns {
		w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state, started_at, finished_at) VALUES (?, ?, 'done', '2026-11-01T11:00:00.000Z', '2026-11-01T11:01:00.000Z')`, r.ID, "old:"+itoa(int64(i)))
	}
	w.at(firstDue)
	w.runDue()
	w.restored()
	runs := w.runs(r.ID)
	if len(runs) != MaxRuns || runs[len(runs)-1].code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("%d runs kept, the last %+v", len(runs), runs[len(runs)-1])
	}
}

func TestARestoreEndsARunOfABackupFromBeforeRunsCouldBeContinued(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.claimedRun(r)
	w.exec(`DROP TRIGGER routine_asked_with_conversation`)
	w.exec(`ALTER TABLE routine_runs DROP COLUMN asked`)
	w.exec(`ALTER TABLE routine_runs DROP COLUMN sendings`)
	w.exec(`ALTER TABLE routine_runs DROP COLUMN continued`)
	w.restored()
	if n := w.scalar(`SELECT count(*) FROM routine_runs WHERE state = 'failed' AND error_code = ?`, string(apierr.CodeRoutineEffectsUnknown)); n != 1 {
		t.Fatalf("%d runs ended by the restore", n)
	}
}
