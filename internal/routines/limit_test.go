package routines

import (
	"context"
	"database/sql"
	"errors"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/unattended"
)

type limitedWorld struct {
	*codingWorld
	r     Routine
	first unattended.Work
	until time.Time
}

const (
	limitEnd  = "failed " + string(apierr.CodeRoutineLimitWaitEnded)
	limitHit  = "failed " + string(apierr.CodeRoutineLimitReached)
	limitLate = "2026-12-01T14:00:05Z"
)

func newLimitedWorld(t *testing.T) *limitedWorld {
	t.Helper()
	w := &limitedWorld{codingWorld: newCodingWorld(t), until: *at(t, "2026-12-01T14:00:00Z")}
	w.svc.SetLimits(func(_ context.Context, _ *sql.Tx, user int64, account, model string, now time.Time) (bool, time.Time, error) {
		if user != w.bob || account != "codex.1" || model != "default" {
			t.Errorf("the limit of %d %s %s was asked", user, account, model)
		}
		return w.until.After(now), w.until, nil
	})
	w.exec(`INSERT INTO cli_switching (user_id, wait_for_limit) VALUES (?, 1)`, w.bob)
	w.r = w.active(nil)
	w.first = w.claimedRun(w.r)
	return w
}

func (w *limitedWorld) limits(turn unattended.Work, when string) {
	w.t.Helper()
	w.finishTurn(turn)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnLimit}
	w.later(when)
	w.st.outcome = conversations.Outcome{}
}

func newWaitingWorld(t *testing.T) *limitedWorld {
	t.Helper()
	w := newLimitedWorld(t)
	w.limits(w.first, "2026-12-01T11:10:00Z")
	if run := w.shown(w.r); run.State != RunRunning || run.Waiting != WaitLimit || run.WaitingUntil == nil || *run.WaitingUntil != "2026-12-01T14:00:00.000Z" {
		t.Fatalf("run = %+v", run)
	}
	return w
}

func (w *limitedWorld) shares() {
	w.t.Helper()
	w.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, w.first.Conversation, w.ann)
}

func (w *limitedWorld) ended() string {
	w.t.Helper()
	run := w.shown(w.r)
	if run.ErrorCode == "" {
		return run.State
	}
	return run.State + " " + run.ErrorCode
}

func (w *limitedWorld) open() int64 {
	w.t.Helper()
	return w.scalar(`SELECT count(*) FROM unattended_turns WHERE state <> 'ended'`)
}

func (w *limitedWorld) wentOn() unattended.Work {
	w.t.Helper()
	if len(w.st.goOns) == 0 {
		w.t.Fatal("the run did not go on")
	}
	return w.work(w.first.Conversation, int64(200+len(w.st.goOns)))
}

func (w *limitedWorld) neverGoesOn(want string) {
	w.t.Helper()
	w.later(limitLate)
	if got := w.ended(); got != want || len(w.st.goOns) != 0 || w.open() != 0 {
		w.t.Fatalf("run = %q, want %q; went on %d times, %d open", got, want, len(w.st.goOns), w.open())
	}
	w.later("2026-12-01T15:00:00Z")
	if got := w.ended(); got != want || len(w.st.goOns) != 0 {
		w.t.Fatalf("later: %q, went on %d times", got, len(w.st.goOns))
	}
}

