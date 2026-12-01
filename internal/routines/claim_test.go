package routines

import (
	"context"
	"errors"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/schedule"
)

type change struct {
	name string
	do   func(w *runWorld, r Routine)
}

func (w *runWorld) disable() {
	w.exec(`UPDATE users SET disabled_at = '2026-12-01T06:00:00.000Z' WHERE id = ?`, w.ann)
}

func (w *runWorld) enable() { w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.ann) }

func (w *runWorld) fill(n int) {
	w.t.Helper()
	w.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < ?)
		INSERT INTO scheduled_jobs (kind, user_id, workspace_id, dedupe_key, run_at, created_at, updated_at)
		SELECT 'test.fill', ?, ?, 'fill' || i, '2030-01-01T00:00:00.000Z', '2026-12-01T06:00:00.000Z', '2026-12-01T06:00:00.000Z' FROM n`,
		n, w.ann, w.ws)
}

var changes = []change{
	{"the owner is disabled", func(w *runWorld, _ Routine) { w.disable() }},
	{"the owner leaves the workspace", func(w *runWorld, _ Routine) {
		w.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, w.ws, w.ann)
	}},
	{"the routine is paused", func(w *runWorld, r Routine) {
		yes := true
		if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Paused: &yes}); err != nil {
			w.t.Fatal(err)
		}
	}},
	{"the calendar is replaced", func(w *runWorld, r Routine) {
		cal := schedule.Calendar{Days: []string{"sat"}, At: "09:00", Zone: "UTC"}
		if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Calendar: &cal}); err != nil {
			w.t.Fatal(err)
		}
	}},
	{"the routine is deleted", func(w *runWorld, r Routine) {
		if err := w.svc.Delete(context.Background(), w.ws, w.ann, r.ID); err != nil {
			w.t.Fatal(err)
		}
	}},
}

func TestARunRowIsOnlyWrittenUnderTheJobsLiveClaimAndTheOwnersCurrentAccess(t *testing.T) {
	for _, c := range changes {
		t.Run(c.name, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Claimed")
			w.beforeRun = func() { c.do(w, r) }
			w.at(firstDue)
			w.runDue()
			if n := w.scalar(`SELECT count(*) FROM routine_runs`); n != 0 || len(w.st.starts) != 0 || w.countJobs(KindFinish) != 0 {
				t.Fatalf("after %s: %d runs, %d starts, %d finish jobs", c.name, n, len(w.st.starts), w.countJobs(KindFinish))
			}
		})
	}
}

func TestATurnSentAndThenLostToADisabledOwnerIsNotRecordedUntilTheOwnerIsBack(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Disabled after sending")
	w.st.afterStart = func() { w.disable() }
	w.at(firstDue)
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunStarting || run.conversation != nil || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", run, w.st.submitted)
	}
	if _, err := w.job(KindFinish, w.ann, finishKey(run.id)); err != nil {
		t.Fatalf("nothing is left to recover the run: %v", err)
	}

	w.st.afterStart = nil
	w.enable()
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	got := w.onlyRun(r.ID)
	if got.state != RunRunning || got.conversation == nil || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", got, w.st.submitted)
	}
}

func TestNoTurnIsSentWhenTheOwnerOrTheRoutineChangesWhileTheConversationIsMade(t *testing.T) {
	for _, c := range changes {
		t.Run(c.name, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Mid-start")
			w.st.afterCreate = func(conversations.Start) { c.do(w, r) }
			w.at(firstDue)
			w.runDue()
			if w.st.submitted != 0 {
				t.Fatalf("after %s: %d turns sent", c.name, w.st.submitted)
			}
			if n := w.scalar(`SELECT count(*) FROM routine_runs WHERE state = 'running'`); n != 0 {
				t.Fatalf("after %s: %d runs recorded as running", c.name, n)
			}
		})
	}
}

func TestADisabledOwnersOccurrenceIsSentOnceWhenTheyAreEnabledAgain(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Held mid-start")
	w.st.afterCreate = func(conversations.Start) { w.disable() }
	w.at(firstDue)
	w.runDue()
	w.st.afterCreate = nil
	w.enable()
	w.at("2026-12-01T11:04:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", got, w.st.submitted)
	}
}

func TestAFinishJobOfADisabledOwnerIsHeldAndWritesNothing(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Held finish")
	run := w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.st.onOutcome = func() { w.disable() }
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning {
		t.Fatalf("run = %+v", got)
	}
	if j, err := w.job(KindFinish, w.ann, finishKey(run.id)); err != nil || j.State != schedule.StatePending {
		t.Fatalf("finish job = %+v, %v", j, err)
	}
	w.st.onOutcome = nil
	w.enable()
	w.at("2026-12-01T11:03:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunDone {
		t.Fatalf("run = %+v", got)
	}
}

func TestNoTurnIsStoppedWhenAccessEndsWhileThePastTheLimitPollRuns(t *testing.T) {
	for _, c := range changes[:2] {
		t.Run(c.name, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Overdue")
			w.startedRun(r)
			w.st.onOutcome = func() { c.do(w, r) }
			w.at("2026-12-01T11:31:00Z")
			w.runDue()
			if len(w.st.stops) != 0 {
				t.Fatalf("after %s: %d stops", c.name, len(w.st.stops))
			}
		})
	}
	t.Run("the routine is deleted", func(t *testing.T) {
		w := newRunWorld(t)
		r := w.create(w.ann, "Overdue")
		w.startedRun(r)
		w.st.onOutcome = func() { changes[4].do(w, r) }
		w.at("2026-12-01T11:31:00Z")
		w.runDue()
		if len(w.st.stops) != 0 {
			t.Fatalf("%d stops after the routine was deleted", len(w.st.stops))
		}
	})
}

func TestAStartWhoseAnswerWasLostIsFoundAgainAndNeverClosedAsAFailure(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Lost answer")
	w.st.lostReply = true
	w.at(firstDue)
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunStarting || run.finished != nil || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", run, w.st.submitted)
	}
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	got := w.onlyRun(r.ID)
	if got.state != RunRunning || got.conversation == nil || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", got, w.st.submitted)
	}
	if _, err := w.job(KindFinish, w.ann, finishKey(run.id)); err != nil {
		t.Fatalf("no finish job: %v", err)
	}
}

func TestARunSentBeforeACrashIsRecoveredWhenTheRoutineIsPausedOrMovedBeforeTheLeaseEnds(t *testing.T) {
	for _, c := range changes[2:4] {
		t.Run(c.name, func(t *testing.T) {
			w := newRunWorld(t)
			r := w.create(w.ann, "Crashed")
			w.st.crashAfterStart = true
			w.at(firstDue)
			w.runDueCrashing()
			if run := w.onlyRun(r.ID); run.state != RunStarting {
				t.Fatalf("run = %+v", run)
			}
			c.do(w, r)
			if run := w.onlyRun(r.ID); run.state != RunStarting {
				t.Fatalf("the change closed an occurrence whose turn was sent: %+v", run)
			}
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
			w.at("2026-12-01T11:01:30Z")
			w.runDue()
			w.at("2026-12-01T11:02:30Z")
			w.runDue()
			if got := w.onlyRun(r.ID); got.state != RunDone || w.st.submitted != 1 {
				t.Fatalf("after %s: run = %+v, submitted %d", c.name, got, w.st.submitted)
			}
		})
	}
}

func TestReconcileArmsTheFinishJobOfARunThatWasStartingAtRestart(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Starting at restart")
	w.st.crashAfterStart = true
	w.at(firstDue)
	w.runDueCrashing()
	w.exec(`DELETE FROM scheduled_jobs WHERE kind = ?`, string(KindFinish))
	if err := w.svc.Reconcile(context.Background()); err != nil {
		t.Fatal(err)
	}
	run := w.onlyRun(r.ID)
	if j, err := w.job(KindFinish, w.ann, finishKey(run.id)); err != nil || j.State != schedule.StatePending {
		t.Fatalf("finish job = %+v, %v", j, err)
	}
}

func TestAnOccurrenceThatCrashedBeforeItsTurnWasSentAndIsPausedLeavesNoRun(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Crashed early")
	w.st.crashBeforeStart = true
	w.at(firstDue)
	w.runDueCrashing()
	changes[2].do(w, r)
	if w.runCount(r.ID) != 0 || w.countJobs(KindFinish) != 0 {
		t.Fatalf("runs = %d, finish jobs = %d", w.runCount(r.ID), w.countJobs(KindFinish))
	}
	w.at("2026-12-01T11:10:00Z")
	w.runDue()
	if w.st.submitted != 0 {
		t.Fatalf("%d turns sent for a paused routine", w.st.submitted)
	}
}

func TestAFailedStopKeepsTheRunOpenAndIsTriedAgain(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Stubborn")
	w.startedRun(r)
	w.st.stopErr = errors.New("the agent is busy")
	w.at("2026-12-01T11:30:40Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning || got.finished != nil || len(w.st.stops) != 1 {
		t.Fatalf("run = %+v, stops %d", got, len(w.st.stops))
	}
	w.st.stopErr = nil
	w.at("2026-12-01T11:31:20Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineTimedOut) || len(w.st.stops) != 2 {
		t.Fatalf("run = %+v, stops %d", got, len(w.st.stops))
	}
}

func TestACrashAfterTheStopKeepsTheTimeoutAsTheReason(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Stopped then crashed")
	w.startedRun(r)
	w.exec(`UPDATE routine_runs SET error_code = ? WHERE routine_id = ?`, string(apierr.CodeRoutineTimedOut), r.ID)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "unanswered"}
	w.at("2026-12-01T11:31:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineTimedOut) {
		t.Fatalf("run = %+v", got)
	}
}

func TestATurnSentLongAfterItsOccurrenceGetsItsOwnThirtyMinutes(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Late start")
	w.st.crashBeforeStart = true
	w.at(firstDue)
	w.runDueCrashing()
	w.at("2026-12-01T11:40:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning || w.st.submitted != 1 {
		t.Fatalf("run = %+v, submitted %d", got, w.st.submitted)
	}
	w.at("2026-12-01T11:41:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunRunning || len(w.st.stops) != 0 {
		t.Fatalf("run = %+v, stops %d", got, len(w.st.stops))
	}
}

func TestAServerWhoseSchedulerIsFullStartsAndLeavesTheRoutineUnarmed(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "No room")
	w.exec(`DELETE FROM scheduled_jobs`)
	w.fill(schedule.MaxPerUser)
	if err := w.svc.Reconcile(context.Background()); err != nil {
		t.Fatalf("Reconcile = %v", err)
	}
	w.noRunJob(r, w.ann)
}

func TestARunWithNoRoomToFollowItIsRecordedAsFailedAndSendsNothing(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Full")
	w.fill(schedule.MaxPerUser - 1)
	w.at(firstDue)
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunFailed || run.code != string(apierr.CodeRoutineStartFailed) || w.st.submitted != 0 {
		t.Fatalf("run = %+v, submitted %d", run, w.st.submitted)
	}
	if j := w.runJob(r, w.ann); runAt(j) != "2026-12-02T11:00:00Z" || j.State != schedule.StatePending {
		t.Fatalf("next = %+v", j)
	}
}

func TestOpenRunsDoNotTakeSlotsInTheFinishedRetentionWindow(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Window")
	for i := 0; i < MaxRuns; i++ {
		w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state, finished_at) VALUES (?, ?, 'done', '2026-11-01T00:00:00.000Z')`, r.ID, "old-"+itoa(int64(i)))
	}
	w.exec(`INSERT INTO routine_runs (routine_id, occurrence, state) VALUES (?, 'open-one', 'running')`, r.ID)
	w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if n := w.scalar(`SELECT count(*) FROM routine_runs WHERE routine_id = ? AND state IN ('done', 'failed')`, r.ID); n != MaxRuns {
		t.Fatalf("%d finished runs kept, want %d", n, MaxRuns)
	}
}

