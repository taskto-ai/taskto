package routines

import (
	"context"
	"database/sql"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/unattended"
)

func (w *codingWorld) restored() {
	w.t.Helper()
	w.inTx(func(tx *sql.Tx) error {
		return errors.Join(unattended.Restored(w.t.Context(), tx), w.svc.endRestored(w.t.Context(), tx))
	})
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

func TestARestoreSkipsAnOccurrenceThatMayHaveRunSinceTheBackup(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.at("2026-12-01T11:30:00Z")
	w.restored()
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

func TestARestoreKeepsTheNextOccurrenceEvenWhenTheServerStartsAfterIt(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(func(in *Input) { in.EndDate = "2026-12-02" })
	w.at("2026-12-02T10:59:50Z")
	w.restored()
	if j := w.runJob(r, w.bob); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
	w.at("2026-12-02T11:00:10Z")
	w.startsAgain()
	if run := w.onlyRun(r.ID); run.state != RunRunning || len(w.st.starts) != 1 {
		t.Fatalf("run = %+v, %d starts", run, len(w.st.starts))
	}
}

func TestARestoreUsesOneMomentForEverythingItDecides(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(func(in *Input) { in.EndDate = "2026-12-02" })
	moment := time.Date(2026, 12, 2, 10, 59, 59, 0, time.UTC)
	w.svc.WithClock(func() time.Time {
		moment = moment.Add(time.Second)
		return moment.Add(-time.Second)
	})
	w.restored()
	if j := w.runJob(r, w.bob); runAt(j) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next = %+v", j)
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

func TestARestoreKeepsAnOccurrenceThatIsNotDueYet(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	before := w.runJob(r, w.bob)
	w.restored()
	if after := w.runJob(r, w.bob); after.ID != before.ID || after.Revision != before.Revision {
		t.Fatalf("job = %+v, was %+v", after, before)
	}
}

func TestARestoreEndsAScheduleWhoseLastOccurrenceItSkips(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(func(in *Input) {
		in.OnceOn = "2026-12-01"
		in.Calendar.Days = nil
	})
	w.at("2026-12-01T11:30:00Z")
	w.restored()
	w.startsAgain()
	got, err := w.svc.Get(t.Context(), w.ws, w.bob, r.ID)
	if err != nil || got.PausedAt == nil || !got.Ended || len(w.st.starts) != 0 {
		t.Fatalf("routine = %+v, %v", got, err)
	}
}

func TestARestoreLeavesTheBuiltInAgentsRoutinesAlone(t *testing.T) {
	w := newCodingWorld(t)
	due, running := w.create(w.ann, "Due"), w.create(w.ann, "Running")
	w.exec(`UPDATE scheduled_jobs SET run_at = '2026-12-01T12:00:00.000Z' WHERE dedupe_key = ?`, runKey(due.ID))
	w.at(firstDue)
	w.runDue()
	w.at("2026-12-01T12:00:05Z")
	w.restored()
	if run := w.onlyRun(running.ID); run.state != RunRunning {
		t.Fatalf("run = %+v", run)
	}
	w.runDue()
	if run := w.onlyRun(due.ID); run.state != RunRunning {
		t.Fatalf("run = %+v", run)
	}
}

func TestARestoreReadsABackupFromBeforeRoutinesOnACodingAgent(t *testing.T) {
	w := newCodingWorld(t)
	w.exec(`ALTER TABLE routine_runs DROP COLUMN acceptance`)
	w.restored()
}
