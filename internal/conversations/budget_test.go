package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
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
	if n := e.countRows(`SELECT count(*) FROM conversations`); n != 0 {
		t.Fatalf("%d conversations left by refused starts", n)
	}
}

func (e *env) raiseCap(ws, user int64) {
	e.t.Helper()
	if err := budgets.New(e.db, usageprices.New(e.db)).SetCap(context.Background(), ws, user, &user, "100"); err != nil {
		e.t.Fatal(err)
	}
}

func TestAStartRefusedByTheCapCleansUpAndItsKeyStartsLater(t *testing.T) {
	for name, chosen := range map[string]bool{"a chosen model": true, "the runtime's default model": false} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, false)
			owner, ws := e.setup()
			provider := e.fundedProvider(ws)
			e.spendCap(ws, owner.id, owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
			model := agentrt.ModelRef{Provider: provider, ModelID: "m1"}
			rt := &trashRuntime{fakeRuntime: e.rt}
			e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
			st := Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "routine", Key: "routine-run:1"}, Title: "T", Prompt: "go"}
			if chosen {
				st.Model = model
			} else {
				e.svc.agent = func(context.Context) (Runtime, error) { return &defaultsTo{rt, model}, nil }
			}
			for range 3 {
				if _, err := e.svc.Start(t.Context(), st); !isBudgetExceeded(err) {
					t.Fatalf("Start = %v, want a refusal for the cap", err)
				}
			}
			if n := e.countRows(`SELECT count(*) FROM conversations`); n != 0 {
				t.Fatalf("%d conversations left by refused starts", n)
			}
			if len(rt.purged) != 3 || !slices.Equal(rt.purged, rt.retired) {
				t.Fatalf("retired %v, purged %v, want each refused start's own", rt.retired, rt.purged)
			}
			e.raiseCap(ws, owner.id)
			started, err := e.svc.Start(t.Context(), st)
			if err != nil || started.Submission == 0 {
				t.Fatalf("a later start of the key = %+v, %v", started, err)
			}
			e.svc.background.Wait()
			if n := e.countRows(`SELECT count(*) FROM conversations WHERE has_messages = 1`); n != 1 || e.submitted() != 1 {
				t.Fatalf("%d conversations and %d prompts, want one of each", n, e.submitted())
			}
			if n := e.reservations(); n != 0 {
				t.Fatalf("%d reservations after the turn settled", n)
			}
		})
	}
}

type defaultsTo struct {
	*trashRuntime
	model agentrt.ModelRef
}

func (rt *defaultsTo) CreateConversationKeyed(ctx context.Context, _ agentrt.ModelRef, key string) (int64, error) {
	return rt.trashRuntime.CreateConversationKeyed(ctx, rt.model, key)
}

func TestAStartRefusedByTheCapLeavesAnExistingConversationAlone(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "100", 1_000_000, usage.FundingWorkspaceKey)
	rt := &trashRuntime{fakeRuntime: e.rt}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	interrupted := errors.New("interrupted")
	guards := 0
	st := Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "app:1"}, Title: "T", Prompt: "go", Model: agentrt.ModelRef{Provider: provider, ModelID: "m1"},
		Guard: func(context.Context, *sql.Tx) error {
			if guards++; guards == 2 {
				return interrupted
			}
			return nil
		}}
	if _, err := e.svc.Start(t.Context(), st); !errors.Is(err, interrupted) {
		t.Fatalf("Start = %v, want it interrupted after its conversation was made", err)
	}
	if n := e.reservations(); n != 0 {
		t.Fatalf("%d reservations held by a start that ended before its submission", n)
	}
	e.exec(`UPDATE usage_budgets SET cap_micro = 1000000`)
	if _, err := e.svc.Start(t.Context(), st); !isBudgetExceeded(err) {
		t.Fatalf("Start = %v, want a refusal for the cap", err)
	}
	if n := e.countRows(`SELECT count(*) FROM conversations WHERE origin = 'app:1' AND has_messages = 0`); n != 1 || len(rt.retired) != 0 {
		t.Fatalf("%d untouched conversations, retired %v, want the existing one left alone", n, rt.retired)
	}
}

