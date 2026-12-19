//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

func (e *turnEnv) capAt(amount string, spent int64, funding usage.Funding) {
	e.t.Helper()
	one := "1"
	prices := usageprices.New(e.db)
	if _, err := prices.Replace(context.Background(), e.ws, e.owner.id, usageprices.Change{
		Currency: "USD", Prices: []usageprices.Price{{Engine: "claude", Model: "default", Input: &one, Output: &one}},
	}); err != nil {
		e.t.Fatal(err)
	}
	if err := usage.Record(context.Background(), e.db, usage.Entry{
		User: e.owner.id, Workspace: e.ws, Source: usage.SourceCLI, Engine: "claude", Model: "default", Funding: funding, Input: spent, Turns: 1, At: time.Now(),
	}); err != nil {
		e.t.Fatal(err)
	}
	b := budgets.New(e.db, prices)
	if err := b.SetCap(context.Background(), e.ws, e.owner.id, &e.owner.id, amount); err != nil {
		e.t.Fatal(err)
	}
	e.svc.SetBudgets(b)
}

func (e *turnEnv) reservations() int {
	e.t.Helper()
	var n int
	if err := e.db.QueryRow(`SELECT count(*) FROM usage_budget_reservations`).Scan(&n); err != nil {
		e.t.Fatal(err)
	}
	return n
}

func wantTurnOverCap(t *testing.T, code int, body string) {
	t.Helper()
	var got struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusForbidden ||
		got.Code != string(apierr.CodeBudgetExceeded) || got.Params["cap"] != "1" || got.Params["currency"] != "USD" || got.Params["resets"] == "" {
		t.Fatalf("turn = %d %s, want %s with the cap, the currency and the reset day", code, body, apierr.CodeBudgetExceeded)
	}
}

func TestATurnOnAWorkspaceSharedAccountOverTheCapIsRefusedBeforeTheCLIStarts(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	conv := e.conversation(e.owner)
	e.capAt("1", 1_000_000, usage.FundingWorkspaceCLIAccount)

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnOverCap(t, code, body)
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
	if n := e.reservations(); n != 0 {
		t.Fatalf("%d reservations held by a refused turn", n)
	}
}

func TestATurnOnAWorkspaceSharedAccountUnderTheCapRunsAndReleasesItsReservation(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	conv := e.conversation(e.owner)
	e.capAt("100", 1_000_000, usage.FundingWorkspaceCLIAccount)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if n := e.reservations(); n != 0 {
		t.Fatalf("%d reservations held after the turn", n)
	}
}

func TestATurnOnAPersonalLoginIsNeverRefusedByTheCap(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.capAt("1", 50_000_000, usage.FundingPersonalCLILogin)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}

func TestAnotherWorkspacesCapNeverRefusesATurn(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	conv := e.conversation(e.owner)
	other := e.secondWorkspace(e.owner)
	one := "1"
	prices := usageprices.New(e.db)
	if _, err := prices.Replace(context.Background(), other, e.owner.id, usageprices.Change{
		Currency: "USD", Prices: []usageprices.Price{{Engine: "claude", Model: "default", Input: &one, Output: &one}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := usage.Record(context.Background(), e.db, usage.Entry{
		User: e.owner.id, Workspace: other, Source: usage.SourceCLI, Engine: "claude", Model: "default", Funding: usage.FundingWorkspaceCLIAccount, Input: 9_000_000, Turns: 1, At: time.Now(),
	}); err != nil {
		t.Fatal(err)
	}
	b := budgets.New(e.db, prices)
	if err := b.SetCap(context.Background(), other, e.owner.id, &e.owner.id, "1"); err != nil {
		t.Fatal(err)
	}
	e.svc.SetBudgets(b)
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}
