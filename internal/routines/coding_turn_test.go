package routines

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/unattended"
)

type codingWorld struct {
	*runWorld
	login  int64
	spaces error
	asked  *fakeWaits
}

func newCodingWorld(t *testing.T) *codingWorld {
	t.Helper()
	w := &codingWorld{runWorld: newRunWorld(t), login: 7}
	w.svc.SetLoginCheck(func(context.Context, *sql.Tx, int64, int64, string, string, string) (int64, bool, error) {
		return w.login, w.login != 0, nil
	})
	w.svc.SetSpaces(func(context.Context, *sql.Tx, int64, int64, int64) error { return w.spaces })
	return w
}

var codexModel = Model{Provider: "cli-codex", ModelID: "default", Account: "codex.1"}

func (w *codingWorld) accept(r Routine) {
	w.t.Helper()
	w.exec("UPDATE routines SET accepted_at=?,accepted_by=owner_id,accepted_login=? WHERE id=?", w.svc.stamp(), w.login, r.ID)
}

func (w *codingWorld) active(change func(*Input)) Routine {
	w.t.Helper()
	in := input("Morning")
	in.Model = codexModel
	if change != nil {
		change(&in)
	}
	r, err := w.svc.Create(w.t.Context(), w.ws, w.bob, in)
	if err != nil {
		w.t.Fatal(err)
	}
	w.accept(r)
	no := false
	r, err = w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Paused: &no})
	if err != nil || r.PausedAt != nil {
		w.t.Fatalf("resuming an accepted routine = %+v, %v", r, err)
	}
	return r
}

func (w *codingWorld) started(r Routine) unattended.Work {
	w.t.Helper()
	w.at(firstDue)
	w.runDue()
	run := w.onlyRun(r.ID)
	if run.state != RunRunning || run.conversation == nil {
		w.t.Fatalf("run = %+v", run)
	}
	return w.work(*run.conversation)
}

func (w *codingWorld) work(conversation int64, inputs ...int64) unattended.Work {
	w.t.Helper()
	var work unattended.Work
	w.inTx(func(tx *sql.Tx) error {
		var found bool
		var err error
		work, found, err = w.svc.Turns().Find(w.t.Context(), tx, conversation, inputs)
		if !found {
			w.t.Fatalf("conversation %d is no routine's", conversation)
		}
		work.Kind, work.Conversation = w.svc.Turns().Name(), conversation
		return err
	})
	return work
}

func (w *codingWorld) inTx(fn func(tx *sql.Tx) error) {
	w.t.Helper()
	tx, err := w.db.Begin()
	if err != nil {
		w.t.Fatal(err)
	}
	defer func() { _ = tx.Rollback() }()
	if err := errors.Join(fn(tx), tx.Commit()); err != nil {
		w.t.Fatal(err)
	}
}

func (w *codingWorld) allowed(work unattended.Work) error {
	w.t.Helper()
	var err error
	w.inTx(func(tx *sql.Tx) error { err = w.svc.Turns().Allowed(w.t.Context(), tx, work); return nil })
	return err
}

func TestAnAcceptedRoutineStartsOnTheAcceptedAccount(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.started(r)
	if st := w.st.starts[0]; st.Model.Account != "codex.1" || st.Model.Provider != "cli-codex" || st.User != w.bob {
		t.Fatalf("start = %+v", st)
	}
	if turn.CLI != "codex" || turn.Model != "default" || turn.Account != "codex.1" || turn.Login != w.login || turn.User != w.bob || turn.Workspace != w.ws || !turn.Tools || !turn.Files {
		t.Fatalf("work = %+v", turn)
	}
	if err := w.allowed(turn); err != nil {
		t.Fatalf("allowed = %v", err)
	}
}