func TestALimitedRunWaitsForTheResetAndGoesOnOnTheAcceptedAccount(t *testing.T) {
	w := newWaitingWorld(t)
	w.later("2026-12-01T13:59:00Z")
	if got := w.ended(); got != RunRunning || len(w.st.goOns) != 0 || w.open() != 1 {
		t.Fatalf("before the reset: %q, went on %d times, %d open", got, len(w.st.goOns), w.open())
	}
	w.later(limitLate)
	turn := w.wentOn()
	g := w.st.goOns[0]
	if g.Model.Account != "codex.1" || g.Model.Provider != "cli-codex" || g.Model.ModelID != "default" || g.Turn != "a" || g.User != w.bob || g.Conversation != w.first.Conversation {
		t.Fatalf("went on with %+v", g)
	}
	if turn.Item != w.first.Item+":2" || turn.Account != "codex.1" || turn.Login != w.login || turn.AfterWait == "" || !turn.Continues {
		t.Fatalf("work = %+v", turn)
	}
	if old := w.work(w.first.Conversation, 101); old.Item != w.first.Item || old.AfterWait != "" {
		t.Fatalf("the first submission is now for %+v", old)
	}
	if err := w.allowed(turn); err != nil {
		t.Fatalf("allowed = %v", err)
	}
	w.send(turn)
	if run := w.shown(w.r); run.State != RunRunning || run.Waiting != "" || run.WaitingUntil != nil || w.open() != 1 {
		t.Fatalf("while it goes on = %+v, %d open", run, w.open())
	}
	w.finishTurn(turn)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnOK}
	w.later("2026-12-01T14:01:00Z")
	if got := w.ended(); got != RunDone || len(w.st.goOns) != 1 || len(w.st.starts) != 1 {
		t.Fatalf("run = %q, went on %d times, started %d", got, len(w.st.goOns), len(w.st.starts))
	}
	if n := w.scalar(`SELECT failures_in_row FROM routines WHERE id = ?`, w.r.ID); n != 0 {
		t.Fatalf("%d failures", n)
	}
}

func TestTheTimeWaitedForALimitIsNoTimeWorkedAndEveryAttemptSharesTheThirtyMinutes(t *testing.T) {
	w := newWaitingWorld(t)
	w.later(limitLate)
	w.send(w.wentOn())
	w.later("2026-12-01T14:19:00Z")
	if got := w.ended(); got != RunRunning {
		t.Fatalf("after 29 minutes of work = %q", got)
	}
	w.later("2026-12-01T14:20:30Z")
	if got := w.ended(); got != "failed "+string(apierr.CodeRoutineTimedOut) {
		t.Fatalf("after 30 minutes of work = %q", got)
	}
}

func TestTheOwnersAnswerInALaterAttemptKeepsTheTimeWorkedBefore(t *testing.T) {
	w := newWaitingWorld(t)
	w.later(limitLate)
	turn := w.wentOn()
	w.send(turn)
	f := &fakeWaits{wait: Wait{Since: at(t, "2026-12-01T14:05:05Z"), Until: at(t, "2026-12-01T20:00:00Z")}}
	w.svc.SetWaits(f)
	w.at("2026-12-01T14:06:00Z")
	w.follow(turn)
	if worked := w.scalar(`SELECT worked_ms FROM routine_runs`); worked < 895_000 || worked > 905_000 {
		t.Fatalf("worked %d ms, want the 10 minutes before the limit and 5 after", worked)
	}
	w.follow(w.first)
	if run := w.shown(w.r); run.Waiting != WaitApproval {
		t.Fatalf("run = %+v", run)
	}
}

func TestReadingAnAnswerNeverReplacesAWaitForALimit(t *testing.T) {
	w := newWaitingWorld(t)
	w.svc.SetWaits(&fakeWaits{wait: Wait{Expired: true}})
	stale := runRow{ID: w.onlyRun(w.r.ID).id, Attempt: 1}
	w.inTx(func(tx *sql.Tx) error {
		return errors.Join(w.svc.saveWait(t.Context(), tx, stale, Wait{Expired: true}), w.svc.saveWait(t.Context(), tx, stale, Wait{}))
	})
	w.follow(w.first)
	if run := w.shown(w.r); run.Waiting != WaitLimit || run.ErrorCode != "" {
		t.Fatalf("run = %+v", run)
	}
}

func TestAnUnknownResetIsAnHourAway(t *testing.T) {
	w := newLimitedWorld(t)
	w.until = time.Time{}
	w.limits(w.first, "2026-12-01T11:10:00Z")
	if run := w.shown(w.r); run.WaitingUntil == nil || *run.WaitingUntil != "2026-12-01T12:10:00.000Z" {
		t.Fatalf("run = %+v", run)
	}
	w.later("2026-12-01T12:10:01Z")
	w.wentOn()
}

