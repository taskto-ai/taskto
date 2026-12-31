package conversations

import (
	"errors"
	"fmt"
	"net/http"
	"slices"
	"sync"
	"testing"
	"time"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/schedule"
)

func (a *attemptEnv) pendingAttempt() {
	a.t.Helper()
	a.rt.mu.Lock()
	a.rt.lostAnswer = true
	a.rt.attemptErr = errors.New("the runtime is restarting")
	a.rt.mu.Unlock()
	a.replyLands()
	if rec := a.continueOnBackup(); rec.code != http.StatusServiceUnavailable {
		a.t.Fatalf("a continue whose outcome could not be read answered %d %s, want 503", rec.code, rec.body)
	}
	a.mustBe(attemptPending)
	a.rt.mu.Lock()
	a.rt.attemptErr = nil
	a.rt.mu.Unlock()
}

func (a *attemptEnv) runJob() {
	a.t.Helper()
	a.clock.advance(time.Minute)
	a.sch.RunDue(a.t.Context())
}

func (a *attemptEnv) exec(query string, args ...any) {
	a.t.Helper()
	if _, err := a.db.Exec(query, args...); err != nil {
		a.t.Fatal(err)
	}
}

func (a *attemptEnv) attemptsAsked() int {
	a.rt.mu.Lock()
	defer a.rt.mu.Unlock()
	return len(a.rt.attemptReqs)
}

func (a *attemptEnv) ownerLeaves() {
	a.t.Helper()
	a.exec(`DELETE FROM memberships WHERE user_id = ? AND workspace_id = ?`, a.owner.id, a.ws)
}

func (a *attemptEnv) usage() (int64, int64) {
	input, output, _ := agentUsage(a.t, a.env, a.owner.id)
	return input, output
}

func TestAContinueAnsweredWith5xxThatTheRuntimeNeverAdmittedIsAnswered503AndRefused(t *testing.T) {
	for _, code := range []int{http.StatusInternalServerError, http.StatusBadGateway, http.StatusServiceUnavailable} {
		t.Run(fmt.Sprint(code), func(t *testing.T) {
			a := newAttemptEnv(t)
			a.admissionEndsAfterTheRuntimeReturns()
			a.rt.continueErr = &agentrt.StatusError{Code: code, Message: "the runtime failed"}
			a.replyLands()
			rec := a.continueOnBackup()
			if rec.code != http.StatusServiceUnavailable || apiErrorCode(t, rec.body) != string(apierr.CodeAgentNotReady) {
				t.Fatalf("a %d from the runtime that admitted nothing answered %d %s, want 503 agent_not_ready", code, rec.code, rec.body)
			}
			if n := a.attemptsAsked(); n != 1 {
				t.Fatalf("the runtime was asked %d times for the attempt of a %d, want once: an unclear answer is read by the attempt's id", n, code)
			}
			a.mustBe(attemptRefused)
			a.recordedNothing()
		})
	}
}

func TestAContinueAnsweredWith5xxWhoseLookupFailsIsAnswered503AndStaysPending(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.rt.lostAnswer = true
	a.rt.lostWith = &agentrt.StatusError{Code: http.StatusInternalServerError, Message: "internal error"}
	a.rt.attemptErr = errors.New("the runtime is restarting")
	a.replyLands()
	rec := a.continueOnBackup()
	if rec.code != http.StatusServiceUnavailable || apiErrorCode(t, rec.body) != string(apierr.CodeAgentNotReady) {
		t.Fatalf("a 500 whose attempt could not be read answered %d %s, want 503 agent_not_ready", rec.code, rec.body)
	}
	a.mustBe(attemptPending)
	a.rt.mu.Lock()
	a.rt.attemptErr = nil
	a.rt.mu.Unlock()
	a.runJob()
	a.mustBe(attemptSettled)
	a.recordedOnce()
}

