package routines

import (
	"context"
	"database/sql"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/unattended"
)

func (w *codingWorld) losesTurn(turn unattended.Work) {
	w.t.Helper()
	w.inTx(func(tx *sql.Tx) error {
		if err := unattended.StopTurn(w.t.Context(), tx, turnOf(turn), unattended.ReasonUnknown); err != nil {
			return err
		}
		_, err := unattended.Finish(w.t.Context(), tx, w.svc.Turns(), turnOf(turn), unattended.Outcome{}, w.svc.clock())
		return err
	})
}

func (w *codingWorld) edits(r Routine) {
	w.t.Helper()
	title := "Another"
	if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Title: &title}); err != nil {
		w.t.Error(err)
	}
}

func (w *codingWorld) switches(r Routine, on ...bool) {
	w.t.Helper()
	for _, enabled := range on {
		if _, err := w.svc.SetEnabled(w.t.Context(), w.ws, w.ann, r.ID, enabled); err != nil {
			w.t.Error(err)
		}
	}
}

func TestAChangeWhileTheOutcomeIsReadDecidesTheEnd(t *testing.T) {
	ok := conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnOK}
	failed := conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnFailed}
	for name, tc := range map[string]struct {
		change      func(*codingWorld, Routine, unattended.Work)
		out         conversations.Outcome
		state, code string
	}{
		"edited": {out: ok, state: RunFailed, code: string(apierr.CodeRoutineAcceptanceEnded),
			change: func(w *codingWorld, r Routine, _ unattended.Work) { w.edits(r) }},
		"another prompt, with no reason on the run": {out: ok, state: RunFailed, code: string(apierr.CodeRoutineAcceptanceEnded),
			change: func(w *codingWorld, r Routine, _ unattended.Work) {
				w.exec(`UPDATE routines SET prompt = 'something else' WHERE id = ?`, r.ID)
			}},
		"turned off by an admin and on again": {out: failed, state: RunFailed, code: string(apierr.CodeRoutineAdminPaused),
			change: func(w *codingWorld, r Routine, _ unattended.Work) { w.switches(r, false, true) }},
		"closed by the policy": {out: failed, state: RunFailed, code: string(apierr.CodeAgentPolicyModelDenied),
			change: func(w *codingWorld, _ Routine, _ unattended.Work) { w.denyClass("external") }},
		"the turn is lost": {out: failed, state: RunFailed, code: string(apierr.CodeRoutineEffectsUnknown),
			change: func(w *codingWorld, _ Routine, turn unattended.Work) { w.losesTurn(turn) }},
		"the owner is disabled": {out: ok, state: RunRunning,
			change: func(w *codingWorld, _ Routine, _ unattended.Work) {
				w.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, w.bob)
			}},
		"paused by its owner": {out: ok, state: RunDone,
			change: func(w *codingWorld, r Routine, _ unattended.Work) {
				yes := true
				if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, r.ID, Patch{Paused: &yes}); err != nil {
					w.t.Error(err)
				}
			}},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			turn := w.claimedRun(r)
			w.st.outcome = tc.out
			w.st.onOutcome = func() { tc.change(w, r, turn) }
			w.at("2026-12-01T11:02:00Z")
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != tc.state || run.code != tc.code {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestARoutineDeletedWhileTheOutcomeIsReadStaysDeleted(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnOK}
	w.st.onOutcome = func() {
		if err := w.svc.Delete(t.Context(), w.ws, w.bob, r.ID); err != nil {
			t.Error(err)
		}
	}
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	if n := w.scalar(`SELECT count(*) FROM routine_runs`); n != 0 || !w.owes(turn) {
		t.Fatalf("%d runs, owed %v", n, w.owes(turn))
	}
	if n := w.scalar(`SELECT count(*) FROM notifications`); n != 0 {
		t.Fatalf("%d notices", n)
	}
}

func TestTheEndIsDecidedAndWrittenInOneTransaction(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	var edited, during atomic.Bool
	done := make(chan struct{})
	first := true
	w.svc.SetLoginCheck(func(context.Context, *sql.Tx, int64, int64, string, string, string) (int64, bool, error) {
		if first {
			first = false
			go func() {
				defer close(done)
				w.edits(r)
				edited.Store(true)
			}()
			time.Sleep(300 * time.Millisecond)
			during.Store(edited.Load())
		}
		return w.login, true, nil
	})
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnFailed}
	w.at("2026-12-01T11:02:00Z")
	w.runDue()
	<-done
	if during.Load() {
		t.Fatal("the routine was edited between the decision and its record")
	}
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineRunFailed) {
		t.Fatalf("run = %+v, owed %v", run, w.owes(turn))
	}
}