func TestALimitedRunWaitsAtMostFiveTimes(t *testing.T) {
	w := newLimitedWorld(t)
	w.until = time.Time{}
	turn, now := w.first, *at(t, "2026-12-01T11:01:00Z")
	for i := range conversations.MaxLimitWaits {
		w.limits(turn, now.Format(time.RFC3339))
		if got := w.ended(); got != RunRunning {
			t.Fatalf("wait %d: %q", i+1, got)
		}
		now = now.Add(time.Hour + time.Second)
		w.later(now.Format(time.RFC3339))
		turn = w.wentOn()
		w.send(turn)
		now = now.Add(pollEvery + time.Second)
	}
	w.limits(turn, now.Add(time.Minute).Format(time.RFC3339))
	if got := w.ended(); got != limitEnd || len(w.st.goOns) != conversations.MaxLimitWaits || w.open() != 0 {
		t.Fatalf("run = %q, went on %d times, %d open", got, len(w.st.goOns), w.open())
	}
	if n := w.scalar(`SELECT failures_in_row FROM routines WHERE id = ?`, w.r.ID); n != 1 {
		t.Fatalf("%d failures", n)
	}
}

func TestALimitThatHasNotResetWhenDueIsWaitedForAgain(t *testing.T) {
	w := newWaitingWorld(t)
	w.at(limitLate)
	w.until = *at(t, "2026-12-01T16:00:00Z")
	w.runDue()
	if run := w.shown(w.r); run.WaitingUntil == nil || *run.WaitingUntil != "2026-12-01T16:00:00.000Z" || len(w.st.goOns) != 0 {
		t.Fatalf("run = %+v, went on %d times", run, len(w.st.goOns))
	}
	if n := w.scalar(`SELECT wait_count FROM routine_runs`); n != 2 {
		t.Fatalf("%d waits", n)
	}
	w.later("2026-12-01T16:00:01Z")
	w.send(w.wentOn())
}

func TestAWaitMoreThanADayOverdueEndsTheRun(t *testing.T) {
	w := newWaitingWorld(t)
	w.later("2026-12-02T14:00:01Z")
	if n := w.scalar(`SELECT count(*) FROM routine_runs WHERE id = ? AND state = 'failed' AND error_code = ?`, w.first.Item, string(apierr.CodeRoutineLimitWaitEnded)); n != 1 || len(w.st.goOns) != 0 {
		t.Fatalf("ended %d, went on %d times", n, len(w.st.goOns))
	}
}

func TestALimitedRunEndsWhenItMayNotWait(t *testing.T) {
	yes := true
	for name, tc := range map[string]struct {
		change func(*limitedWorld)
		want   string
	}{
		"waiting is off":          {func(w *limitedWorld) { w.exec(`UPDATE cli_switching SET wait_for_limit = 0`) }, limitHit},
		"waiting was never on":    {func(w *limitedWorld) { w.exec(`DELETE FROM cli_switching`) }, limitHit},
		"nothing knows the limit": {func(w *limitedWorld) { w.svc.SetLimits(nil) }, limitHit},
		"the owner used the chat": {func(w *limitedWorld) { w.exec(`UPDATE conversations SET routine_interrupted = 1`) }, limitHit},
		"paused": {func(w *limitedWorld) {
			if _, err := w.svc.Update(w.t.Context(), w.ws, w.bob, w.r.ID, Patch{Paused: &yes}); err != nil {
				w.t.Fatal(err)
			}
		}, limitHit},
		"someone else can read it": {func(w *limitedWorld) { w.shares() }, limitHit},
		"archived":                 {func(w *limitedWorld) { w.exec(`UPDATE conversations SET archived_at = '2026-12-01T11:05:00.000Z'`) }, limitHit},
		"edited":                   {func(w *limitedWorld) { w.edits(w.r) }, "failed " + string(apierr.CodeRoutineAcceptanceEnded)},
		"another login":            {func(w *limitedWorld) { w.login++ }, "failed " + string(apierr.CodeRoutineAcceptanceEnded)},
		"the turn was lost":        {func(w *limitedWorld) { w.losesTurn(w.first) }, "failed " + string(apierr.CodeRoutineEffectsUnknown)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newLimitedWorld(t)
			w.finishUnlessLost(name)
			tc.change(w)
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnLimit}
			w.later("2026-12-01T11:10:00Z")
			if got := w.ended(); got != tc.want {
				t.Fatalf("run = %q, want %q", got, tc.want)
			}
			w.neverGoesOn(tc.want)
		})
	}
}

func (w *limitedWorld) finishUnlessLost(name string) {
	w.t.Helper()
	if name != "the turn was lost" {
		w.finishTurn(w.first)
	}
}