func TestAContinueTheRuntimeRefusedOnPurposeNeverAsksTheRuntimeForItsAttempt(t *testing.T) {
	for name, refusal := range map[string]*agentrt.StatusError{
		"a typed 4xx":  {Code: http.StatusConflict, Message: "the conversation moved on", Reason: "moved"},
		"a late admit": errTooLate,
	} {
		t.Run(name, func(t *testing.T) {
			a := newAttemptEnv(t)
			a.rt.continueErr = refusal
			a.replyLands()
			a.continueOnBackup()
			a.mustBe(attemptRefused)
			if n := a.attemptsAsked(); n != 0 {
				t.Fatalf("the runtime was asked %d times for the attempt of a refusal it made on purpose: that answer is final", n)
			}
			a.recordedNothing()
		})
	}
}

func TestAJobThatLostItsClaimWhileItReadsTheReplyWritesNeitherUsageNorSearch(t *testing.T) {
	for name, tc := range map[string]struct {
		hook    func(*fakeRuntime, func())
		state   string
		touches int
	}{
		"during the attempt read": {func(rt *fakeRuntime, f func()) { rt.onAttempt = f }, attemptPending, 0},
		"during the usage read":   {func(rt *fakeRuntime, f func()) { rt.onEntries = f }, attemptAdmitted, 1},
	} {
		t.Run(name, func(t *testing.T) {
			a := newAttemptEnv(t)
			a.admissionEndsAfterTheRuntimeReturns()
			a.pendingAttempt()
			var once sync.Once
			a.rt.mu.Lock()
			tc.hook(a.rt, func() { once.Do(a.ownerLeaves) })
			a.rt.mu.Unlock()
			a.runJob()
			a.mustBe(tc.state)
			if input, output := a.usage(); input != 0 || output != 0 {
				t.Fatalf("a job without its claim recorded %d input and %d output tokens", input, output)
			}
			if n := a.touches(); n != tc.touches {
				t.Fatalf("the conversation was marked updated %d times, want %d", n, tc.touches)
			}
		})
	}
}

func TestAnEndedAttemptIsRemovedByItsJobAfterItsRetentionWithNoOtherContinue(t *testing.T) {
	a := newAttemptEnv(t)
	a.replyLands()
	a.continueOnBackup()
	waitFor(t, "the continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
	a.clock.advance(attemptRetention - time.Minute)
	a.sch.RunDue(t.Context())
	a.mustBe(attemptSettled)
	a.clock.advance(2 * time.Minute)
	a.sch.RunDue(t.Context())
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts`); n != 0 {
		t.Fatalf("%d attempts are kept after their retention with no new continue", n)
	}
	if n := a.countRows(`SELECT COUNT(*) FROM scheduled_jobs WHERE kind = ?`, string(KindSettleContinue)); n != 0 {
		t.Fatalf("%d jobs are left after the attempt was removed", n)
	}
}

func (a *attemptEnv) sweep() {
	a.t.Helper()
	p := Principal{Conversation: a.c.ID, AgentConversation: a.agent, Workspace: a.ws, User: a.owner.id}
	if _, err := a.svc.beginAttempt(a.t.Context(), p, defaultModel, 0, 1, a.clock.now()); err != nil {
		a.t.Fatal(err)
	}
}

func TestAnEndedAttemptWhoseJobIsGoneIsRemovedAfterItsRetentionAndNotBefore(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.pendingAttempt()
	first := a.attemptID()
	a.ownerLeaves()
	a.exec(`UPDATE continue_attempts SET state = 'refused', ended_at = ? WHERE id = ?`, a.clock.now().UnixMilli(), first)
	a.clock.advance(attemptRetention - time.Minute)
	a.sweep()
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE id = ?`, first); n != 1 {
		t.Fatal("an ended attempt was removed inside its retention")
	}
	a.clock.advance(2 * time.Minute)
	a.sweep()
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE id = ?`, first); n != 0 {
		t.Fatal("an ended attempt outlived its retention")
	}
}

func TestALiveAttemptWhoseJobIsGoneIsRemovedOnlyAfterItsAgeAndRetention(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.pendingAttempt()
	first := a.attemptID()
	a.ownerLeaves()
	a.clock.advance(attemptMaxAge + attemptRetention - time.Minute)
	a.sweep()
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE id = ?`, first); n != 1 {
		t.Fatal("a live attempt was removed before its age and retention")
	}
	a.clock.advance(2 * time.Minute)
	a.sweep()
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE id = ?`, first); n != 0 {
		t.Fatal("a live attempt with no job outlived its age and retention")
	}
}

func TestALiveAttemptOfADisabledOwnerIsNeverRemovedByItsAge(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.pendingAttempt()
	first := a.attemptID()
	a.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, a.owner.id)
	a.clock.advance(attemptMaxAge + attemptRetention + time.Hour)
	a.sch.RunDue(t.Context())
	a.sweep()
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE id = ? AND state = 'pending'`, first); n != 1 {
		t.Fatal("a pending attempt whose owner is disabled was removed by its age")
	}
	if n := a.countRows(`SELECT COUNT(*) FROM scheduled_jobs WHERE kind = ? AND dedupe_key = ?`, string(KindSettleContinue), first); n != 1 {
		t.Fatal("the held job of a disabled owner's attempt was lost")
	}
	a.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, a.owner.id)
	a.clock.advance(2 * time.Minute)
	a.sch.RunDue(t.Context())
	if n := a.countRows(`SELECT COUNT(*) FROM continue_attempts WHERE id = ? AND state = 'lost'`, first); n != 1 {
		t.Fatalf("the attempt of the account that was enabled again is %v, want lost", a.states())
	}
}