type switchesModel struct {
	*fakeRuntime
	to    agentrt.ModelRef
	reads int
}

func (rt *switchesModel) Model(ctx context.Context, conversation int64) (agentrt.ModelState, error) {
	state, err := rt.fakeRuntime.Model(ctx, conversation)
	if rt.reads++; rt.reads > 1 {
		state.ModelRef = rt.to
	}
	return state, err
}

func TestAStartWhoseModelChangedHoldsNoReservationForTheFirstModel(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "100", 1_000_000, usage.FundingWorkspaceKey)
	rt := &switchesModel{fakeRuntime: e.rt, to: agentrt.ModelRef{Provider: provider, ModelID: "unpriced"}}
	e.svc.agent = func(context.Context) (Runtime, error) { return rt, nil }
	e.rt.waitErr = errors.New("connection reset")
	if _, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "app:1"}, Title: "T", Prompt: "go", Model: agentrt.ModelRef{Provider: provider, ModelID: "m1"}}); err != nil {
		t.Fatal(err)
	}
	e.svc.background.Wait()
	if n := e.reservations(); n != 0 {
		t.Fatalf("%d reservations held, want none for a model the turn doesn't run on", n)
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

func TestARoutineLimitWaitOverTheCapEndsVisiblyWithTheBudgetCodeAndNeverResumes(t *testing.T) {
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
	if n := r.jobsOf(KindLimitWait); n != 0 {
		t.Fatalf("%d limit waits still scheduled", n)
	}
	var code string
	if err := r.db.QueryRow(`SELECT error_code FROM routine_runs WHERE id = ?`, r.run).Scan(&code); err != nil || code != string(apierr.CodeRoutineBudgetHit) {
		t.Fatalf("the run's code = %q, %v, want %s for the routines' watch to end it with", code, err, apierr.CodeRoutineBudgetHit)
	}
}

func TestAConversationLimitWaitOverTheCapNotifiesTheOwnerAndNeverResumes(t *testing.T) {
	a, w, _ := limitEnv(t)
	provider := a.fundedProvider(a.ws)
	model := agentrt.ModelRef{Provider: provider, ModelID: "m1"}
	a.useModel(a.agent, model)
	w.Model = model
	a.spendCap(a.ws, a.owner.id, a.owner.id, provider, "1", 1_000_000, usage.FundingWorkspaceKey)
	if err := a.svc.WaitForLimit(t.Context(), w); err != nil {
		t.Fatal(err)
	}
	a.clock.advance(2 * time.Hour)
	a.sch.RunDue(t.Context())
	if got := a.rt.continueCalls; got != 0 {
		t.Fatalf("a wait resumed %d times over the cap", got)
	}
	if n := a.countRows(`SELECT count(*) FROM notifications WHERE kind = 'limit_wait_ended' AND user_id = ?`, w.User); n != 1 {
		t.Fatalf("%d notifications for the ended wait, want 1", n)
	}
	if n := a.countRows(`SELECT count(*) FROM scheduled_jobs WHERE state = 'pending'`); n != 0 {
		t.Fatalf("%d jobs still pending", n)
	}
	if n := a.countRows(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations held", n)
	}
}

func (e *env) fundedSend(owner *client, ws int64) (conversation int64) {
	e.t.Helper()
	c := owner.create(ws, nil)
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "100", 1_000_000, usage.FundingWorkspaceKey)
	e.useModel(c.agentIDForTest(e.t, e), agentrt.ModelRef{Provider: provider, ModelID: "m1"})
	return c.ID
}

func (e *env) reservations() int {
	e.t.Helper()
	return e.countRows(`SELECT count(*) FROM usage_budget_reservations`)
}

func TestASendWhoseTurnCannotBeAwaitedKeepsItsReservationToExpire(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	id := e.fundedSend(owner, ws)
	e.rt.mu.Lock()
	e.rt.waitErr = errors.New("connection reset")
	e.rt.mu.Unlock()
	owner.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", id)), map[string]any{"content": "hello"})
	e.svc.background.Wait()
	if got := e.reservations(); got != 1 {
		t.Fatalf("%d reservations after a wait that failed, want the turn's still held", got)
	}
}