func TestALimitedRunWhoseTurnIsNotConfirmedOverDoesNotWaitYet(t *testing.T) {
	w := newLimitedWorld(t)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnLimit}
	w.later("2026-12-01T11:10:00Z")
	if run := w.shown(w.r); run.State != RunRunning || run.Waiting != "" || w.open() != 1 {
		t.Fatalf("run = %+v, %d open", run, w.open())
	}
	w.later("2026-12-01T11:31:00Z")
	if got := w.ended(); got != "failed "+string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %q", got)
	}
}

func TestWhatEndsAWaitEndsItForGood(t *testing.T) {
	ctx := context.Background()
	pause := func(w *limitedWorld, on bool) {
		if _, err := w.svc.Update(ctx, w.ws, w.bob, w.r.ID, Patch{Paused: &on}); err != nil {
			w.t.Fatal(err)
		}
	}
	for name, tc := range map[string]struct {
		change func(*limitedWorld)
		want   string
	}{
		"paused and resumed":                    {func(w *limitedWorld) { pause(w, true); pause(w, false) }, "failed " + string(apierr.CodeRoutineStopped)},
		"edited":                                {func(w *limitedWorld) { w.edits(w.r) }, "failed " + string(apierr.CodeRoutineAcceptanceEnded)},
		"switched off by an admin and on again": {func(w *limitedWorld) { w.switches(w.r, false, true) }, "failed " + string(apierr.CodeRoutineAdminPaused)},
		"signed in again":                       {func(w *limitedWorld) { w.login++ }, "failed " + string(apierr.CodeRoutineAcceptanceEnded)},
		"closed by the policy":                  {func(w *limitedWorld) { w.denyClass("external") }, "failed " + string(apierr.CodeAgentPolicyModelDenied)},
		"the owner used the chat": {func(w *limitedWorld) {
			w.exec(`UPDATE conversations SET routine_interrupted = 1`)
		}, "failed " + string(apierr.CodeRoutineStopped)},
		"waiting turned off and on again": {func(w *limitedWorld) {
			w.exec(`UPDATE cli_switching SET wait_for_limit = 0`)
			w.exec(`UPDATE cli_switching SET wait_for_limit = 1`)
		}, limitEnd},
		"disabled and enabled again": {func(w *limitedWorld) {
			w.exec(`UPDATE users SET disabled_at = '2026-12-01T12:00:00.000Z' WHERE id = ?`, w.bob)
			w.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, w.bob)
		}, limitEnd},
		"archived and restored": {func(w *limitedWorld) {
			w.exec(`UPDATE conversations SET archived_at = '2026-12-01T12:00:00.000Z'`)
			w.exec(`UPDATE conversations SET archived_at = NULL`)
		}, limitEnd},
		"shared to be read": {func(w *limitedWorld) { w.shares() }, limitEnd},
		"shared to be read and unshared": {func(w *limitedWorld) {
			w.shares()
			w.exec(`DELETE FROM conversation_members`)
		}, limitEnd},
		"a shared space was lost": {func(w *limitedWorld) {
			space := w.scalar(`SELECT id FROM spaces WHERE workspace_id = ? AND owner_id = ?`, w.ws, w.bob)
			w.inTx(func(tx *sql.Tx) error { return unattended.StopFilesOf(ctx, tx, w.ws, space) })
		}, "failed " + string(apierr.CodeRoutineSpaceLost)},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWaitingWorld(t)
			w.at("2026-12-01T12:00:00Z")
			tc.change(w)
			if run := w.shown(w.r); w.open() == 0 && (run.Waiting != "" || run.WaitingUntil != nil) {
				t.Fatalf("the run still says that it waits: %+v", run)
			}
			w.neverGoesOn(tc.want)
		})
	}
}

func TestALimitThatMovedRightBeforeTheRunGoesOnIsWaitedForAndSendsNothing(t *testing.T) {
	w := newWaitingWorld(t)
	w.st.beforeGoOn = func() { w.until = *at(t, "2026-12-01T16:00:00Z") }
	w.later(limitLate)
	w.st.beforeGoOn = nil
	w.later("2026-12-01T14:01:00Z")
	if run := w.shown(w.r); run.Waiting != WaitLimit || run.WaitingUntil == nil || *run.WaitingUntil != "2026-12-01T16:00:00.000Z" || len(w.st.goOns) != 0 {
		t.Fatalf("run = %+v, went on %d times", run, len(w.st.goOns))
	}
	if n := w.scalar(`SELECT attempt FROM routine_runs`); n != 1 {
		t.Fatalf("attempt %d", n)
	}
	w.later("2026-12-01T16:00:01Z")
	w.send(w.wentOn())
}

