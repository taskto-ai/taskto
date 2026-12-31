package routines

import (
	"context"
	"database/sql"
	"errors"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/notifications"
	"taskto.ai/taskto/internal/unattended"
)

const (
	expired = "failed " + string(apierr.CodeRoutineApprovalExpired)
	unknown = "failed " + string(apierr.CodeRoutineEffectsUnknown)
	overAt  = "2026-12-01T11:51:10Z"
)

func newExpiredWorld(t *testing.T) *limitedWorld {
	t.Helper()
	w := &limitedWorld{codingWorld: newCodingWorld(t)}
	w.r = w.active(nil)
	w.asked, w.first = w.waits(w.r)
	w.expires(w.first, "2026-12-01T11:11:00Z", overAt)
	if got := w.ended(); got != expired {
		t.Fatalf("run = %q", got)
	}
	return w
}

func (w *limitedWorld) expires(turn unattended.Work, asks, over string) {
	w.t.Helper()
	w.at(asks)
	since, until := w.now, w.now.Add(40*time.Minute)
	w.asked.wait = Wait{Since: &since, Until: &until, Asked: []Question{{Tool: "Bash", Kind: "command", Input: "make deploy"}}}
	w.runDue()
	w.finishTurn(turn)
	w.asked.wait.Expired = true
	w.settlesAs(conversations.TurnApprovalExpired, over)
	w.asked.wait = Wait{}
}

func (w *limitedWorld) settlesAs(result conversations.TurnResult, when string) {
	w.t.Helper()
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: result}
	w.later(when)
	w.st.outcome = conversations.Outcome{}
}

func signedIn(context.Context, *sql.Tx) error { return nil }

func (w *limitedWorld) goesOn(attempt int) error {
	_, err := w.svc.Continue(w.t.Context(), w.ws, w.bob, w.r.ID, w.runID(), attempt, signedIn)
	return err
}

func (w *limitedWorld) runID() int64 {
	return w.scalar(`SELECT max(id) FROM routine_runs WHERE routine_id = ? AND acceptance <> ''`, w.r.ID)
}

func (w *limitedWorld) reviewed() RunReview {
	w.t.Helper()
	review, err := w.svc.Review(w.t.Context(), w.ws, w.bob, w.r.ID, w.runID())
	if err != nil {
		w.t.Fatal(err)
	}
	return review
}

func (w *limitedWorld) refuses(want error) {
	w.t.Helper()
	before := w.ended()
	var code *apierr.Error
	if !errors.As(want, &code) {
		w.t.Fatal(want)
	}
	if review := w.reviewed(); review.Refusal == nil || review.Refusal.Code != string(code.Code) {
		w.t.Fatalf("the review says %+v, want %s", review.Refusal, code.Code)
	}
	if err := w.goesOn(w.reviewed().Attempt); !errors.Is(err, want) {
		w.t.Fatalf("continue = %v, want %v", err, want)
	}
	if got := w.ended(); got != before || len(w.st.goOns) != 0 || w.events() != 0 {
		w.t.Fatalf("run = %q, went on %d times, %d events", got, len(w.st.goOns), w.events())
	}
}

func (w *limitedWorld) events() int64 {
	return w.scalar(`SELECT count(*) FROM audit_events WHERE action = ?`, audit.RoutineRunContinued)
}

func (w *limitedWorld) secondAttempt() unattended.Work {
	w.t.Helper()
	if review := w.reviewed(); review.Refusal != nil {
		w.t.Fatalf("refused: %+v", review.Refusal)
	}
	if err := w.goesOn(1); err != nil {
		w.t.Fatal(err)
	}
	return w.wentOn()
}