func TestASendWhoseOutcomeIsUnknownKeepsItsReservationAndADefiniteRefusalReleasesIt(t *testing.T) {
	e := newEnv(t, false)
	e.admissionEndsAfterTheRuntimeReturns()
	owner, ws := e.setup()
	id := e.fundedSend(owner, ws)
	send := path(ws, fmt.Sprintf("/%d/messages", id))
	e.rt.mu.Lock()
	e.rt.submitErr = &agentrt.StatusError{Code: http.StatusConflict, Message: "refused", Reason: "busy"}
	e.rt.mu.Unlock()
	owner.do(http.MethodPost, send, map[string]any{"content": "hello"})
	if got := e.reservations(); got != 0 {
		t.Fatalf("%d reservations after a refused send, want none", got)
	}
	e.rt.mu.Lock()
	e.rt.submitErr = errors.New("connection reset")
	e.rt.mu.Unlock()
	owner.do(http.MethodPost, send, map[string]any{"content": "hello"})
	if got := e.reservations(); got != 1 {
		t.Fatalf("%d reservations after a send whose outcome is unknown, want the turn's still held", got)
	}
}

func TestAContinueWhoseTurnCannotBeAwaitedKeepsItsReservationAndASettledOneReleasesIt(t *testing.T) {
	a := newAttemptEnv(t)
	provider := a.fundedProvider(a.ws)
	a.spendCap(a.ws, a.owner.id, a.owner.id, provider, "100", 1_000_000, usage.FundingWorkspaceKey)
	a.runnable = append(a.runnable, providersChoice(provider))
	proceed := func() {
		t.Helper()
		rec := a.owner.do(http.MethodPost, path(a.ws, fmt.Sprintf("/%d/continue", a.c.ID)), a.continueBody(provider, "m1", 1))
		if rec.Code != http.StatusAccepted {
			t.Fatalf("status %d: %s", rec.Code, rec.Body)
		}
		a.svc.background.Wait()
	}
	proceed()
	if got := a.reservations(); got != 0 {
		t.Fatalf("%d reservations after a settled continue, want none", got)
	}
	a.rt.mu.Lock()
	a.rt.waitErr = errors.New("connection reset")
	a.rt.mu.Unlock()
	a.exec(`DELETE FROM continue_attempts`)
	proceed()
	if got := a.reservations(); got != 1 {
		t.Fatalf("%d reservations after a wait that failed, want the turn's still held", got)
	}
}