func TestARunWhoseSessionIsGoneEndsAsUnknown(t *testing.T) {
	w := newWaitingWorld(t)
	w.later(limitLate)
	turn := w.wentOn()
	w.send(turn)
	w.inTx(func(tx *sql.Tx) error {
		return unattended.StopTurn(t.Context(), tx, turnOf(turn), unattended.ReasonSessionLost)
	})
	w.finishTurn(turn)
	w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnFailed}
	w.later("2026-12-01T14:01:00Z")
	if got := w.ended(); got != "failed "+string(apierr.CodeRoutineEffectsUnknown) {
		t.Fatalf("run = %q", got)
	}
}

func TestTheRequestIsSentUnchangedOnlyWhenNoAttemptStartedTheCLI(t *testing.T) {
	for name, launched := range map[string]bool{"never started": false, "started": true} {
		t.Run(name, func(t *testing.T) {
			w := &limitedWorld{codingWorld: newCodingWorld(t)}
			w.svc.SetLimits(func(context.Context, *sql.Tx, int64, string, string, time.Time) (bool, time.Time, error) {
				return false, time.Time{}, nil
			})
			w.exec(`INSERT INTO cli_switching (user_id, wait_for_limit) VALUES (?, 1)`, w.bob)
			w.r = w.active(nil)
			w.first = w.started(w.r)
			if launched {
				w.send(w.first)
				w.finishTurn(w.first)
			} else {
				w.inTx(func(tx *sql.Tx) error {
					return unattended.Refused(t.Context(), tx, w.svc.Turns(), w.first, "identity", turnOf(w.first), "limited", "failed", w.svc.clock())
				})
			}
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnLimit}
			w.later("2026-12-01T11:10:00Z")
			w.st.outcome = conversations.Outcome{}
			w.later("2026-12-01T12:10:01Z")
			if turn := w.wentOn(); w.st.goOns[0].Fresh == launched || turn.Continues != launched {
				t.Fatalf("went on with %+v for %+v", w.st.goOns[0], turn)
			}
		})
	}
}

func TestAWaitingRunGoesOnAfterTheLastOccurrenceWasSkipped(t *testing.T) {
	for name, pauses := range map[string]bool{"left alone": false, "paused by its owner": true} {
		t.Run(name, func(t *testing.T) {
			w := &limitedWorld{codingWorld: newCodingWorld(t), until: *at(t, "2026-12-02T14:00:00Z")}
			w.svc.SetLimits(func(_ context.Context, _ *sql.Tx, _ int64, _, _ string, now time.Time) (bool, time.Time, error) {
				return w.until.After(now), w.until, nil
			})
			w.exec(`INSERT INTO cli_switching (user_id, wait_for_limit) VALUES (?, 1)`, w.bob)
			w.r = w.active(func(in *Input) { in.EndDate = "2026-12-02" })
			w.first = w.claimedRun(w.r)
			w.limits(w.first, "2026-12-01T11:10:00Z")
			w.later("2026-12-02T11:00:05Z")
			if run := w.shown(w.r); run.State != RunRunning || run.Waiting != WaitLimit || w.open() != 1 {
				t.Fatalf("after the skipped occurrence: %+v, %d open", run, w.open())
			}
			if pauses {
				yes := true
				if _, err := w.svc.Update(t.Context(), w.ws, w.bob, w.r.ID, Patch{Paused: &yes}); err != nil {
					t.Fatal(err)
				}
				w.later("2026-12-02T14:00:05Z")
				if got := w.ended(); got != "failed "+string(apierr.CodeRoutineStopped) || len(w.st.goOns) != 0 {
					t.Fatalf("run = %q, went on %d times", got, len(w.st.goOns))
				}
				return
			}
			w.later("2026-12-02T14:00:05Z")
			turn := w.wentOn()
			w.send(turn)
			w.finishTurn(turn)
			w.st.outcome = conversations.Outcome{Settled: true, Status: "done", Result: conversations.TurnOK}
			w.later("2026-12-02T14:01:00Z")
			if got := w.ended(); got != RunDone {
				t.Fatalf("run = %q", got)
			}
			if r, err := w.svc.Get(t.Context(), w.ws, w.bob, w.r.ID); err != nil || !r.Ended || r.PausedAt == nil || r.PausedReason != "" {
				t.Fatalf("routine = %+v, %v", r, err)
			}
		})
	}
}

