package conversations

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/schedule"
)

type waitingPlanner struct {
	testSelection
	plan func(*LimitWait, time.Time) LimitPlan
}

func (p waitingPlanner) PlanLimit(_ context.Context, w *LimitWait, now time.Time) (LimitPlan, error) {
	if p.plan != nil {
		return p.plan(w, now), nil
	}
	return LimitPlan{Model: w.Model, Account: w.Source}, nil
}

func limitEnv(t *testing.T) (*attemptEnv, LimitWait, string) {
	a := newAttemptEnv(t)
	a.svc.SetAccountSelector(waitingPlanner{testSelection: testSelection{a.owner.id}})
	model, err := a.rt.Model(t.Context(), a.agent)
	if err != nil {
		t.Fatal(err)
	}
	p, err := PrincipalOf(t.Context(), a.db, a.c.ID)
	if err != nil {
		t.Fatal(err)
	}
	w := LimitWait{Principal: p, Model: model.ModelRef, Revision: model.Revision, Source: "claude.1", Turn: "first"}
	if err := a.svc.WaitForLimit(t.Context(), w); err != nil || a.jobsOf(KindLimitWait) != 0 {
		t.Fatalf("opted out, err=%v", err)
	}
	a.exec(`INSERT INTO cli_switching(user_id,wait_for_limit) VALUES(?,1)`, p.User)
	return a, w, path(a.ws, fmt.Sprintf("/%d", a.c.ID))
}

func TestLimitWaitOnlyOnce(t *testing.T) {
	a, w, _ := limitEnv(t)
	for range 2 {
		if err := a.svc.WaitForLimit(t.Context(), w); err != nil {
			t.Fatal(err)
		}
	}
	a.clock.advance(59 * time.Minute)
	a.sch.RunDue(t.Context())
	if a.rows() != 0 {
		t.Fatal("unknown reset fired early")
	}
	var duplicate schedule.Job
	a.svc.SetAccountSelector(waitingPlanner{plan: func(w *LimitWait, _ time.Time) LimitPlan {
		var err error
		duplicate, err = a.sch.Find(t.Context(), a.db, w.User, KindLimitWait, limitKey(w.Conversation))
		if err != nil {
			t.Fatal(err)
		}
		return LimitPlan{Model: w.Model, Account: w.Source}
	}})
	a.clock.advance(2 * time.Minute)
	a.sch.RunDue(t.Context())
	if err := a.svc.wakeLimit(t.Context(), duplicate); err != nil {
		t.Fatal(err)
	}
	if a.rows() != 1 || a.jobsOf(KindLimitWait) != 0 {
		t.Fatalf("attempts %d, jobs %d", a.rows(), a.jobsOf(KindLimitWait))
	}
}

func TestOnlyAMessageThatWasTakenEndsTheWait(t *testing.T) {
	type try func(*attemptEnv, LimitWait, string)
	arm := func(a *attemptEnv, w LimitWait) {
		a.t.Helper()
		if err := a.svc.WaitForLimit(a.t.Context(), w); err != nil || a.jobsOf(KindLimitWait) != 1 {
			a.t.Fatalf("%d waits, %v", a.jobsOf(KindLimitWait), err)
		}
	}
	send := func(a *attemptEnv, base string, status int) {
		a.t.Helper()
		a.owner.expect(status, http.MethodPost, base+"/messages", map[string]any{"content": "go", "request_id": "one"})
	}
	for name, tc := range map[string]struct {
		act  try
		left int
	}{
		"a new message": {func(a *attemptEnv, w LimitWait, base string) {
			arm(a, w)
			send(a, base, http.StatusAccepted)
		}, 0},
		"a replayed message": {func(a *attemptEnv, w LimitWait, base string) {
			send(a, base, http.StatusAccepted)
			arm(a, w)
			send(a, base, http.StatusAccepted)
		}, 1},
		"a refused message": {func(a *attemptEnv, w LimitWait, base string) {
			arm(a, w)
			a.rt.submitErr = &agentrt.StatusError{Code: http.StatusConflict, Reason: "busy"}
			send(a, base, http.StatusConflict)
		}, 1},
		"a message whose own turn waits": {func(a *attemptEnv, w LimitWait, base string) {
			arm(a, w)
			next := w
			next.Turn = "second"
			a.rt.onSubmit = func() { arm(a, next) }
			send(a, base, http.StatusAccepted)
		}, 1},
		"a continue": {func(a *attemptEnv, w LimitWait, _ string) {
			arm(a, w)
			if got := a.continueOnBackup(); got.code != http.StatusAccepted {
				a.t.Fatalf("continue answered %d", got.code)
			}
		}, 0},
		"a refused continue": {func(a *attemptEnv, w LimitWait, _ string) {
			arm(a, w)
			a.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Reason: "moved"}
			if got := a.continueOnBackup(); got.code == http.StatusAccepted {
				a.t.Fatal("the continue was taken")
			}
		}, 1},
	} {
		t.Run(name, func(t *testing.T) {
			a, w, base := limitEnv(t)
			tc.act(a, w, base)
			if n := a.jobsOf(KindLimitWait); n != tc.left {
				t.Fatalf("%d waits left, want %d", n, tc.left)
			}
		})
	}
}

