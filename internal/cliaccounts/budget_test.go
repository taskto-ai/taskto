//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/usage"
	"taskto.ai/taskto/internal/usageprices"
)

const (
	pricedClaude = "claude-sonnet-5-5"
	pricedCodex  = "gpt-5.5"
)

func (e *turnEnv) capAt(amount string, spent int64, funding usage.Funding) {
	e.t.Helper()
	e.capFor("claude", pricedClaude, amount, spent, funding)
}

func (e *turnEnv) capFor(engine, model, amount string, spent int64, funding usage.Funding) {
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
		User: e.owner.id, Workspace: e.ws, Source: usage.SourceCLI, Engine: engine, Model: model, Funding: funding, Input: spent, Turns: 1, At: time.Now(),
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
		Currency: "USD", Prices: []usageprices.Price{{Engine: "claude", Model: pricedClaude, Input: &one, Output: &one}},
	}); err != nil {
		t.Fatal(err)
	}
	if err := usage.Record(context.Background(), e.db, usage.Entry{
		User: e.owner.id, Workspace: other, Source: usage.SourceCLI, Engine: "claude", Model: pricedClaude, Funding: usage.FundingWorkspaceCLIAccount, Input: 9_000_000, Turns: 1, At: time.Now(),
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

func TestAHopFromALimitedPersonalLoginToASharedAccountIsRefusedOverTheCap(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	shared := e.owner.addShared(e.ws, cliworker.Codex, newProvider(t).URL)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"shared": shared.ID}}})
	e.capFor("codex", pricedCodex, "1", 1_000_000, usage.FundingWorkspaceCLIAccount)

	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})
	if d := done(events); d.Status != cliworker.StatusFailed || !d.Limited {
		t.Fatalf("done = %+v\n%+v", d, events)
	}
	noticed := false
	for _, ev := range events {
		if ev.Type == cliworker.EventNotice && ev.Code == cliworker.NoticeBudgetExceeded {
			noticed = true
		}
		if ev.Type == cliworker.EventNotice && strings.Contains(ev.Text, "continuing on") {
			t.Fatalf("continued on the shared account: %+v", ev)
		}
	}
	if !noticed {
		t.Errorf("no %s notice: %+v", cliworker.NoticeBudgetExceeded, events)
	}
	if calls := turnCalls(t, e.dirs(e.owner.id).Config(cliworker.Codex)); len(calls) != 0 {
		t.Errorf("Codex ran %d times on a refused hop", len(calls))
	}
	if n := e.reservations(); n != 0 {
		t.Errorf("%d reservations held after a refused hop", n)
	}
}

func TestAHopToASharedAccountUnderTheCapReservesForTheRequestAndReleasesIt(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	shared := e.owner.addShared(e.ws, cliworker.Codex, newProvider(t).URL)
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"shared": shared.ID}}})
	e.capFor("codex", pricedCodex, "100", 1_000_000, usage.FundingWorkspaceCLIAccount)

	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if n := e.reservations(); n != 0 {
		t.Errorf("%d reservations held after the request", n)
	}
}

func TestADefaultModelTurnOnASharedAccountIsRefusedOverTheCapWhateverModelTheUsageNamed(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	conv := e.conversation(e.owner)
	e.capAt("1", 1_000_000, usage.FundingWorkspaceCLIAccount)
	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnOverCap(t, code, body)
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
}

func TestAHopNearTheCapIsAdmittedOnceTheFailedPassReleasedItsBound(t *testing.T) {
	e := newTurnEnv(t)
	models := &modelCalls{revision: startRevision}
	e.svc.SetModelWriter(models.writer())
	first := e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	second := e.owner.addShared(e.ws, cliworker.Codex, newProvider(t).URL)
	limited := e.dirs(e.owner.id).ConfigOf(cliworker.Claude, cliworker.Slot(fmt.Sprintf("s%d", first.ID)))
	if err := os.MkdirAll(limited, 0o700); err != nil {
		t.Fatal(err)
	}
	clitest.WriteScenario(t, limited, clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm", FailWithUsage: true})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"shared": first.ID}, {"shared": second.ID}}})
	conv := e.conversation(e.owner)
	e.capFor("codex", pricedCodex, "1", 800_000, usage.FundingWorkspaceCLIAccount)

	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})
	if d := done(events); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v\n%+v", d, events)
	}
	for _, ev := range events {
		if ev.Type == cliworker.EventNotice && ev.Code == cliworker.NoticeBudgetExceeded {
			t.Fatalf("the hop was refused with only the failed pass's bound held: %+v", events)
		}
	}
	if n := e.reservations(); n != 0 {
		t.Errorf("%d reservations held after the request", n)
	}
}

func TestAHopAfterAPassThatRecordedNoUsageIsRefusedAgainstItsStillHeldBound(t *testing.T) {
	e := newTurnEnv(t)
	models := &modelCalls{revision: startRevision}
	e.svc.SetModelWriter(models.writer())
	first := e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	second := e.owner.addShared(e.ws, cliworker.Codex, newProvider(t).URL)
	limited := e.dirs(e.owner.id).ConfigOf(cliworker.Claude, cliworker.Slot(fmt.Sprintf("s%d", first.ID)))
	if err := os.MkdirAll(limited, 0o700); err != nil {
		t.Fatal(err)
	}
	clitest.WriteScenario(t, limited, clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"shared": first.ID}, {"shared": second.ID}}})
	conv := e.conversation(e.owner)
	e.capFor("codex", pricedCodex, "1", 800_000, usage.FundingWorkspaceCLIAccount)

	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})
	noticed := false
	for _, ev := range events {
		if ev.Type == cliworker.EventNotice && ev.Code == cliworker.NoticeBudgetExceeded {
			noticed = true
		}
	}
	if !noticed {
		t.Fatalf("the hop was admitted although the failed pass recorded nothing and its bound may still be spent: %+v", events)
	}
	if calls := turnCalls(t, e.dirs(e.owner.id).Config(cliworker.Codex)); len(calls) != 0 {
		t.Errorf("Codex ran %d times on a refused hop", len(calls))
	}
	if n := e.reservations(); n != 0 {
		t.Errorf("%d reservations held after the request", n)
	}
}