func TestTheOwnerContinuesAnExpiredRunOnceInTheSameChatAndSession(t *testing.T) {
	w := newExpiredWorld(t)
	w.exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, w.first.Conversation)
	turn := w.secondAttempt()
	g := w.st.goOns[0]
	if g.Ended != 101 || g.Turn != "" || g.Conversation != w.first.Conversation || g.User != w.bob || g.Model.Account != "codex.1" || g.Model.Provider != "cli-codex" {
		t.Fatalf("went on with %+v", g)
	}
	if turn.Item != w.first.Item+":2" || turn.AfterWait == "" || !turn.Continues || turn.Login != w.login {
		t.Fatalf("work = %+v", turn)
	}
	if n := w.scalar(`SELECT count(*) FROM conversations WHERE id = ? AND cli_permissions = 'ask'`, w.first.Conversation); n != 1 {
		t.Fatal("the chat still allows everything")
	}
	if err := w.allowed(turn); err != nil {
		t.Fatalf("allowed = %v", err)
	}
	run := w.shown(w.r)
	if run.State != RunRunning || run.FinishedAt != nil || run.ContinueUntil != nil || len(run.Continued) != 1 || run.Continued[0] != (Continued{At: "2026-12-01T11:51:10.000Z", After: string(apierr.CodeRoutineApprovalExpired)}) {
		t.Fatalf("run = %+v", run)
	}
	if asked := w.reviewed().Asked; len(asked) != 0 {
		t.Fatalf("the new attempt shows the old question: %+v", asked)
	}
	w.send(turn)
	w.finishTurn(turn)
	w.settlesAs(conversations.TurnOK, "2026-12-01T12:10:00Z")
	if got := w.ended(); got != RunDone || w.runCount(w.r.ID) != 1 || len(w.st.starts) != 1 || w.open() != 0 || w.events() != 1 {
		t.Fatalf("run = %q, %d runs, %d starts, %d open, %d events", got, w.runCount(w.r.ID), len(w.st.starts), w.open(), w.events())
	}
	w.refuses2(ErrContinueOver)
}

func (w *limitedWorld) refuses2(want error) {
	w.t.Helper()
	went := len(w.st.goOns)
	if err := w.goesOn(w.reviewed().Attempt); !errors.Is(err, want) || len(w.st.goOns) != went {
		w.t.Fatalf("continue = %v, want %v; went on %d times", err, want, len(w.st.goOns)-went)
	}
}

func TestADoubleClickContinuesARunOnce(t *testing.T) {
	w := newExpiredWorld(t)
	var wg sync.WaitGroup
	errs := make([]error, 4)
	for i := range errs {
		wg.Go(func() { errs[i] = w.goesOn(1) })
	}
	wg.Wait()
	ok := 0
	for _, err := range errs {
		if err == nil {
			ok++
		} else if !errors.Is(err, ErrRunning) {
			t.Fatalf("another click = %v", err)
		}
	}
	if ok != 1 || len(w.st.goOns) != 1 || w.events() != 1 {
		t.Fatalf("%d accepted, went on %d times, %d events", ok, len(w.st.goOns), w.events())
	}
}

func TestAClickOnAnAttemptSeenBeforeAnotherOneDoesNothing(t *testing.T) {
	w := newExpiredWorld(t)
	turn := w.secondAttempt()
	w.send(turn)
	w.expires(turn, "2026-12-01T11:52:00Z", "2026-12-01T12:33:00Z")
	if err := w.goesOn(1); !errors.Is(err, ErrContinueOver) || len(w.st.goOns) != 1 {
		t.Fatalf("the old page = %v, went on %d times", err, len(w.st.goOns))
	}
	if asked := w.reviewed().Asked; len(asked) != 1 || asked[0].Input != "make deploy" {
		t.Fatalf("asked = %+v", asked)
	}
	if err := w.goesOn(2); err != nil {
		t.Fatal(err)
	}
	if turn := w.wentOn(); turn.Item != w.first.Item+":3" {
		t.Fatalf("work = %+v", turn)
	}
}

