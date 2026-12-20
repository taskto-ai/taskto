//go:build unix

package cliaccounts

import (
	"context"
	"testing"
	"time"

	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

func (e *turnEnv) groupCapOnly(engine, model, amount string, spent int64) {
	e.t.Helper()
	one := "1"
	prices := usageprices.New(e.db)
	if _, err := prices.Replace(context.Background(), e.ws, e.owner.id, usageprices.Change{
		Currency: "USD", Prices: []usageprices.Price{
			{Engine: "claude", Model: pricedClaude, Input: &one, Output: &one},
			{Engine: "codex", Model: pricedCodex, Input: &one, Output: &one},
		},
	}); err != nil {
		e.t.Fatal(err)
	}
	if err := usage.Record(context.Background(), e.db, usage.Entry{
		User: e.owner.id, Workspace: e.ws, Source: usage.SourceCLI, Engine: engine, Model: model, Funding: usage.FundingWorkspaceCLIAccount, Input: spent, Turns: 1, At: time.Now(),
	}); err != nil {
		e.t.Fatal(err)
	}
	var group int64
	if err := e.db.QueryRow(`INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, 'Sales') RETURNING id`, e.ws).Scan(&group); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, group, e.owner.id); err != nil {
		e.t.Fatal(err)
	}
	b := budgets.New(e.db, prices)
	if err := b.SetGroupCap(context.Background(), e.ws, e.owner.id, group, amount); err != nil {
		e.t.Fatal(err)
	}
	e.svc.SetBudgets(b)
}

func TestATurnOfAPersonCappedOnlyByAGroupIsRefusedBeforeTheCLIStarts(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	conv := e.conversation(e.owner)
	e.groupCapOnly("claude", pricedClaude, "1", 1_000_000)

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnOverCap(t, code, body)
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
	if n := e.reservations(); n != 0 {
		t.Fatalf("%d reservations held by a refused turn", n)
	}
}

func TestAHopOfAPersonCappedOnlyByAGroupIsRefusedOverTheGroupCap(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	shared := e.owner.addShared(e.ws, cliworker.Codex, newProvider(t).URL)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"shared": shared.ID}}})
	e.groupCapOnly("codex", pricedCodex, "1", 1_000_000)

	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})
	noticed := false
	for _, ev := range events {
		if ev.Type == cliworker.EventNotice && ev.Code == cliworker.NoticeBudgetExceeded {
			noticed = true
		}
	}
	if !noticed {
		t.Fatalf("no %s notice: %+v", cliworker.NoticeBudgetExceeded, events)
	}
	if calls := turnCalls(t, e.dirs(e.owner.id).Config(cliworker.Codex)); len(calls) != 0 {
		t.Errorf("Codex ran %d times on a refused hop", len(calls))
	}
	if n := e.reservations(); n != 0 {
		t.Errorf("%d reservations held after a refused hop", n)
	}
}