func (w *codingWorld) owesLostTurn(turn unattended.Work) {
	w.t.Helper()
	w.inTx(func(tx *sql.Tx) error { return unattended.Stop(w.t.Context(), tx, turn, unattended.ReasonUnknown) })
}

func TestATurnTheWorkerLostHasUnknownEffectsAtTheTimeLimit(t *testing.T) {
	lost, owed := (*codingWorld).losesTurn, (*codingWorld).owesLostTurn
	for name, tc := range map[string]struct {
		loses func(*codingWorld, unattended.Work)
		edits bool
	}{
		"nothing else changed":         {lost, false},
		"edited too":                   {lost, true},
		"its end is not recorded yet":  {owed, false},
		"not recorded, and edited too": {owed, true},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			tc.loses(w, w.claimedRun(r))
			if tc.edits {
				w.edits(r)
			}
			w.at("2026-12-01T11:31:00Z")
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestUnknownEffectsAreKeptWhileTheRunCannotBeStopped(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	w.losesTurn(w.claimedRun(r))
	w.st.stopErr = context.DeadlineExceeded
	w.at("2026-12-01T11:31:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunRunning || run.code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %+v", run)
	}
	w.edits(r)
	if run := w.onlyRun(r.ID); run.code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("after an edit = %+v", run)
	}
	w.st.stopErr = nil
	w.at("2026-12-01T11:33:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %+v", run)
	}
}

func TestTheLedgersReasonIsSaidAtTheTimeLimit(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	w.inTx(func(tx *sql.Tx) error {
		return unattended.StopTurn(t.Context(), tx, turnOf(turn), unattended.ReasonSpaceLost)
	})
	w.finishTurn(turn)
	w.at("2026-12-01T11:31:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineSpaceLost) {
		t.Fatalf("run = %+v", run)
	}
}