func TestTheNextOccurrenceEndsTheOfferAndRunsOnce(t *testing.T) {
	w := newExpiredWorld(t)
	if until := w.shown(w.r).ContinueUntil; until == nil || *until != "2026-12-02T11:00:00.000Z" {
		t.Fatalf("offered until %v", until)
	}
	first := w.runID()
	w.at("2026-12-02T10:59:59Z")
	if review := w.reviewed(); review.Refusal != nil {
		t.Fatalf("just before = %+v", review.Refusal)
	}
	w.at("2026-12-02T11:00:00Z")
	w.refuses(ErrContinueOver)
	w.runDue()
	if n := w.runCount(w.r.ID); n != 2 || len(w.st.starts) != 2 {
		t.Fatalf("%d runs, %d starts", n, len(w.st.starts))
	}
	if _, err := w.svc.Continue(t.Context(), w.ws, w.bob, w.r.ID, first, 1, signedIn); !errors.Is(err, ErrContinueOver) {
		t.Fatalf("the older run = %v", err)
	}
	w.later("2026-12-02T11:01:00Z")
	if n := w.runCount(w.r.ID); n != 2 {
		t.Fatalf("%d runs", n)
	}
}

func TestANewRunEndsTheOffer(t *testing.T) {
	w := newExpiredWorld(t)
	first := w.runID()
	w.at("2026-12-01T12:00:00Z")
	if _, err := w.svc.RunNow(t.Context(), w.ws, w.bob, w.r.ID); err != nil {
		t.Fatal(err)
	}
	w.exec(`UPDATE routine_runs SET state = 'done' WHERE id <> ?`, first)
	if _, err := w.svc.Continue(t.Context(), w.ws, w.bob, w.r.ID, first, 1, signedIn); !errors.Is(err, ErrContinueOver) || len(w.st.goOns) != 0 {
		t.Fatalf("continue = %v", err)
	}
}

func TestTheOccurrenceThatComesDueWhileAContinuedRunWorksIsSkipped(t *testing.T) {
	w := newExpiredWorld(t)
	w.at("2026-12-02T10:50:00Z")
	turn := w.secondAttempt()
	w.send(turn)
	w.later("2026-12-02T11:00:05Z")
	if n := w.runCount(w.r.ID); n != 1 || w.ended() != RunRunning {
		t.Fatalf("%d runs, %q", n, w.ended())
	}
	if next := w.runJob(w.r, w.bob); runAt(next) != "2026-12-03T11:00:00Z" {
		t.Fatalf("next run = %s", runAt(next))
	}
}

func (w *limitedWorld) pause(reason string) {
	w.exec(`UPDATE routines SET paused_at = ?, paused_reason = ? WHERE id = ?`, w.svc.stamp(), reason, w.r.ID)
}

func TestTheOfferOfAPausedRoutineEndsAfterSevenDaysAndLeavesItPaused(t *testing.T) {
	w := newExpiredWorld(t)
	w.pause("")
	if until := w.shown(w.r).ContinueUntil; until == nil || *until != "2026-12-08T11:51:10.000Z" {
		t.Fatalf("offered until %v", until)
	}
	w.at("2026-12-08T11:51:10Z")
	w.refuses(ErrContinueOver)
	w.at("2026-12-08T11:51:09Z")
	turn := w.secondAttempt()
	w.send(turn)
	w.finishTurn(turn)
	w.svc.SetLimits(func(context.Context, *sql.Tx, int64, string, string, time.Time) (bool, time.Time, error) {
		return true, w.now.Add(time.Hour), nil
	})
	w.exec(`INSERT INTO cli_switching (user_id, wait_for_limit) VALUES (?, 1)`, w.bob)
	w.settlesAs(conversations.TurnLimit, "2026-12-08T12:00:00Z")
	if got := w.ended(); got != limitHit {
		t.Fatalf("a paused routine's run at the limit = %q", got)
	}
	if n := w.scalar(`SELECT count(*) FROM routines WHERE id = ? AND paused_at IS NOT NULL`, w.r.ID); n != 1 {
		t.Fatal("continuing turned the routine on")
	}
}