type reattachedChain struct {
	env  *turnEnv
	conv int64
	body turnBody
	id   string
}

func newReattachedChain(t *testing.T, cap string) *reattachedChain {
	t.Helper()
	e := newTurnEnv(t)
	models := &modelCalls{revision: startRevision}
	e.svc.SetModelWriter(models.writer())
	first := e.owner.addShared(e.ws, cliworker.Claude, newProvider(t).URL)
	second := e.owner.addShared(e.ws, cliworker.Codex, newProvider(t).URL)
	for _, shared := range []struct {
		cli      cliworker.CLI
		id       int64
		scenario clitest.Scenario
	}{
		{cliworker.Claude, first.ID, clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm", FailWithUsage: true}},
		{cliworker.Codex, second.ID, clitest.Scenario{SleepMS: 1500}},
	} {
		dir := e.dirs(e.owner.id).ConfigOf(shared.cli, cliworker.Slot(fmt.Sprintf("s%d", shared.id)))
		if err := os.MkdirAll(dir, 0o700); err != nil {
			t.Fatal(err)
		}
		clitest.WriteScenario(t, dir, shared.scenario)
	}
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"shared": first.ID}, {"shared": second.ID}}})
	conv := e.conversation(e.owner)
	e.capFor("codex", pricedCodex, cap, 100_000, usage.FundingWorkspaceCLIAccount)
	c := &reattachedChain{env: e, conv: conv, body: turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}, id: fmt.Sprintf("c%d-t1", conv)}

	ctx, cancel := context.WithCancel(context.Background())
	first1 := make(chan struct{})
	go func() {
		defer close(first1)
		e.postWith(ctx, conv, "/cli/turn", c.body)
	}()
	eventually(t, "the switch to Codex", func() bool { _, ok := e.worker.Turn(c.id + "-s1"); return ok })
	cancel()
	<-first1
	return c
}

func (c *reattachedChain) serverRestarts() {
	c.env.svc.mu.Lock()
	defer c.env.svc.mu.Unlock()
	c.env.svc.holds = map[string]*turnHold{}
}

func (c *reattachedChain) reservedFor() []string {
	c.env.t.Helper()
	rows, err := c.env.db.Query(`SELECT turn FROM usage_budget_reservations ORDER BY id`)
	if err != nil {
		c.env.t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	var out []string
	for rows.Next() {
		var turn string
		if err := rows.Scan(&turn); err != nil {
			c.env.t.Fatal(err)
		}
		out = append(out, turn)
	}
	return out
}

func TestAReattachedChainReservesForTheAccountItsTurnMovedToAndReleasesIt(t *testing.T) {
	for name, between := range map[string]func(*reattachedChain){
		"the server went on": func(*reattachedChain) {},
		"the server restarted": func(c *reattachedChain) {
			c.serverRestarts()
			c.env.recordSpend(5_000_000_000)
		},
	} {
		t.Run(name, func(t *testing.T) {
			c := newReattachedChain(t, "100")
			moved := []string{c.id + "-s1"}
			if got := c.reservedFor(); !slices.Equal(got, moved) {
				t.Fatalf("reserved for %v after the cut, want %v while that turn runs", got, moved)
			}
			between(c)
			finished := make(chan []cliworker.Event, 1)
			go func() { finished <- c.env.turn(c.conv, c.body) }()
			eventually(t, "the chain follows the turn that moved to Codex", func() bool { return c.env.svc.holdsTurn(c.id + "-s1") })
			if got := c.reservedFor(); !slices.Equal(got, moved) {
				t.Fatalf("reserved for %v while the turn runs, want %v", got, moved)
			}
			if d := done(<-finished); d.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", d)
			}
			eventually(t, "the reservation was never released", func() bool { return c.env.reservations() == 0 })
		})
	}
}

func (e *turnEnv) recordSpend(tokens int64) {
	e.t.Helper()
	if err := usage.Record(context.Background(), e.db, usage.Entry{
		User: e.owner.id, Workspace: e.ws, Source: usage.SourceCLI, Engine: "codex", Model: pricedCodex, Funding: usage.FundingWorkspaceCLIAccount, Input: tokens, Turns: 1, At: time.Now(),
	}); err != nil {
		e.t.Fatal(err)
	}
}

func TestAReattachedChainWhoseNextAccountIsOverTheCapStopsItsTurnAndHoldsNothing(t *testing.T) {
	c := newReattachedChain(t, "1")
	c.serverRestarts()
	if _, err := c.env.db.Exec(`DELETE FROM usage_budget_reservations`); err != nil {
		t.Fatal(err)
	}
	c.env.recordSpend(5_000_000)
	events := c.env.turn(c.conv, c.body)
	noticed := false
	for _, ev := range events {
		if ev.Type == cliworker.EventNotice && ev.Code == cliworker.NoticeBudgetExceeded {
			noticed = true
		}
	}
	if !noticed {
		t.Fatalf("the chain went on to a workspace account with no budget notice: %+v", events)
	}
	if n := c.env.reservations(); n != 0 {
		t.Errorf("%d reservations held after a refused reattach", n)
	}
}