func TestAScheduledRunWithoutAValidAcceptanceFailsRunsNoCheckAndTellsTheOwner(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(func(in *Input) { in.Precheck = "true" })
	check := &fakeCheck{}
	w.svc.SetChecker(check)
	w.exec("UPDATE routines SET accepted_at=NULL,accepted_by=NULL,accepted_login=NULL WHERE id=?", r.ID)
	w.at(firstDue)
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineAcceptance) {
		t.Fatalf("run = %+v", run)
	}
	if len(w.st.starts) != 0 || check.calls != 0 {
		t.Fatalf("%d starts, %d checks", len(w.st.starts), check.calls)
	}
	if n := w.scalar(`SELECT count(*) FROM notifications WHERE user_id = ? AND kind = ?`, w.bob, string(notifications.KindRoutineFailed)); n != 1 {
		t.Fatalf("%d notices", n)
	}
	if next := w.runJob(r, w.bob); runAt(next) != "2026-12-02T11:00:00Z" {
		t.Fatalf("next run = %s", runAt(next))
	}
}

type fakeCheck struct{ calls int }

func (f *fakeCheck) Check(context.Context, int64, int64, string) (CheckResult, error) {
	f.calls++
	return CheckResult{Output: "news"}, nil
}

func TestARunAcceptedAgainAfterItBeganIsNotStartedOrContinued(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.st.startErr = conversations.ErrRuntimeDown
	w.at(firstDue)
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunStarting {
		t.Fatalf("run = %+v", run)
	}
	title := "Another"
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	if n := w.runCount(r.ID); n != 0 {
		t.Fatalf("an edit left %d unsent runs", n)
	}

	manual := newCodingWorld(t)
	m := manual.active(nil)
	if _, err := manual.svc.RunNow(t.Context(), manual.ws, manual.bob, m.ID); err != nil {
		t.Fatal(err)
	}
	if _, err := manual.svc.Update(t.Context(), manual.ws, manual.bob, m.ID, Patch{Title: &title}); err != nil {
		t.Fatal(err)
	}
	manual.accept(m)
	manual.runDue()
	if run := manual.onlyRun(m.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineAcceptance) || len(manual.st.starts) != 0 {
		t.Fatalf("run = %+v, %d starts", run, len(manual.st.starts))
	}
}

func TestACodingTurnIsAllowedOnlyWhileItsRunIs(t *testing.T) {
	title := "Another"
	for name, change := range map[string]func(*codingWorld, Routine, *unattended.Work){
		"edited and accepted again": func(w *codingWorld, r Routine, _ *unattended.Work) {
			if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Title: &title}); err != nil {
				w.t.Fatal(err)
			}
			w.at("2026-12-01T11:01:00Z")
			w.accept(r)
		},
		"acceptance withdrawn": func(w *codingWorld, r Routine, _ *unattended.Work) {
			w.exec("UPDATE routines SET accepted_at=NULL,accepted_by=NULL,accepted_login=NULL WHERE id=?", r.ID)
		},
		"another login": func(w *codingWorld, _ Routine, _ *unattended.Work) { w.login++ },
		"login gone":    func(w *codingWorld, _ Routine, _ *unattended.Work) { w.login = 0 },
		"policy":        func(w *codingWorld, _ Routine, _ *unattended.Work) { w.allowOnly(w.ws, w.ann, "acme/inst") },
		"owner disabled": func(w *codingWorld, r Routine, _ *unattended.Work) {
			w.exec("UPDATE users SET disabled_at=? WHERE id=?", r.CreatedAt, w.bob)
		},
		"admin pause": func(w *codingWorld, r Routine, _ *unattended.Work) {
			if _, err := w.svc.SetEnabled(w.t.Context(), w.ws, w.ann, r.ID, false); err != nil {
				w.t.Fatal(err)
			}
		},
		"run over": func(w *codingWorld, r Routine, _ *unattended.Work) {
			w.exec("UPDATE routine_runs SET state='failed' WHERE routine_id=?", r.ID)
		},
		"another person":       func(w *codingWorld, _ Routine, turn *unattended.Work) { turn.User = w.ann },
		"another conversation": func(_ *codingWorld, _ Routine, turn *unattended.Work) { turn.Conversation += 100 },
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			turn := w.started(r)
			change(w, r, &turn)
			if err := w.allowed(turn); code(err) == "" {
				t.Fatalf("allowed = %v", err)
			}
			w.exec("UPDATE routine_runs SET error_code = '' WHERE routine_id = ?", r.ID)
			if err := w.allowed(turn); code(err) == "" {
				t.Fatalf("allowed with nothing recorded on the run = %v", err)
			}
		})
	}
}