func TestARunIsNotContinuedAfterWhatItRanOnChanged(t *testing.T) {
	for name, tc := range map[string]struct {
		change func(w *limitedWorld)
		want   error
	}{
		"another login":          {func(w *limitedWorld) { w.login++ }, ErrContinueChanged},
		"signed out":             {func(w *limitedWorld) { w.login = 0 }, ErrContinueChanged},
		"edited":                 {func(w *limitedWorld) { w.edits(w.r) }, ErrContinueChanged},
		"accepted again":         {func(w *limitedWorld) { w.accept(w.r) }, ErrContinueChanged},
		"turned off by an admin": {func(w *limitedWorld) { w.pause(PauseAdmin) }, ErrAdminPaused},
		"used its calls":         {func(w *limitedWorld) { w.fillCalls(w.r.ID, MaxCallsPerDay, "2026-12-01T11:40:00.000Z") }, ErrCallLimit},
		"a message in the chat":  {func(w *limitedWorld) { w.exec(`UPDATE conversations SET routine_interrupted = 1`) }, ErrContinueMoved},
		"an archived chat":       {func(w *limitedWorld) { w.exec(`UPDATE conversations SET archived_at = created_at`) }, ErrContinueMoved},
		"a chat in the trash":    {func(w *limitedWorld) { w.exec(`UPDATE conversations SET trashed_at = 1`) }, ErrContinueMoved},
		"a participant": {func(w *limitedWorld) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, w.first.Conversation, w.ann)
		}, ErrContinueMoved},
		"a space it had is closed": {func(w *limitedWorld) { w.spaces = unattended.Refuse(unattended.ReasonSpaceLost, "closed") }, ErrContinueSpace},
		"all attempts used": {func(w *limitedWorld) {
			w.exec(`UPDATE routine_runs SET attempt = ?`, MaxAttempts)
		}, ErrContinueLimit},
		"stopped by its owner": {func(w *limitedWorld) {
			w.exec(`UPDATE routine_runs SET error_code = ?`, string(apierr.CodeRoutineStopped))
		}, ErrContinueOver},
	} {
		t.Run(name, func(t *testing.T) {
			w := newExpiredWorld(t)
			w.at("2026-12-01T11:53:00Z")
			tc.change(w)
			w.refuses(tc.want)
		})
	}
}

func TestAPolicyThatRefusesTheAgentRefusesToContinueWithItsReason(t *testing.T) {
	w := newExpiredWorld(t)
	w.denyClass("external")
	if review := w.reviewed(); review.Refusal == nil || review.Refusal.Code != string(apierr.CodeAgentPolicyModelDenied) || review.Refusal.Params["reason"] == nil {
		t.Fatalf("review = %+v", review.Refusal)
	}
	if err := w.goesOn(1); err == nil || len(w.st.goOns) != 0 {
		t.Fatalf("continue = %v", err)
	}
}

func TestARunWhoseTurnIsStillOwedItsStopIsNotContinued(t *testing.T) {
	w := &limitedWorld{codingWorld: newCodingWorld(t)}
	w.r = w.active(nil)
	w.asked, w.first = w.waits(w.r)
	w.asked.wait = Wait{Expired: true}
	w.settlesAs(conversations.TurnApprovalExpired, "2026-12-01T11:51:10Z")
	if !w.owes(w.first) {
		t.Fatal("the turn is not owed a stop")
	}
	w.refuses(ErrContinueStopping)
	w.finishTurn(w.first)
	w.secondAttempt()
}