func TestAChangeRightBeforeTheRunGoesOnIsSeenInTheTransactionThatSendsIt(t *testing.T) {
	for name, change := range map[string]func(*limitedWorld){
		"edited":             func(w *limitedWorld) { w.edits(w.r) },
		"another login":      func(w *limitedWorld) { w.login++ },
		"waiting turned off": func(w *limitedWorld) { w.exec(`UPDATE cli_switching SET wait_for_limit = 0`) },
		"the chat was used":  func(w *limitedWorld) { w.exec(`UPDATE conversations SET routine_interrupted = 1`) },
		"the policy":         func(w *limitedWorld) { w.denyClass("external") },
		"shared to be read":  func(w *limitedWorld) { w.shares() },
		"the limit moved":    func(w *limitedWorld) { w.until = *at(w.t, "2026-12-01T16:00:00Z") },
		"already sent":       func(w *limitedWorld) { w.exec(`UPDATE routine_runs SET waiting = ?`, strings.Repeat("f", 32)) },
		"another wait":       func(w *limitedWorld) { w.exec(`UPDATE routine_runs SET wait_count = wait_count + 1`) },
		"the next attempt":   func(w *limitedWorld) { w.exec(`UPDATE routine_runs SET attempt = 2`) },
		"another job took it": func(w *limitedWorld) {
			w.exec(`UPDATE scheduled_jobs SET lease = lease + 1 WHERE kind = ?`, string(KindFinish))
		},
	} {
		t.Run(name, func(t *testing.T) {
			w := newWaitingWorld(t)
			w.st.beforeGoOn = func() { change(w) }
			w.later(limitLate)
			if len(w.st.goOns) != 0 {
				t.Fatal("the run went on")
			}
		})
	}
}

func TestADeletedRoutineLeavesNoWait(t *testing.T) {
	w := newWaitingWorld(t)
	if err := w.svc.Delete(t.Context(), w.ws, w.bob, w.r.ID); err != nil {
		t.Fatal(err)
	}
	w.later(limitLate)
	if w.open() != 0 || len(w.st.goOns) != 0 {
		t.Fatalf("%d open, went on %d times", w.open(), len(w.st.goOns))
	}
}

func TestAWaitThatEndedAfterTheSendingIsNotClaimed(t *testing.T) {
	w := newWaitingWorld(t)
	w.later(limitLate)
	turn := w.wentOn()
	w.exec(`UPDATE conversations SET routine_interrupted = 1`)
	w.inTx(func(tx *sql.Tx) error {
		_, _, err := unattended.Claim(t.Context(), tx, turn, "identity", turnOf(turn), "sent", w.svc.clock())
		if refused, ok := unattended.AsRefusal(err); !ok || refused.Reason != unattended.ReasonStopped {
			t.Fatalf("claim = %v", err)
		}
		return nil
	})
}

func TestAtMostOneAttemptOfARunIsOpen(t *testing.T) {
	w := newWaitingWorld(t)
	w.later(limitLate)
	turn := w.wentOn()
	w.send(turn)
	third := turn
	third.Item, third.AfterWait = w.first.Item+":3", unattended.WaitTurn(turnKind, w.first.Item+":w2")
	free := third
	free.AfterWait = ""
	for _, other := range []unattended.Work{third, free} {
		tx, err := w.db.Begin()
		if err != nil {
			t.Fatal(err)
		}
		_, _, err = unattended.Claim(t.Context(), tx, other, "identity", turnOf(third), "sent", w.svc.clock())
		_ = tx.Rollback()
		if err == nil {
			t.Fatalf("a second attempt was opened: %+v", other)
		}
	}
}