func TestAStartWhoseSubmissionCannotBeRecordedKeepsTheReservationOfTheTurnThatRuns(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	provider := e.fundedProvider(ws)
	e.spendCap(ws, owner.id, owner.id, provider, "100", 1_000_000, usage.FundingWorkspaceKey)
	e.exec(`CREATE TRIGGER refuse_submission BEFORE UPDATE OF origin_submission ON conversations BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	_, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "app:1"}, Title: "T", Prompt: "go", Model: agentrt.ModelRef{Provider: provider, ModelID: "m1"}})
	if err == nil {
		t.Fatal("the start succeeded, want the failing record to surface")
	}
	if e.submitted() != 1 {
		t.Fatalf("%d prompts submitted, want the turn to have run", e.submitted())
	}
	if got := e.reservations(); got != 1 {
		t.Fatalf("%d reservations, want the running turn's still held", got)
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

func TestAContinueAdmittedOnAnotherModelReservesForTheModelItRuns(t *testing.T) {
	a := newAttemptEnv(t)
	requested := a.fundedProvider(a.ws)
	a.exec(`INSERT INTO provider_accounts(workspace_id,name,display_name,kind,base_url,api_key,models) VALUES(?,'alt','Alt','openai-compatible','https://models.example.com/v1',x'0102030405060708','[]')`, a.ws)
	admitted := fmt.Sprintf("ws%d-alt", a.ws)
	one, five := "1", "5"
	prices := usageprices.New(a.db)
	if _, err := prices.Replace(context.Background(), a.ws, a.owner.id, usageprices.Change{Currency: "USD", Prices: []usageprices.Price{
		{Engine: requested, Model: "m1", Input: &one, Output: &one},
		{Engine: admitted, Model: "m1", Input: &five, Output: &five},
	}}); err != nil {
		t.Fatal(err)
	}
	gate := budgets.New(a.db, prices)
	if err := gate.SetCap(context.Background(), a.ws, a.owner.id, &a.owner.id, "100"); err != nil {
		t.Fatal(err)
	}
	a.svc.SetBudgets(gate)
	boundOf := func(provider string) int64 {
		t.Helper()
		held, err := gate.Reserve(context.Background(), budgets.Turn{Workspace: a.ws, User: a.owner.id, Engine: provider, Model: "m1", Funding: usage.FundingWorkspaceKey})
		if err != nil || held == nil {
			t.Fatal(held, err)
		}
		defer held.Release(context.Background())
		return int64(a.countRows(`SELECT amount FROM usage_budget_reservations`))
	}
	wantRequested, wantAdmitted := boundOf(requested), boundOf(admitted)
	if wantRequested == wantAdmitted {
		t.Fatal("the two models have the same bound")
	}
	a.runnable = append(a.runnable, providersChoice(requested))
	a.rt.mu.Lock()
	a.rt.waitErr = errors.New("connection reset")
	a.rt.admitsOn = &agentrt.ModelRef{Provider: admitted, ModelID: "m1"}
	a.rt.mu.Unlock()
	rec := a.owner.do(http.MethodPost, path(a.ws, fmt.Sprintf("/%d/continue", a.c.ID)), a.continueBody(requested, "m1", 1))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	a.svc.background.Wait()
	if got := int64(a.countRows(`SELECT amount FROM usage_budget_reservations`)); a.reservations() != 1 || got != wantAdmitted {
		t.Fatalf("held %d in %d reservations, want one of %d for the admitted model, not %d for the requested one", got, a.reservations(), wantAdmitted, wantRequested)
	}
}

func TestAContinueAdmittedOnAnotherModelKeepsTheRunningTurnsBoundWhenTheAdmittedModelIsRefused(t *testing.T) {
	a := newAttemptEnv(t)
	requested := a.fundedProvider(a.ws)
	a.exec(`INSERT INTO provider_accounts(workspace_id,name,display_name,kind,base_url,api_key,models) VALUES(?,'alt','Alt','openai-compatible','https://models.example.com/v1',x'0102030405060708','[]')`, a.ws)
	admitted := fmt.Sprintf("ws%d-alt", a.ws)
	one, five := "1", "5"
	prices := usageprices.New(a.db)
	if _, err := prices.Replace(context.Background(), a.ws, a.owner.id, usageprices.Change{Currency: "USD", Prices: []usageprices.Price{
		{Engine: requested, Model: "m1", Input: &one, Output: &one},
		{Engine: admitted, Model: "m1", Input: &five, Output: &five},
	}}); err != nil {
		t.Fatal(err)
	}
	if err := usage.Record(context.Background(), a.db, usage.Entry{
		User: a.owner.id, Workspace: a.ws, Source: usage.SourceAgent, Engine: requested, Model: "m1", Funding: usage.FundingWorkspaceKey, Input: 900_000, Turns: 1, At: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	gate := budgets.New(a.db, prices)
	if err := gate.SetCap(context.Background(), a.ws, a.owner.id, &a.owner.id, "1"); err != nil {
		t.Fatal(err)
	}
	a.svc.SetBudgets(gate)
	a.runnable = append(a.runnable, providersChoice(requested))
	a.rt.mu.Lock()
	a.rt.waitErr = errors.New("connection reset")
	a.rt.admitsOn = &agentrt.ModelRef{Provider: admitted, ModelID: "m1"}
	a.rt.mu.Unlock()
	rec := a.owner.do(http.MethodPost, path(a.ws, fmt.Sprintf("/%d/continue", a.c.ID)), a.continueBody(requested, "m1", 1))
	if rec.Code != http.StatusAccepted {
		t.Fatalf("status %d: %s", rec.Code, rec.Body)
	}
	a.svc.background.Wait()
	const requestedBound = 232_000 * 1_000_000
	if n, got := a.reservations(), int64(a.countRows(`SELECT amount FROM usage_budget_reservations`)); n != 1 || got != requestedBound {
		t.Fatalf("held %d in %d reservations, want the running turn's one of %d, kept when the admitted model's was refused", got, n, int64(requestedBound))
	}
}

func TestRepeatedSendsWithUnknownOutcomesAreKeptInTheGraceAndHoldOnlyTheNewestFewBoundsAfterIt(t *testing.T) {
	e := newEnv(t, false)
	e.admissionEndsAfterTheRuntimeReturns()
	owner, ws := e.setup()
	id := e.fundedSend(owner, ws)
	send := path(ws, fmt.Sprintf("/%d/messages", id))
	e.rt.mu.Lock()
	e.rt.submitErr = errors.New("connection reset")
	e.rt.mu.Unlock()
	sends := budgets.MaxUnknownOutcomes + 3
	for i := 0; i < sends; i++ {
		owner.do(http.MethodPost, send, map[string]any{"content": fmt.Sprintf("hello %d", i)})
	}
	if got := e.reservations(); got != sends {
		t.Fatalf("%d reservations after %d sends with unknown outcomes inside the grace period, want all of them: each turn may be running", got, sends)
	}
	later := time.Now().Add(budgets.UnknownGrace + time.Minute)
	e.svc.SetBudgets(budgets.New(e.db, usageprices.New(e.db)).WithClock(func() time.Time { return later }))
	owner.do(http.MethodPost, send, map[string]any{"content": "after the grace"})
	if got := e.reservations(); got != budgets.MaxUnknownOutcomes {
		t.Fatalf("%d reservations after the grace period, want %d", got, budgets.MaxUnknownOutcomes)
	}
}

func TestAContinueAdmittedOnAModelThatNeedsNoReservationReleasesTheRequestedModelsBound(t *testing.T) {
	cases := map[string]func(a *attemptEnv) string{
		"an unpriced workspace model": func(a *attemptEnv) string {
			a.exec(`INSERT INTO provider_accounts(workspace_id,name,display_name,kind,base_url,api_key,models) VALUES(?,'alt','Alt','openai-compatible','https://models.example.com/v1',x'0102030405060708','[]')`, a.ws)
			return fmt.Sprintf("ws%d-alt", a.ws)
		},
		"a coding agent's provider": func(a *attemptEnv) string {
			return providers.CLIProviderPrefix + "claude"
		},
	}
	for name, admitOn := range cases {
		t.Run(name, func(t *testing.T) {
			a := newAttemptEnv(t)
			requested := a.fundedProvider(a.ws)
			admitted := admitOn(a)
			one := "1"
			prices := usageprices.New(a.db)
			if _, err := prices.Replace(context.Background(), a.ws, a.owner.id, usageprices.Change{Currency: "USD", Prices: []usageprices.Price{
				{Engine: requested, Model: "m1", Input: &one, Output: &one},
			}}); err != nil {
				t.Fatal(err)
			}
			gate := budgets.New(a.db, prices)
			if err := gate.SetCap(context.Background(), a.ws, a.owner.id, &a.owner.id, "100"); err != nil {
				t.Fatal(err)
			}
			a.svc.SetBudgets(gate)
			a.runnable = append(a.runnable, providersChoice(requested))
			a.rt.mu.Lock()
			a.rt.waitErr = errors.New("connection reset")
			a.rt.admitsOn = &agentrt.ModelRef{Provider: admitted, ModelID: "m1"}
			a.rt.mu.Unlock()
			rec := a.owner.do(http.MethodPost, path(a.ws, fmt.Sprintf("/%d/continue", a.c.ID)), a.continueBody(requested, "m1", 1))
			if rec.Code != http.StatusAccepted {
				t.Fatalf("status %d: %s", rec.Code, rec.Body)
			}
			a.svc.background.Wait()
			if n := a.reservations(); n != 0 {
				t.Fatalf("%d reservations held, want the requested model's bound released as the admitted model needs none", n)
			}
		})
	}
}