func TestWhatChangesWhileARunIsSentOnRefusesIt(t *testing.T) {
	for name, change := range map[string]func(w *limitedWorld){
		"a viewer": func(w *limitedWorld) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.first.Conversation, w.ann)
		},
		"a participant": func(w *limitedWorld) {
			w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, w.first.Conversation, w.ann)
		},
		"the login":           func(w *limitedWorld) { w.login++ },
		"a space":             func(w *limitedWorld) { w.spaces = unattended.Refuse(unattended.ReasonSpaceLost, "closed") },
		"the next occurrence": func(w *limitedWorld) { w.now = *at(w.t, "2026-12-02T11:00:00Z") },
		"the chat":            func(w *limitedWorld) { w.exec(`UPDATE conversations SET routine_interrupted = 1`) },
		"the membership":      func(w *limitedWorld) { w.exec(`DELETE FROM memberships WHERE user_id = ?`, w.bob) },
	} {
		t.Run(name, func(t *testing.T) {
			w := newExpiredWorld(t)
			w.st.beforeGoOn = func() { change(w) }
			err := w.goesOn(1)
			var refused *apierr.Error
			if !errors.As(err, &refused) || len(w.st.goOns) != 0 || w.events() != 0 {
				t.Fatalf("continue = %v, went on %d times, %d events", err, len(w.st.goOns), w.events())
			}
			if n := w.scalar(`SELECT count(*) FROM routine_runs WHERE state <> 'failed' OR attempt <> 1 OR continued <> '[]'`); n != 0 {
				t.Fatal("the run was opened again")
			}
		})
	}
}

func TestASessionThatEndsBeforeTheSendingContinuesNothing(t *testing.T) {
	w := newExpiredWorld(t)
	asked := 0
	_, err := w.svc.Continue(t.Context(), w.ws, w.bob, w.r.ID, w.runID(), 1, func(context.Context, *sql.Tx) error {
		if asked++; asked > 1 {
			return ErrNotFound
		}
		return nil
	})
	if !errors.Is(err, ErrNotFound) || asked != 2 || w.ended() != expired {
		t.Fatalf("continue = %v after %d questions, run %q", err, asked, w.ended())
	}
}

func TestARunTheAgentRuntimeRefusedIsPutBackAndNeverSentOnItsOwn(t *testing.T) {
	for name, tc := range map[string]struct {
		crash bool
		state string
		want  string
	}{
		"refused":                   {false, "refused", expired},
		"refused after a restart":   {true, "refused", expired},
		"lost":                      {false, "lost", unknown},
		"lost after a restart":      {true, "lost", unknown},
		"admitted after a restart":  {true, "admitted", RunRunning},
		"unsettled after a restart": {true, "", RunRunning},
	} {
		t.Run(name, func(t *testing.T) {
			w := newExpiredWorld(t)
			w.st.leaves = tc.state
			if tc.crash {
				w.st.leaves = "pending"
			}
			err := w.goesOn(1)
			if tc.crash != (err == nil) {
				t.Fatalf("continue = %v", err)
			}
			if tc.crash {
				if got := w.ended(); got != RunRunning {
					t.Fatalf("while its sending is open = %q", got)
				}
				w.refuses2(ErrRunning)
				if tc.state != "" {
					w.exec(`UPDATE continue_attempts SET state = ?1, submission_id = 201, ended_at = CASE WHEN ?1 = 'admitted' THEN NULL ELSE created_at END`, tc.state)
				}
				w.restarted()
				w.later("2026-12-01T11:53:00Z")
			}
			if got := w.ended(); got != tc.want || len(w.st.goOns) != 1 {
				t.Fatalf("run = %q, went on %d times", got, len(w.st.goOns))
			}
			if tc.want == RunRunning {
				return
			}
			if n := w.open(); n != 0 {
				t.Fatalf("%d rows are open", n)
			}
			w.later("2026-12-01T11:55:00Z")
			if n := len(w.st.goOns); n != 1 {
				t.Fatalf("went on %d times", n)
			}
			run := w.shown(w.r)
			if told := len(run.Continued) == 1 && run.Continued[0].Refused; tc.want == expired && (told != tc.crash || !told && len(run.Continued) != 0 || run.ContinueUntil == nil || len(w.reviewed().Asked) != 1) {
				t.Fatalf("put back = %+v", run)
			}
			w.st.leaves = ""
			if err := w.goesOn(1); err != nil {
				t.Fatalf("again = %v", err)
			}
			if n := w.scalar(`SELECT count(DISTINCT json_extract(details, '$.sending')) FROM audit_events WHERE action = ?`, audit.RoutineRunContinued); n != 2 || w.events() != 2 {
				t.Fatalf("%d events with %d numbers", w.events(), n)
			}
		})
	}
}