func TestAnOutcomeOfAnotherSubmissionEndsNothing(t *testing.T) {
	for name, change := range map[string]string{
		"sent again":        `UPDATE routine_runs SET submission_id = submission_id + 1`,
		"waits for a limit": `UPDATE routine_runs SET waiting = 'scheduled'`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			w.claimedRun(r)
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnFailed}
			w.st.onOutcome = func() { w.exec(change) }
			w.at("2026-12-01T11:02:00Z")
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != RunRunning || run.code != "" {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestARefusalThatNoLongerHoldsRecordsNoFailedRun(t *testing.T) {
	w := newCodingWorld(t)
	check := &fakeChecker{result: CheckResult{Output: "news"}}
	w.svc.SetChecker(check)
	r := w.active(func(in *Input) { in.Precheck = "true" })
	asked := 0
	w.svc.SetLoginCheck(func(context.Context, *sql.Tx, int64, int64, string, string, string) (int64, bool, error) {
		asked++
		if asked == 1 {
			return w.login + 1, true, nil
		}
		return w.login, true, nil
	})
	w.at(firstDue)
	w.runDue()
	if n := w.runCount(r.ID); n != 0 {
		t.Fatalf("%d runs recorded: %+v", n, w.runs(r.ID))
	}
	w.at("2026-12-01T11:10:00Z")
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunRunning || len(check.calls) != 1 {
		t.Fatalf("run = %+v after %d checks", run, len(check.calls))
	}
}

func TestARunWhoseWaitEndedOverTheBudgetSaysSoHoweverLateItIsRecorded(t *testing.T) {
	w := newCodingWorld(t)
	r := w.active(nil)
	turn := w.claimedRun(r)
	w.exec(`UPDATE routine_runs SET waiting = 'scheduled' WHERE id = ?`, turn.Item)
	run := w.onlyRun(r.ID)
	before, found, err := w.svc.loadRun(t.Context(), w.ws, w.bob, run.id)
	if err != nil || !found {
		t.Fatal(err)
	}
	w.exec(`UPDATE routine_runs SET error_code = ? WHERE id = ?`, string(apierr.CodeRoutineBudgetHit), run.id)
	w.inTx(func(tx *sql.Tx) error { return w.svc.endWait(t.Context(), tx, before) })
	if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineBudgetHit) {
		t.Fatalf("run = %+v", run)
	}
}

func TestATurnTheWorkerCannotAnswerForHasUnknownEffectsWhateverStoppedIt(t *testing.T) {
	for name, out := range map[string]conversations.Outcome{
		"the agent runtime is away": {},
		"stopped":                   {Settled: true, Status: "unanswered", Result: conversations.TurnStopped},
		"another model answered":    {Settled: true, Status: "done", Result: conversations.TurnOK},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			turn := w.claimedRun(r)
			w.edits(r)
			w.inTx(func(tx *sql.Tx) error {
				_, err := unattended.Finish(t.Context(), tx, w.svc.Turns(), turnOf(turn), unattended.Outcome{}, w.svc.clock())
				return err
			})
			w.st.outcome = out
			w.at("2026-12-01T11:02:00Z")
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestARunOfAWorkerDeclaredGoneHasUnknownEffectsWhateverStoppedIt(t *testing.T) {
	for _, reason := range []string{"", unattended.ReasonSpaceLost} {
		t.Run("stopped by "+reason, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			turn := w.claimedRun(r)
			w.inTx(func(tx *sql.Tx) error {
				if reason != "" {
					if err := unattended.Stop(t.Context(), tx, turn, reason); err != nil {
						return err
					}
				}
				_, err := unattended.DeclareGone(t.Context(), tx, func(string) unattended.Kind { return w.svc.Turns() }, w.svc.clock())
				return err
			})
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnOK}
			w.at("2026-12-01T11:02:00Z")
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineEffectsUnknown) {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestAnEndTheWorkerConfirmsAfterTheRunChangesNothing(t *testing.T) {
	for name, known := range map[string]bool{"confirmed": true, "not confirmed": false} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			turn := w.claimedRun(r)
			w.at("2026-12-01T11:31:00Z")
			w.runDue()
			w.inTx(func(tx *sql.Tx) error {
				_, err := unattended.Finish(t.Context(), tx, w.svc.Turns(), turnOf(turn), unattended.Outcome{Known: known, Launched: known}, w.svc.clock())
				return err
			})
			if run := w.onlyRun(r.ID); run.state != RunFailed || run.code != string(apierr.CodeRoutineTimedOut) {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestARunIsDoneOnlyWhenItsCodingAgentWasStarted(t *testing.T) {
	for name, tc := range map[string]struct {
		begin func(*codingWorld, unattended.Work)
		state string
		code  string
	}{
		"never claimed": {func(*codingWorld, unattended.Work) {}, RunFailed, string(apierr.CodeRoutineRunFailed)},
		"claimed and not started": {func(w *codingWorld, turn unattended.Work) {
			w.inTx(func(tx *sql.Tx) error {
				_, _, err := unattended.Claim(w.t.Context(), tx, turn, "identity", turnOf(turn), "sent", w.svc.clock())
				return err
			})
		}, RunFailed, string(apierr.CodeRoutineRunFailed)},
		"refused": {func(w *codingWorld, turn unattended.Work) { w.refused(turn, unattended.ReasonSpaceLost) }, RunFailed, string(apierr.CodeRoutineSpaceLost)},
		"started": {func(w *codingWorld, turn unattended.Work) { w.send(turn) }, RunDone, ""},
		"started and over": {func(w *codingWorld, turn unattended.Work) {
			w.send(turn)
			w.finishTurn(turn)
		}, RunDone, ""},
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			r := w.active(nil)
			tc.begin(w, w.started(r))
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnOK}
			w.at("2026-12-01T11:02:00Z")
			w.runDue()
			if run := w.onlyRun(r.ID); run.state != tc.state || run.code != tc.code {
				t.Fatalf("run = %+v", run)
			}
		})
	}
}

func TestATurnAskedAboutBeforeTheRoutinesAreReadyIsAskedAgain(t *testing.T) {
	for name, unready := range map[string]func(*Service){
		"no login check": func(s *Service) { s.login = nil },
		"no policy":      func(s *Service) { s.policy = nil },
	} {
		t.Run(name, func(t *testing.T) {
			w := newCodingWorld(t)
			turn := w.started(w.active(nil))
			login, policy := w.svc.login, w.svc.policy
			unready(w.svc)
			err := w.allowed(turn)
			if _, refused := unattended.AsRefusal(err); err == nil || refused {
				t.Fatalf("allowed = %v", err)
			}
			w.svc.login, w.svc.policy, w.svc.sch, w.svc.starter = login, policy, nil, nil
			if err := w.allowed(turn); err != nil {
				t.Fatalf("before the scheduler and the chats are set = %v", err)
			}
		})
	}
}