func TestOnlyTheRunsOwnSubmissionsAreItsWork(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.started(r)
	w.exec(`UPDATE conversations SET origin_submission = 40 WHERE id = ?`, turn.Conversation)
	w.exec(`UPDATE routine_runs SET submission_id = 41 WHERE routine_id = ?`, r.ID)
	find := func(conversation int64, inputs ...int64) (item string, found bool) {
		w.inTx(func(tx *sql.Tx) error {
			work, ok, err := w.svc.Turns().Find(t.Context(), tx, conversation, inputs)
			item, found = work.Item, ok
			return err
		})
		return item, found
	}
	for _, inputs := range [][]int64{nil, {40}, {41}, {50, 40}} {
		if item, found := find(turn.Conversation, inputs...); !found || item != turn.Item {
			t.Fatalf("%v = %q, %v", inputs, item, found)
		}
	}
	if _, found := find(turn.Conversation, 50); found {
		t.Fatal("the owner's own message is taken for the run's")
	}
	if _, found := find(turn.Conversation+100, 40); found {
		t.Fatal("no conversation is taken for a run's")
	}
	if err := w.svc.Delete(t.Context(), w.ws, w.bob, r.ID); err != nil {
		t.Fatal(err)
	}
	if item, found := find(turn.Conversation, 40); !found || item != turn.Item {
		t.Fatalf("after the routine went = %q, %v", item, found)
	}
	if err := w.allowed(turn); !errors.Is(err, ErrRunOver) {
		t.Fatalf("allowed after the routine went = %v", err)
	}
}

func TestARunWhoseTurnHasUnknownEffectsSaysSoAndIsNotStartedAgain(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.started(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnEffectsUnknown}
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %+v", run)
	}
	if len(w.st.starts) != 1 {
		t.Fatalf("%d starts", len(w.st.starts))
	}
}

func TestOnlyAChangeOfWhatWasAcceptedPausesACodingRoutine(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	mode := NotifyAlways
	same, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Notify: &mode})
	if err != nil || same.PausedAt != nil || same.AcceptedAt == nil {
		t.Fatalf("after changing the notices = %+v, %v", same, err)
	}
	prompt, no := "Something else", false
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Prompt: &prompt, Paused: &no}); !errors.Is(err, ErrAcceptance) {
		t.Fatalf("editing and resuming at once = %v", err)
	}
	edited, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Prompt: &prompt})
	if err != nil || edited.PausedAt == nil || edited.AcceptedAt != nil {
		t.Fatalf("after changing the prompt = %+v, %v", edited, err)
	}
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Paused: &no}); !errors.Is(err, ErrAcceptance) {
		t.Fatalf("resuming without accepting = %v", err)
	}
}

func TestAnAdminResumesOnlyTheCodingRoutineAnAdminTurnedOff(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	yes := true
	if _, err := w.svc.Update(t.Context(), w.ws, w.bob, r.ID, Patch{Paused: &yes}); err != nil {
		t.Fatal(err)
	}
	if _, err := w.svc.SetEnabled(t.Context(), w.ws, w.ann, r.ID, true); !errors.Is(err, ErrOwnerResumes) {
		t.Fatalf("an admin resumed what the owner paused: %v", err)
	}
	other := newCodingWorld(t)
	o := other.active(nil)
	for _, on := range []bool{false, true} {
		if _, err := other.svc.SetEnabled(t.Context(), other.ws, other.ann, o.ID, on); err != nil {
			t.Fatalf("admin switch %v = %v", on, err)
		}
	}
}