func TestAContinuedRunHasItsOwnThirtyMinutesAndIsNoFailureForTheBreaker(t *testing.T) {
	w := newExpiredWorld(t)
	w.exec(`UPDATE routines SET failures_in_row = ? WHERE id = ?`, MaxFailuresInRow-1, w.r.ID)
	turn := w.secondAttempt()
	w.send(turn)
	w.later("2026-12-01T12:20:00Z")
	if got := w.ended(); got != RunRunning {
		t.Fatalf("after 29 minutes = %q", got)
	}
	w.later("2026-12-01T12:21:30Z")
	if got := w.ended(); got != "failed "+string(apierr.CodeRoutineTimedOut) {
		t.Fatalf("after 30 minutes = %q", got)
	}
	if !w.owes(turn) {
		t.Fatal("the turn is not owed a stop")
	}
	if n := w.scalar(`SELECT count(*) FROM routines WHERE id = ? AND paused_at IS NULL AND failures_in_row = ?`, w.r.ID, MaxFailuresInRow-1); n != 1 {
		t.Fatal("the breaker counted the continued run")
	}
	if n := w.scalar(`SELECT count(*) FROM notifications WHERE kind = ?`, string(notifications.KindRoutineFailed)); n != 2 {
		t.Fatalf("%d notices", n)
	}
}

func TestWhatEndsAContinuedRunOwesItsTurnTheStop(t *testing.T) {
	for name, tc := range map[string]struct {
		do   func(w *limitedWorld)
		want string
	}{
		"edited":                 {func(w *limitedWorld) { w.edits(w.r) }, "failed " + string(apierr.CodeRoutineAcceptanceEnded)},
		"turned off by an admin": {func(w *limitedWorld) { w.switches(w.r, false) }, "failed " + string(apierr.CodeRoutineAdminPaused)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newExpiredWorld(t)
			turn := w.secondAttempt()
			w.send(turn)
			tc.do(w)
			if !w.owes(turn) {
				t.Fatal("the turn is not owed a stop")
			}
			w.later("2026-12-01T11:53:00Z")
			if got := w.ended(); got != tc.want {
				t.Fatalf("run = %q, want %q", got, tc.want)
			}
		})
	}
}

func TestAContinuedRunWithoutItsSessionSaysSo(t *testing.T) {
	w := newExpiredWorld(t)
	turn := w.secondAttempt()
	w.refused(turn, unattended.ReasonSessionLost)
	w.settlesAs(conversations.TurnFailed, "2026-12-01T11:53:00Z")
	if got := w.ended(); got != "failed "+string(apierr.CodeRoutineSessionLost) {
		t.Fatalf("run = %q", got)
	}
	w.refuses2(ErrContinueOver)
}

func TestTheLastAttemptDoesNotWaitForALimit(t *testing.T) {
	w := newLimitedWorld(t)
	w.exec(`UPDATE routine_runs SET attempt = ?`, MaxAttempts)
	turn := w.work(w.first.Conversation)
	turn.Item = w.first.Item + ":6"
	w.exec(`DROP TRIGGER unattended_turns_forward`)
	w.exec(`UPDATE unattended_turns SET item = ?`, turn.Item)
	w.limits(w.first, "2026-12-01T11:10:00Z")
	if got := w.ended(); got != limitHit {
		t.Fatalf("run = %q", got)
	}
}

