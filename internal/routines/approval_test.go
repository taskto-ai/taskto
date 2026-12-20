package routines

import (
	"context"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
)

func (w *runWorld) refusedClassOf(run int64) string {
	w.t.Helper()
	var class string
	if err := w.db.QueryRow(`SELECT refused_class FROM routine_runs WHERE id = ?`, run).Scan(&class); err != nil {
		w.t.Fatal(err)
	}
	return class
}

func TestARunThatFailsAfterAnApprovalRefusalEndsWithTheClosedReasonAndOneNotice(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Needs approval")
	run := w.startedRun(r)
	if err := w.svc.NoteApprovalRefused(context.Background(), w.ws, w.ann, *run.conversation, "write"); err != nil {
		t.Fatal(err)
	}
	w.st.outcome = conversations.Outcome{Settled: true, Status: "error"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	got := w.onlyRun(r.ID)
	if got.state != RunFailed || got.code != string(apierr.CodeAgentApprovalUnavailable) {
		t.Fatalf("run = %+v, want failed with %s", got, apierr.CodeAgentApprovalUnavailable)
	}
	runs, err := w.svc.Runs(context.Background(), w.ws, w.ann, r.ID)
	if err != nil || len(runs) != 1 || runs[0].RefusedClass != "write" || runs[0].ErrorCode != string(apierr.CodeAgentApprovalUnavailable) {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ? AND dedupe_key = ?`, w.ann, notifications.KindRoutineFailed, finishKey(run.id)); n != 1 {
		t.Fatalf("failure notices: %d", n)
	}
	if n := w.scalar(`SELECT failures_in_row FROM routines WHERE id = ?`, r.ID); n != 1 {
		t.Fatalf("the breaker counted %d failures, want 1", n)
	}
}

func TestARunWithoutAnApprovalRefusalKeepsItsOrdinaryFailureCode(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Plain failure")
	w.startedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "error"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if got := w.onlyRun(r.ID); got.state != RunFailed || got.code != string(apierr.CodeRoutineRunFailed) {
		t.Fatalf("run = %+v", got)
	}
}

func TestARunThatFinishesAfterARefusalIsDoneAndShowsTheClass(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Carries on")
	run := w.startedRun(r)
	if err := w.svc.NoteApprovalRefused(context.Background(), w.ws, w.ann, *run.conversation, "destructive"); err != nil {
		t.Fatal(err)
	}
	w.st.outcome = conversations.Outcome{Settled: true, Status: settledStatus, Reply: "x"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	got := w.onlyRun(r.ID)
	if got.state != RunDone || got.code != "" {
		t.Fatalf("run = %+v", got)
	}
	if class := w.refusedClassOf(run.id); class != "destructive" {
		t.Fatalf("refused class = %q", class)
	}
}

func TestOnlyTheOwnersOwnRunningRunRecordsARefusedClassOnce(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Mine")
	run := w.startedRun(r)
	ctx := context.Background()
	conv := *run.conversation
	for name, args := range map[string][3]int64{
		"another member":       {w.ws, w.bob, conv},
		"another workspace":    {w.other, w.ann, conv},
		"another conversation": {w.ws, w.ann, conv + 1000},
	} {
		if err := w.svc.NoteApprovalRefused(ctx, args[0], args[1], args[2], "write"); err != nil {
			t.Fatalf("%s: %v", name, err)
		}
		if class := w.refusedClassOf(run.id); class != "" {
			t.Fatalf("%s recorded %q on another person's run", name, class)
		}
	}
	for _, class := range []string{"external", "write"} {
		if err := w.svc.NoteApprovalRefused(ctx, w.ws, w.ann, conv, class); err != nil {
			t.Fatal(err)
		}
	}
	if class := w.refusedClassOf(run.id); class != "external" {
		t.Fatalf("refused class = %q, want the first one", class)
	}
	w.st.outcome = conversations.Outcome{Settled: true, Status: settledStatus, Reply: "x"}
	w.at("2026-12-01T11:01:00Z")
	w.runDue()
	if err := w.svc.NoteApprovalRefused(ctx, w.ws, w.ann, conv, "browser"); err != nil {
		t.Fatal(err)
	}
	if class := w.refusedClassOf(run.id); class != "external" {
		t.Fatalf("a finished run changed its refused class to %q", class)
	}
}

func TestARunOfAnotherRoutineIsNotMarkedByAnotherOwnersRefusal(t *testing.T) {
	w := newRunWorld(t)
	mine := w.create(w.ann, "Ann's")
	run := w.startedRun(mine)
	if err := w.svc.NoteApprovalRefused(context.Background(), w.ws, w.bob, *run.conversation, "write"); err != nil {
		t.Fatal(err)
	}
	runs, err := w.svc.Runs(context.Background(), w.ws, w.ann, mine.ID)
	if err != nil || len(runs) != 1 || runs[0].RefusedClass != "" {
		t.Fatalf("runs = %+v, %v", runs, err)
	}
	if _, err := w.svc.Runs(context.Background(), w.ws, w.bob, mine.ID); code(err) != apierr.CodeRoutineNotFound {
		t.Fatalf("another member read the run history: %v", err)
	}
}
