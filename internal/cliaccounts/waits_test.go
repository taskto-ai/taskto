//go:build unix

package cliaccounts

import (
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

func TestWaitRechecksQueueUsageAndExplicitChoice(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	ctx := t.Context()
	now := time.Now()
	soon, later := now.Add(2*time.Hour), now.Add(5*time.Hour)
	record := func(cli cliworker.CLI, at time.Time) {
		if err := e.svc.recordLimits(ctx, e.pinOf(e.owner.id, cli), []cliworker.Limit{{Window: "plan", Status: "rejected", ResetsAt: &at}}); err != nil {
			t.Fatal(err)
		}
	}
	record(cliworker.Claude, later)
	record(cliworker.Codex, soon)
	source, ok, err := e.svc.load(ctx, e.owner.id, ref{cli: cliworker.Claude})
	if err != nil || !ok {
		t.Fatal(err)
	}
	p, err := conversations.PrincipalOf(ctx, e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	w := conversations.LimitWait{Principal: p, Source: source.selection(), Model: agentrt.ModelRef{Provider: "cli-claude", ModelID: "opus"}}
	plan := func(at time.Time) conversations.LimitPlan {
		v, err := e.svc.PlanLimit(ctx, &w, at)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := plan(now); !got.At.Equal(soon) {
		t.Fatalf("earliest reset %+v", got)
	}
	if got := plan(soon); got.Model.Provider != "cli-codex" || got.Model.ModelID != "default" || got.Account == "" {
		t.Fatalf("queue did not return %+v", got)
	}
	record(cliworker.Codex, later)
	if got := plan(soon); !got.At.Equal(later) {
		t.Fatalf("new usage ignored %+v", got)
	}
	record(cliworker.Codex, soon)
	w.Model.Account = w.Source
	if got := plan(soon); !got.At.Equal(later) {
		t.Fatalf("explicit choice switched %+v", got)
	}
	if got := plan(later); got.Account != w.Source || got.Model != w.Model {
		t.Fatalf("explicit choice lost %+v", got)
	}
	expect(t, e.owner.do(http.MethodDelete, base+"/claude", nil), http.StatusNoContent)
	e.owner.connect(cliworker.Claude)
	if got := plan(later); got.Account != "" {
		t.Fatalf("revoked account was replaced %+v", got)
	}
}

func TestWaitUsesOnlyRelevantWindowsAndOriginalObservation(t *testing.T) {
	now := time.Now().UTC()
	reset := now.Add(5 * time.Hour)
	recent := now.Add(-45 * time.Minute)
	c := choice{shared: &sharedRow{SharedAccount: SharedAccount{CLI: cliworker.Claude, Limits: []cliworker.Limit{
		{Window: "seven_day_opus", Status: "rejected", ResetsAt: &reset},
		{Window: "plan", Status: "rejected", ObservedAt: recent.Format(time.RFC3339Nano)},
	}}}}
	if _, at := c.waitReset(cliworker.Claude, "opus", now); !at.Equal(reset) {
		t.Fatal(at)
	}
	if _, at := c.waitReset(cliworker.Claude, "sonnet", now); !at.Equal(recent.Add(time.Hour)) {
		t.Fatal(at)
	}
	if limited, _ := c.waitReset(cliworker.Claude, "sonnet", now.Add(16*time.Minute)); limited {
		t.Fatal("renewed old limit")
	}
}

func TestLimitWaitDoesNotFollowANewLoginInTheSameSlot(t *testing.T) {
	e, conv, _ := switchEnv(t, false)
	ctx := t.Context()
	r, ok, err := e.svc.load(ctx, e.owner.id, ref{cli: cliworker.Claude})
	if !ok || err != nil {
		t.Fatal(err)
	}
	p, err := conversations.PrincipalOf(ctx, e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	w := conversations.LimitWait{Principal: p, Source: (choice{row: r}).waitKey(), Model: agentrt.ModelRef{Provider: "cli-claude", ModelID: "default", Account: r.selection()}}
	if err := e.svc.recordLimits(ctx, r.pin(), []cliworker.Limit{{Window: "plan", Status: "rejected"}}); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setConnected(ctx, p.User, r.ref, r.authMethod); err != nil {
		t.Fatal(err)
	}
	plan, err := e.svc.PlanLimit(ctx, &w, time.Now().Add(2*time.Hour))
	if err != nil || plan.Account != "" {
		t.Fatalf("new login received the old wait %+v %v", plan, err)
	}
}