func TestARestoreEndsAContinuedRunAndOffersItAgainWithoutStartingAnything(t *testing.T) {
	for name, sent := range map[string]bool{"while it works": true, "while it is sent": false} {
		t.Run(name, func(t *testing.T) {
			w := newExpiredWorld(t)
			if !sent {
				w.st.leaves = "pending"
			}
			if err := w.goesOn(1); err != nil {
				t.Fatal(err)
			}
			if sent {
				w.send(w.wentOn())
			}
			w.restored()
			w.startsAgain()
			if got := w.ended(); got != unknown || len(w.st.goOns) != 1 {
				t.Fatalf("run = %q, went on %d times", got, len(w.st.goOns))
			}
			if n := w.scalar(`SELECT count(*) FROM notifications WHERE kind = ?`, string(notifications.KindRoutineFailed)); n != 2 {
				t.Fatalf("%d notices", n)
			}
			w.later("2026-12-01T12:30:00Z")
			if len(w.st.goOns) != 1 || w.shown(w.r).ContinueUntil == nil {
				t.Fatalf("went on %d times, run %+v", len(w.st.goOns), w.shown(w.r))
			}
		})
	}
}

func TestTheQuestionOfAnOlderRunIsForgotten(t *testing.T) {
	w := newExpiredWorld(t)
	asked := func() int64 { return w.scalar(`SELECT count(*) FROM routine_runs WHERE asked <> ''`) }
	if got := w.reviewed(); len(got.Asked) != 1 || got.Asked[0] != (Question{Tool: "Bash", Kind: "command", Input: "make deploy"}) || asked() != 1 {
		t.Fatalf("review = %+v", got)
	}
	w.asked.wait = Wait{}
	w.at("2026-12-02T11:00:05Z")
	w.runDue()
	w.settlesAs(conversations.TurnFailed, "2026-12-02T11:01:00Z")
	if n := w.runCount(w.r.ID); n != 2 || asked() != 0 {
		t.Fatalf("%d runs, %d questions kept", n, asked())
	}
}

func TestAnAnsweredQuestionIsForgotten(t *testing.T) {
	w := &limitedWorld{codingWorld: newCodingWorld(t)}
	w.r = w.active(nil)
	w.asked, w.first = w.waits(w.r)
	w.asked.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z"), Asked: []Question{{Tool: "Bash"}}}
	w.later("2026-12-01T11:11:00Z")
	if len(w.reviewed().Asked) != 1 {
		t.Fatal("the open question is not shown")
	}
	w.asked.wait = Wait{Waited: time.Minute}
	w.later("2026-12-01T11:12:00Z")
	if len(w.reviewed().Asked) != 0 {
		t.Fatal("the answered question is still shown")
	}
}

func TestOnlyTheOwnerReviewsAndContinuesARun(t *testing.T) {
	w := newExpiredWorld(t)
	for name, who := range map[string]int64{"an admin": w.ann, "a stranger": 999} {
		if _, err := w.svc.Review(t.Context(), w.ws, who, w.r.ID, w.runID()); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s reviewed it: %v", name, err)
		}
		if _, err := w.svc.Continue(t.Context(), w.ws, who, w.r.ID, w.runID(), 1, signedIn); !errors.Is(err, ErrNotFound) {
			t.Errorf("%s continued it: %v", name, err)
		}
	}
	other := w.create(w.bob, "Other")
	if _, err := w.svc.Continue(t.Context(), w.ws, w.bob, other.ID, w.runID(), 1, signedIn); !errors.Is(err, ErrNotFound) {
		t.Errorf("through another routine: %v", err)
	}
	if len(w.st.goOns) != 0 || w.events() != 0 || w.ended() != expired {
		t.Fatalf("went on %d times, %d events, %q", len(w.st.goOns), w.events(), w.ended())
	}
	all, err := w.svc.ListAll(t.Context(), w.ws, w.ann)
	if err != nil || len(all) == 0 {
		t.Fatalf("admin list = %+v, %v", all, err)
	}
	for _, r := range all {
		if r.LastRun != nil && r.LastRun.ContinueUntil != nil {
			t.Fatal("an admin is offered to continue another person's run")
		}
	}
}

func (w *limitedWorld) kept() int64 {
	return w.scalar(`SELECT count(*) FROM routine_runs WHERE asked <> ''`)
}

func TestTheQuestionGoesWithItsConversation(t *testing.T) {
	w := newExpiredWorld(t)
	w.exec(`DELETE FROM conversations WHERE id = ?`, w.first.Conversation)
	if w.kept() != 0 || len(w.reviewed().Asked) != 0 {
		t.Fatalf("%d questions kept, review %+v", w.kept(), w.reviewed().Asked)
	}
}