func TestTheNextOccurrenceIsSkippedWhileARunWaits(t *testing.T) {
	w := newWaitingWorld(t)
	w.until = *at(t, "2026-12-03T14:00:00Z")
	w.exec(`UPDATE routine_runs SET wait_until = '2026-12-03T14:00:00.000Z'`)
	w.later("2026-12-02T11:00:05Z")
	if run := w.onlyRun(w.r.ID); run.state != RunRunning || len(w.st.starts) != 1 {
		t.Fatalf("run = %+v, %d starts", run, len(w.st.starts))
	}
	if j := w.runJob(w.r, w.bob); runAt(j) != "2026-12-03T11:00:00Z" {
		t.Fatalf("next = %+v", j)
	}
}

func TestARestartDuringAWaitSendsTheRunOnOnce(t *testing.T) {
	w := newWaitingWorld(t)
	w.exec(`DELETE FROM scheduled_jobs WHERE kind = ?`, string(KindFinish))
	w.restarted()
	w.later(limitLate)
	w.wentOn()
	w.restarted()
	w.later("2026-12-01T14:01:00Z")
	if len(w.st.goOns) != 1 {
		t.Fatalf("went on %d times", len(w.st.goOns))
	}
}

func TestARunSentOnIsNeverSentTwice(t *testing.T) {
	for state, want := range map[string]string{"pending": RunRunning, "lost": "failed " + string(apierr.CodeRoutineEffectsUnknown)} {
		t.Run(state, func(t *testing.T) {
			w := newWaitingWorld(t)
			w.st.leaves = state
			w.later(limitLate)
			w.restarted()
			w.later("2026-12-01T14:01:00Z")
			if got := w.ended(); got != want || len(w.st.goOns) != 1 {
				t.Fatalf("run = %q, went on %d times", got, len(w.st.goOns))
			}
		})
	}
}

func TestASendingThatWasSurelyRefusedCountsAndIsTriedAgain(t *testing.T) {
	w := newWaitingWorld(t)
	w.st.leaves = "refused"
	when := *at(t, limitLate)
	for range 20 {
		w.later(when.Format(time.RFC3339))
		when = when.Add(pollEvery + time.Second)
	}
	if got := w.ended(); got != limitEnd || len(w.st.goOns) != conversations.MaxLimitWaits || w.open() != 0 {
		t.Fatalf("run = %q, went on %d times, %d open", got, len(w.st.goOns), w.open())
	}
}

func TestARunThatCannotGoOnEndsOrTriesAgain(t *testing.T) {
	for _, tc := range []struct {
		err  error
		want string
	}{{conversations.ErrInactive, limitEnd}, {conversations.ErrRuntimeDown, RunRunning}} {
		w := newWaitingWorld(t)
		w.st.goOnErr = tc.err
		w.later(limitLate)
		if got := w.ended(); got != tc.want {
			t.Fatalf("after %v: %q", tc.err, got)
		}
	}
}

func TestARestoreEndsAWaitAsUnknown(t *testing.T) {
	w := newWaitingWorld(t)
	w.restored()
	w.startsAgain()
	w.neverGoesOn("failed " + string(apierr.CodeRoutineEffectsUnknown))
}

func TestAWaitIsCheckedAgainEvenWhenNothingEndedItsRecord(t *testing.T) {
	for name, change := range map[string]string{
		"turned off":     `UPDATE cli_switching SET wait_for_limit = 0`,
		"routine paused": `UPDATE routines SET paused_at = '2026-12-01T12:00:00.000Z'`,
		"the owner acts": `UPDATE conversations SET routine_interrupted = 1`,
		"shared":         `INSERT INTO conversation_members (conversation_id, user_id, role) SELECT c.id, u.id, 'viewer' FROM conversations c JOIN users u ON u.id <> c.owner_id LIMIT 1`,
		"nothing":        ``,
	} {
		t.Run(name, func(t *testing.T) {
			w := newWaitingWorld(t)
			for _, trigger := range []string{"unattended_waits_routine_paused", "unattended_waits_conversation_used", "unattended_waits_turned_off", "unattended_waits_shared"} {
				w.exec(`DROP TRIGGER ` + trigger)
			}
			if change == "" {
				w.later(limitLate)
				if len(w.st.goOns) != 1 {
					t.Fatalf("went on %d times", len(w.st.goOns))
				}
				return
			}
			w.exec(change)
			w.neverGoesOn(limitEnd)
		})
	}
}