func TestLimitWaitCancellationAndLoss(t *testing.T) {
	for _, tc := range []string{"cancel", "message", "racing message", "disabled", "opt out", "archive", "membership", "expired", "disabled during plan", "revoked", "racing delete", "viewer", "viewer without cancel"} {
		t.Run(tc, func(t *testing.T) {
			a, w, base := limitEnv(t)
			ctx := t.Context()
			if err := a.svc.WaitForLimit(ctx, w); err != nil {
				t.Fatal(err)
			}
			before := a.owner.expect(http.StatusOK, http.MethodGet, base+"/limit-wait", nil)
			if decode[map[string]string](t, before)["at"] == "" {
				t.Fatal("missing due time")
			}
			send := func() {
				a.owner.expect(http.StatusAccepted, http.MethodPost, base+"/messages", map[string]any{"content": "new direction"})
			}
			switch tc {
			case "cancel":
				other := a.invite(a.owner, a.ws, "other@example.com")
				other.expect(http.StatusNotFound, http.MethodDelete, base+"/limit-wait", nil)
				if a.jobsOf(KindLimitWait) != 1 {
					t.Fatal("other user cancelled the wait")
				}
				a.owner.expect(http.StatusNoContent, http.MethodDelete, base+"/limit-wait", nil)
				if err := a.svc.WaitForLimit(ctx, w); err != nil {
					t.Fatal(err)
				}
			case "message":
				send()
			case "viewer", "viewer without cancel":
				if tc == "viewer without cancel" {
					a.exec(`DROP TRIGGER share_cancels_limit_wait`)
				}
				viewer := a.invite(a.owner, a.ws, "viewer@example.com")
				a.owner.expect(http.StatusOK, http.MethodPut, path(a.ws, fmt.Sprintf("/%d/members/%d", a.c.ID, viewer.id)), map[string]any{"role": "viewer"})
				if tc == "viewer" && a.jobsOf(KindLimitWait) != 0 {
					t.Fatal("sharing left the wait armed")
				}
			case "disabled":
				a.exec(disableOwnerSQL, w.User)
			case "opt out":
				a.exec(`UPDATE cli_switching SET wait_for_limit=0`)
			case "archive":
				a.exec(`UPDATE conversations SET archived_at='2026-01-01T00:00:00.000Z'`)
			case "membership":
				a.exec(`DELETE FROM memberships WHERE user_id=?`, w.User)
			case "expired":
				a.clock.advance(25 * time.Hour)
			default:
				a.svc.SetAccountSelector(waitingPlanner{plan: func(w *LimitWait, _ time.Time) LimitPlan {
					switch tc {
					case "racing message":
						send()
					case "racing delete":
						a.owner.expect(http.StatusNoContent, http.MethodDelete, base+"/limit-wait", nil)
					case "revoked":
						return LimitPlan{}
					case "disabled during plan":
						a.exec(disableOwnerSQL, w.User)
					}
					return LimitPlan{Model: w.Model, Account: w.Source}
				}})
			}
			a.clock.advance(2 * time.Hour)
			a.sch.RunDue(ctx)
			if a.rows() != 0 {
				t.Fatalf("unexpected attempt %v", a.states())
			}
			if tc == "expired" || tc == "revoked" {
				if n := a.countRows(`SELECT count(*) FROM notifications WHERE kind='limit_wait_ended' AND user_id=?`, w.User); n != 1 {
					t.Fatal("missing notification")
				}
			}
		})
	}
}