func TestTheQuestionIsForgottenOnceTheOfferEnded(t *testing.T) {
	w := newExpiredWorld(t)
	w.pause("")
	forget := func() {
		t.Helper()
		if err := w.svc.ForgetEndedOffers(t.Context()); err != nil {
			t.Fatal(err)
		}
	}
	w.at("2026-12-08T11:51:09Z")
	if forget(); w.kept() != 1 || len(w.reviewed().Asked) != 1 {
		t.Fatalf("%d questions kept while it is offered", w.kept())
	}
	w.at("2026-12-08T11:51:10Z")
	if len(w.reviewed().Asked) != 0 {
		t.Fatal("the review shows it after the offer")
	}
	if forget(); w.kept() != 0 {
		t.Fatal("it is kept after the offer")
	}
}

func TestANewRunForgetsTheQuestionWhenItStarts(t *testing.T) {
	for name, start := range map[string]func(w *limitedWorld){
		"by hand": func(w *limitedWorld) {
			if _, err := w.svc.RunNow(w.t.Context(), w.ws, w.bob, w.r.ID); err != nil {
				w.t.Fatal(err)
			}
		},
		"on its schedule": func(w *limitedWorld) {
			w.at("2026-12-02T11:00:05Z")
			w.runDue()
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newExpiredWorld(t)
			start(w)
			if w.runCount(w.r.ID) != 2 || w.kept() != 0 {
				t.Fatalf("%d runs, %d questions kept", w.runCount(w.r.ID), w.kept())
			}
		})
	}
}

func TestARunWithNoUsableConversationHasNoOffer(t *testing.T) {
	for name, change := range map[string]string{
		"deleted":        `DELETE FROM conversations`,
		"in the trash":   `UPDATE conversations SET trashed_at = 1`,
		"never made one": `UPDATE routine_runs SET conversation_id = NULL`,
	} {
		t.Run(name, func(t *testing.T) {
			w := newExpiredWorld(t)
			if w.shown(w.r).ContinueUntil == nil {
				t.Fatal("no offer before")
			}
			w.exec(change)
			if until := w.shown(w.r).ContinueUntil; until != nil {
				t.Fatalf("offered until %s", *until)
			}
			w.refuses(ErrContinueMoved)
			if asked := w.reviewed().Asked; len(asked) != 0 {
				t.Fatalf("asked = %+v", asked)
			}
		})
	}
}

func TestOnlyAQuestionTheWorkerSaysExpiredIsShownAsUnanswered(t *testing.T) {
	if w := newExpiredWorld(t); !w.reviewed().Unanswered {
		t.Fatal("the expired question is not shown as unanswered")
	}
	w := &limitedWorld{codingWorld: newCodingWorld(t)}
	w.r = w.active(nil)
	w.asked, w.first = w.waits(w.r)
	w.asked.wait = Wait{Since: at(t, "2026-12-01T11:10:00Z"), Until: at(t, "2026-12-01T11:50:00Z"), Asked: []Question{{Tool: "Bash"}}}
	w.later("2026-12-01T11:11:00Z")
	w.asked.err = errors.New("the worker lost the turn")
	w.finishTurn(w.first)
	w.settlesAs(conversations.TurnEffectsUnknown, "2026-12-01T11:12:00Z")
	if review := w.reviewed(); w.ended() != unknown || len(review.Asked) != 1 || review.Unanswered {
		t.Fatalf("run %q, review %+v", w.ended(), review)
	}
}

func TestTheReviewSaysWhenOthersCanReadTheChat(t *testing.T) {
	w := newExpiredWorld(t)
	if w.reviewed().Viewers {
		t.Fatal("nobody else reads the chat")
	}
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.first.Conversation, w.ann)
	if review := w.reviewed(); !review.Viewers {
		t.Fatalf("review = %+v", review)
	}
	w.refuses(ErrContinueMoved)
}
