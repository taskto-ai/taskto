//go:build unix

package cliaccounts

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func (e *turnEnv) limitGroup(models ...string) (leave func()) {
	e.t.Helper()
	service := policytest.Recording(e.db)
	group := policytest.Group(e.t, e.db, e.ws, "Team", e.owner.id)
	policytest.GroupModels(e.t, service, e.ws, e.owner.id, group, models...)
	e.svc.SetPolicy(service)
	return func() { policytest.Leave(e.t, e.db, group, e.owner.id) }
}

func TestATurnOnAModelOutsideTheMembersGroupListIsRefusedBeforeTheCLIStarts(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	leave := e.limitGroup("cli-codex/default")

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnDenied(t, code, body, "model_not_allowed")
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
	if got := policytest.Denials(t, e.db, e.owner.id, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("denials = %d, want 1", got)
	}
	leave()
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}

func TestSwitchingNeverMovesATurnToAnAccountOrModelTheMembersGroupDoesNotAllow(t *testing.T) {
	e, conv, models := limitedClaudeEnv(t, true)
	e.owner.connect(cliworker.Codex)
	e.provide(mine(e, "api"), "big")
	e.owner.setSwitching(map[string]any{"queue": []map[string]any{{"account": "claude"}, {"account": "codex"}, modelEntry(mine(e, "api"), "big")}})
	e.limitGroup("cli-claude/default")

	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status == cliworker.StatusOK || d.Continue || len(models.refs) != 0 {
		t.Fatalf("done = %+v, model changes %v", d, models.refs)
	}
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Codex)); len(calls) != 0 {
		t.Fatalf("a denied account ran %d times", len(calls))
	}
}

func TestAModelTheMembersGroupDoesNotAllowIsNotQueueableOrSelectable(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.provide(mine(e, "api"), "big")
	conv := e.conversation(e.owner)
	p, err := conversations.PrincipalOf(context.Background(), e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	leave := e.limitGroup("cli-claude/default")
	if ok, err := e.svc.modelQueueable(context.Background(), e.owner.id, mine(e, "api"), "big"); err != nil || ok {
		t.Fatalf("queueable under the group = %v, %v", ok, err)
	}
	selection := e.owner.accountByID("claude").Selection
	if err := e.svc.AdmitTurn(context.Background(), p, "cli-claude", "default", selection); err != nil {
		t.Fatalf("an allowed model: %v", err)
	}
	if err := e.svc.AdmitTurn(context.Background(), p, "cli-claude", "opus", selection); err == nil {
		t.Fatal("a model outside the group's list was admitted")
	} else if denied, ok := agentpolicy.AsDenied(err); !ok || denied.Reason != agentpolicy.ReasonModel {
		t.Fatalf("err = %v", err)
	}
	leave()
	if ok, err := e.svc.modelQueueable(context.Background(), e.owner.id, mine(e, "api"), "big"); err != nil || !ok {
		t.Fatalf("queueable after leaving the group = %v, %v", ok, err)
	}
}

func TestALimitWaitNeverMovesToAnAccountTheMembersGroupDoesNotAllow(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	ctx := t.Context()
	now := time.Now()
	soon, later := now.Add(2*time.Hour), now.Add(5*time.Hour)
	for cli, at := range map[cliworker.CLI]time.Time{cliworker.Claude: later, cliworker.Codex: soon} {
		if err := e.svc.recordLimits(ctx, e.pinOf(e.owner.id, cli), []cliworker.Limit{{Window: "plan", Status: "rejected", ResetsAt: &at}}); err != nil {
			t.Fatal(err)
		}
	}
	source, ok, err := e.svc.load(ctx, e.owner.id, ref{cli: cliworker.Claude})
	if err != nil || !ok {
		t.Fatal(err)
	}
	p, err := conversations.PrincipalOf(ctx, e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	plan := func() conversations.LimitPlan {
		w := conversations.LimitWait{Principal: p, Source: source.selection(), Model: agentrt.ModelRef{Provider: "cli-claude", ModelID: "opus"}}
		v, err := e.svc.PlanLimit(ctx, &w, soon)
		if err != nil {
			t.Fatal(err)
		}
		return v
	}
	if got := plan(); got.Model.Provider != "cli-codex" {
		t.Fatalf("without a group the wait moved to %+v", got)
	}
	e.limitGroup("cli-claude/opus")
	if got := plan(); got.Model.Provider == "cli-codex" {
		t.Fatalf("the wait moved to an account the group denies: %+v", got)
	}
}