func TestAnAccountingFailureStillGivesTheFinalReplyItsSearchUpdateAndIsRecordedLater(t *testing.T) {
	for _, how := range []string{"the answer", "the job"} {
		t.Run(how, func(t *testing.T) {
			a := newAttemptEnv(t)
			a.admissionEndsAfterTheRuntimeReturns()
			a.exec(`CREATE TRIGGER no_usage BEFORE INSERT ON agent_usage_daily BEGIN SELECT RAISE(ABORT, 'accounting is down'); END`)
			if how == "the job" {
				a.pendingAttempt()
				a.runJob()
			} else {
				a.replyLands()
				a.continueOnBackup()
			}
			waitFor(t, "the continue to settle", func() bool { return slices.Equal(a.states(), []string{attemptSettled}) })
			if n := a.touches(); n != 2 {
				t.Fatalf("the conversation was marked updated %d times while accounting failed, want 2: the final reply is indexed", n)
			}
			if input, output := a.usage(); input != 0 || output != 0 {
				t.Fatalf("usage %d/%d was recorded through a failing insert", input, output)
			}
			a.exec(`DROP TRIGGER no_usage`)
			p := Principal{Conversation: a.c.ID, AgentConversation: a.agent, Workspace: a.ws, User: a.owner.id}
			for range 2 {
				if err := a.svc.recordAgentUsage(t.Context(), a.rt, p, "backup"); err != nil {
					t.Fatal(err)
				}
			}
			a.recordedOnce()
		})
	}
}

func TestARestartWithTheAgentOffLeavesAPendingAttemptWaitingAndUsesNoTry(t *testing.T) {
	a := newAttemptEnv(t)
	a.admissionEndsAfterTheRuntimeReturns()
	a.pendingAttempt()
	off := New(a.db, nil)
	off.admitLimit, off.admitMargin = a.svc.admitLimit, a.svc.admitMargin
	sch := schedule.New(a.db, access.New(a.db, nil), schedule.Options{Clock: a.clock.now})
	if err := off.EnableSettling(sch); err != nil {
		t.Fatal(err)
	}
	t.Cleanup(off.EndStreams)
	for range 2 {
		a.clock.advance(time.Minute)
		sch.RunDue(t.Context())
	}
	a.mustBe(attemptPending)
	if n := a.countRows(`SELECT COUNT(*) FROM scheduled_jobs WHERE kind = ? AND state = 'pending' AND failed_runs = 0 AND last_error IS NULL`, string(KindSettleContinue)); n != 1 {
		t.Fatal("a job that found the agent off used up a try or ended")
	}
	_, on := a.restart()
	a.clock.advance(time.Minute)
	on.RunDue(t.Context())
	a.mustBe(attemptSettled)
	a.recordedOnce()
}