func TestLimitWaitFiveChecksThenOneNotice(t *testing.T) {
	a, w, _ := limitEnv(t)
	a.svc.SetAccountSelector(waitingPlanner{plan: func(_ *LimitWait, now time.Time) LimitPlan { return LimitPlan{At: now.Add(time.Minute)} }})
	if err := a.svc.WaitForLimit(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	for i := 1; i <= 5; i++ {
		j, err := a.sch.Find(t.Context(), a.db, w.User, KindLimitWait, limitKey(w.Conversation))
		if err != nil || j.State != schedule.StatePending {
			t.Fatalf("wait %d: %v %+v", i, err, j)
		}
		a.clock.advance(2 * time.Minute)
		a.sch.RunDue(t.Context())
	}
	if a.rows() != 0 || a.countRows(`SELECT count(*) FROM scheduled_jobs WHERE state='pending'`) != 0 || a.countRows(`SELECT count(*) FROM notifications WHERE kind='limit_wait_ended' AND user_id=?`, w.User) != 1 {
		t.Fatal("the cap did not stop the wait with one owner notification")
	}
}

func TestLimitWaitRetriesWhileTheFailedReplyIsStillBeingCommitted(t *testing.T) {
	a, w, _ := limitEnv(t)
	ctx := t.Context()
	a.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Message: "the conversation is busy", Reason: "busy"}
	if err := a.svc.WaitForLimit(ctx, w); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(2 * time.Hour)
	a.sch.RunDue(ctx)
	if a.jobsOf(KindLimitWait) != 1 || a.states()[0] != attemptRefused {
		t.Fatalf("a busy runtime consumed the wait: jobs %d, attempts %v", a.jobsOf(KindLimitWait), a.states())
	}
	a.rt.continueErr = nil
	a.clock.advance(time.Minute)
	a.sch.RunDue(ctx)
	if a.jobsOf(KindLimitWait) != 0 || a.rows() != 2 {
		t.Fatalf("the retry did not resume the reply: jobs %d, attempts %v", a.jobsOf(KindLimitWait), a.states())
	}
}

func TestLimitWaitStopsRetryingABusyRuntimeWithOneNotice(t *testing.T) {
	a, w, _ := limitEnv(t)
	ctx := t.Context()
	a.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Message: "the conversation is busy", Reason: "busy"}
	if err := a.svc.WaitForLimit(ctx, w); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(2 * time.Hour)
	for range 2 * MaxLimitWaits {
		a.sch.RunDue(ctx)
		a.clock.advance(time.Minute)
	}
	if a.countRows(`SELECT count(*) FROM scheduled_jobs WHERE kind='conversation.limit' AND state IN ('pending','running')`) != 0 || a.countRows(`SELECT count(*) FROM notifications WHERE kind='limit_wait_ended' AND user_id=?`, w.User) != 1 {
		t.Fatalf("a runtime that stays busy did not end with one notice: jobs %d, attempts %v", a.jobsOf(KindLimitWait), a.states())
	}
	if n := a.countRows(`SELECT count(*) FROM continue_attempts WHERE state<>'refused'`); n != 0 {
		t.Fatalf("%d attempts were admitted", n)
	}
}

func TestLimitWaitDropsWhenTheReplyMovedOn(t *testing.T) {
	a, w, _ := limitEnv(t)
	ctx := t.Context()
	a.rt.continueErr = &agentrt.StatusError{Code: http.StatusConflict, Message: "the limited turn changed", Reason: "moved"}
	if err := a.svc.WaitForLimit(ctx, w); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(2 * time.Hour)
	a.sch.RunDue(ctx)
	if a.jobsOf(KindLimitWait) != 0 || a.countRows(`SELECT count(*) FROM notifications WHERE kind='limit_wait_ended'`) != 0 {
		t.Fatal("a reply that moved on kept its wait")
	}
}
