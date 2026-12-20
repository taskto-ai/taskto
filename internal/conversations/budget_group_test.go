package conversations

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/usage"
)

func (e *env) groupCapOnly(ws, admin, user int64, provider, amount string, spent int64, funding usage.Funding) {
	e.t.Helper()
	prices := e.priced(ws, admin, provider)
	if err := usage.Record(context.Background(), e.db, usage.Entry{
		User: user, Workspace: ws, Source: usage.SourceAgent, Engine: provider, Model: "m1", Funding: funding, Input: spent, Turns: 1, At: time.Now(),
	}); err != nil {
		e.t.Fatal(err)
	}
	var group int64
	if err := e.db.QueryRow(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, 'Sales') RETURNING id`, ws).Scan(&group); err != nil {
		e.t.Fatal(err)
	}
	e.exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, group, user)
	b := budgets.New(e.db, prices)
	if err := b.SetGroupCap(context.Background(), ws, admin, group, amount); err != nil {
		e.t.Fatal(err)
	}
	e.svc.SetBudgets(b)
}

func TestASendAndAStartOfAPersonCappedOnlyByAGroupAreRefusedThroughTheSameGate(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	provider := e.fundedProvider(ws)
	e.groupCapOnly(ws, owner.id, owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: provider, ModelID: "m1"})
	before := e.submitted()

	wantBudgetExceeded(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})))
	_, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "routine", Key: "routine:1"}, Title: "T", Prompt: "go", Model: agentrt.ModelRef{Provider: provider, ModelID: "m1"}})
	if _, ok := budgets.AsExceeded(err); !ok {
		t.Fatalf("start: %v, want a refusal for the group cap", err)
	}
	if e.submitted() != before {
		t.Fatal("something reached the agent over the group cap")
	}
	if n := e.countRows(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations held by refused turns", n)
	}
}

func TestAContinueOfAPersonCappedOnlyByAGroupIsRefusedAndMakesNoAttempt(t *testing.T) {
	a := newAttemptEnv(t)
	provider := a.fundedProvider(a.ws)
	a.groupCapOnly(a.ws, a.owner.id, a.owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	a.runnable = append(a.runnable, providersChoice(provider))
	rec := a.owner.do(http.MethodPost, path(a.ws, fmt.Sprintf("/%d/continue", a.c.ID)), a.continueBody(provider, "m1", 1))
	if rec.Code != http.StatusForbidden {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	wantBudgetExceeded(t, decode[map[string]any](t, rec))
	if a.rt.continueCalls != 0 || len(a.states()) != 0 {
		t.Fatalf("a refused continue reached the runtime (%d) or recorded attempts %v", a.rt.continueCalls, a.states())
	}
}
