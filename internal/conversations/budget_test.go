package conversations

import (
	"context"
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/providers"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

func (e *env) exec(query string, args ...any) {
	e.t.Helper()
	if _, err := e.db.Exec(query, args...); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) fundedProvider(ws int64) string {
	e.t.Helper()
	e.exec(`INSERT INTO provider_accounts(workspace_id,name,display_name,kind,base_url,api_key,models) VALUES(?,'main','Main','openai-compatible','https://models.example.com/v1',x'0102030405060708','[]')`, ws)
	return fmt.Sprintf("ws%d-main", ws)
}

func (e *env) priced(ws, admin int64, provider string) *usageprices.Service {
	e.t.Helper()
	one := "1"
	prices := usageprices.New(e.db)
	if _, err := prices.Replace(context.Background(), ws, admin, usageprices.Change{
		Currency: "USD", Prices: []usageprices.Price{{Engine: provider, Model: "m1", Input: &one, Output: &one}},
	}); err != nil {
		e.t.Fatal(err)
	}
	return prices
}

func (e *env) spendCap(ws, admin, user int64, provider, amount string, spent int64, funding usage.Funding) {
	e.t.Helper()
	prices := e.priced(ws, admin, provider)
	if err := usage.Record(context.Background(), e.db, usage.Entry{
		User: user, Workspace: ws, Source: usage.SourceAgent, Engine: provider, Model: "m1", Funding: funding, Input: spent, Turns: 1, At: time.Now(),
	}); err != nil {
		e.t.Fatal(err)
	}
	b := budgets.New(e.db, prices)
	if err := b.SetCap(context.Background(), ws, admin, &user, amount); err != nil {
		e.t.Fatal(err)
	}
	e.svc.SetBudgets(b)
}

func (e *env) useModel(agent int64, ref agentrt.ModelRef) {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	e.rt.models[agent] = ref
}

func (e *env) submitted() int {
	e.rt.mu.Lock()
	defer e.rt.mu.Unlock()
	n := 0
	for _, in := range e.rt.inputs {
		n += len(in)
	}
	return n
}

func providersChoice(provider string) providers.Choice {
	return providers.Choice{Provider: provider, Name: "Main", Scope: providers.ScopeWorkspace, Models: []providers.ModelChoice{{ID: "m1", Name: "M1"}}}
}

func wantBudgetExceeded(t *testing.T, body map[string]any) {
	t.Helper()
	params, _ := body["params"].(map[string]any)
	if body["code"] != string(apierr.CodeBudgetExceeded) || params["cap"] != "1" || params["currency"] != "USD" || params["resets"] == "" {
		t.Fatalf("body = %v, want %s with the cap, the currency and the reset day", body, apierr.CodeBudgetExceeded)
	}
}

func TestASendOverTheCapIsRefusedWithTheCodeAndNothingReachesTheAgent(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: provider, ModelID: "m1"})
	send := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	before := e.submitted()

	wantBudgetExceeded(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, send, map[string]any{"content": "hello"})))
	if e.submitted() != before {
		t.Fatal("a message was sent over the cap")
	}
	if n := e.countRows(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations held by a refused send", n)
	}

	e.exec(`DELETE FROM usage_budgets`)
	b := budgets.New(e.db, usageprices.New(e.db))
	if err := b.SetCap(context.Background(), ws, owner.id, &owner.id, "100"); err != nil {
		t.Fatal(err)
	}
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "hello"})
	for i := 0; i < 200 && e.countRows(`SELECT count(*) FROM usage_budget_reservations`) != 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := e.countRows(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations still held after the turn settled", n)
	}
}

func TestASendOnAPersonalProviderIsNeverRefusedByTheCap(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	provider := fmt.Sprintf("u%d-gateway", owner.id)
	e.spendCap(ws, owner.id, owner.id, provider, "1", 5_000_000, usage.FundingPersonalProvider)
	e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: provider, ModelID: "m1"})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
}

func TestASendOnAnUnpricedModelIsNeverRefusedByTheCap(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "1", 5_000_000, usage.FundingWorkspaceKey)
	e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: provider, ModelID: "unpriced"})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
}

func TestAnotherWorkspacesSpendNeverRefusesASend(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.workspace(owner)
	provider := e.fundedProvider(other)
	e.spendCap(other, owner.id, owner.id, provider, "1", 5_000_000, usage.FundingWorkspaceKey)
	c := owner.create(ws, nil)
	own := e.fundedProvider(ws)
	e.priced(ws, owner.id, own)
	e.useModel(c.agentIDForTest(t, e), agentrt.ModelRef{Provider: own, ModelID: "m1"})
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hello"})
}

func TestAStartOverTheCapIsRefusedForRoutinesAndApps(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	model := agentrt.ModelRef{Provider: provider, ModelID: "m1"}
	submitted := e.submitted()

	for _, kind := range []string{"routine", "app"} {
		_, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: kind, Key: kind + ":1"}, Title: "T", Prompt: "go", Model: model})
		if _, ok := budgets.AsExceeded(err); !ok {
			t.Fatalf("%s: %v, want a refusal for the cap", kind, err)
		}
	}
	if e.submitted() != submitted {
		t.Fatal("a refused start submitted a prompt")
	}
	if n := e.countRows(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations held by refused starts", n)
	}
}

func TestAContinueOverTheCapIsRefusedAndMakesNoAttempt(t *testing.T) {
	a := newAttemptEnv(t)
	provider := a.fundedProvider(a.ws)
	a.spendCap(a.ws, a.owner.id, a.owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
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

func TestALimitWaitOverTheCapIsDroppedAndNeverResumes(t *testing.T) {
	r := newRoutineWait(t)
	r.spendCap(r.ws, r.owner.id, r.owner.id, r.provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	r.arm()
	r.wake()
	if got := r.continues(); got != 0 {
		t.Fatalf("a wait resumed %d times over the cap", got)
	}
	if n := r.countRows(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations held", n)
	}
}

func TestAChildOverTheCapFailsAndNothingIsSubmitted(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	provider := f.fundedProvider(f.p.Workspace)
	f.spendCap(f.p.Workspace, f.owner.id, f.owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	f.runnable = append(f.runnable, providersChoice(provider))
	req := f.request("over")
	req.Model = agentrt.ModelRef{Provider: provider, ModelID: "m1"}
	id, err := f.svc.QueueChild(f.t.Context(), f.p, req)
	if err != nil {
		t.Fatal(err)
	}
	f.tick()
	f.expect(id, "failed")
}
