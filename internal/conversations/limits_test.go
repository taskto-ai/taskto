package conversations

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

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

func TestLimitWaitCancellationAndLoss(t *testing.T) {
	for _, tc := range []string{"cancel", "message", "racing message", "disabled", "opt out", "archive", "membership", "expired", "disabled during plan", "revoked"} {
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