func TestARenameLeavesTheLiveJobAsItWas(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Steady")
	before := w.runJob(r, w.ann)
	title := "Renamed"
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	after := w.runJob(r, w.ann)
	if after.ID != before.ID || !after.RunAt.Equal(before.RunAt) || after.Revision != before.Revision {
		t.Fatalf("a rename moved the job: %+v -> %+v", before, after)
	}
}

func TestEnableRegistersTheRunAndFinishKinds(t *testing.T) {
	w := newWorld(t)
	sch := schedule.New(w.db, nil, schedule.Options{Clock: func() time.Time { return w.now }})
	if err := w.svc.Enable(sch); err != nil {
		t.Fatal(err)
	}
	for _, kind := range []schedule.Kind{KindRun, KindFinish} {
		if err := sch.Register(kind, func(context.Context, schedule.Job) error { return nil }); err == nil {
			t.Fatalf("%s was not registered by Enable", kind)
		}
	}
}

func TestNoTurnIsSentForARunThatWasClosedWhileItsConversationWasMade(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Closed meanwhile")
	w.st.afterCreate = func(conversations.Start) {
		w.exec(`UPDATE routine_runs SET state = 'failed', error_code = ?, finished_at = '2026-12-01T11:00:06.000Z' WHERE routine_id = ?`,
			string(apierr.CodeRoutineStartFailed), r.ID)
	}
	w.at(firstDue)
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || w.st.submitted != 0 {
		t.Fatalf("run = %+v, submitted %d", got, w.st.submitted)
	}
}
