package routines

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
)

func (w *runWorld) restarted() *schedule.Service {
	w.t.Helper()
	sch := schedule.New(w.db, access.New(w.db, nil), schedule.Options{Clock: func() time.Time { return w.now }})
	if err := w.svc.Enable(sch); err != nil {
		w.t.Fatal(err)
	}
	if err := w.svc.Reconcile(context.Background()); err != nil {
		w.t.Fatal(err)
	}
	w.sch = sch
	return sch
}

func (w *runWorld) terminal(routine int64) bool {
	state := w.onlyRun(routine).state
	return state != RunStarting && state != RunRunning
}

func TestARunOpenAtARestartReachesATerminalStateAndItsOriginKeyStopsASecondRun(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Restarted mid-run")
	occurrence := w.runJob(r, w.ann)
	started := w.startedRun(r)
	if len(w.st.starts) != 1 || w.st.submitted != 1 {
		t.Fatalf("starts=%d submitted=%d before the restart", len(w.st.starts), w.st.submitted)
	}
	w.exec(`DELETE FROM scheduled_jobs WHERE kind = ?`, string(KindFinish))

	w.restarted()
	if j, err := w.job(KindFinish, w.ann, finishKey(started.id)); err != nil || j.State != schedule.StatePending {
		t.Fatalf("finish job after the restart = %+v, %v", j, err)
	}

	began := w.now
	for steps := 0; !w.terminal(r.ID); steps++ {
		if w.now.Sub(began) > RunLimit+10*pollEvery {
			t.Fatalf("the run was still %s %s after the restart", w.onlyRun(r.ID).state, w.now.Sub(began))
		}
		w.now = w.now.Add(pollEvery)
		if len(w.st.stops) > 0 {
			w.st.outcome = conversations.Outcome{Settled: true, Status: "unanswered"}
		}
		w.runDue()
	}
	if got := w.onlyRun(r.ID); got.state != RunFailed || len(w.st.stops) != 1 {
		t.Fatalf("run = %+v, stops %d: a run that never settled must be stopped and ended", got, len(w.st.stops))
	}

	leaseBefore := w.scalar(`SELECT lease FROM scheduled_jobs WHERE dedupe_key = ?`, runKey(r.ID))
	w.exec(`UPDATE scheduled_jobs SET state = 'pending', run_at = ?, revision = ? WHERE dedupe_key = ?`,
		occurrence.RunAt.UTC().Format("2006-01-02T15:04:05.000Z"), occurrence.Revision, runKey(r.ID))
	w.runDue()
	if leaseAfter := w.scalar(`SELECT lease FROM scheduled_jobs WHERE dedupe_key = ?`, runKey(r.ID)); leaseAfter == leaseBefore {
		t.Fatal("the replayed occurrence was never claimed, so the test proved nothing")
	}
	if len(w.st.starts) != 1 || w.st.submitted != 1 || w.runCount(r.ID) != 1 {
		t.Fatalf("after the replay: starts=%d submitted=%d runs=%d, want 1 of each", len(w.st.starts), w.st.submitted, w.runCount(r.ID))
	}
	if got := w.onlyRun(r.ID); got.state != RunFailed {
		t.Fatalf("the replay changed the run to %+v", got)
	}
}
