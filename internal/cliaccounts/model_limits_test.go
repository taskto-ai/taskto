//go:build unix

package cliaccounts

import (
	"slices"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func TestClaudeLimitsFollowTheRequestedModel(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	dir := e.dirs(e.owner.id).Config(cliworker.Claude)
	clitest.WriteScenario(t, dir, clitest.Scenario{})
	reset := time.Now().Add(24 * time.Hour)
	full := 100.0
	at := e.pinOf(e.owner.id, cliworker.Claude)
	if err := e.svc.recordLimits(t.Context(), at, []cliworker.Limit{{Window: "seven_day_opus", UsedPercent: &full, ResetsAt: &reset}}); err != nil {
		t.Fatal(err)
	}
	if got := e.offered(e.owner, conv, cliworker.Claude); !slices.Equal(got, []string{"default", "sonnet"}) {
		t.Errorf("runnable models = %v", got)
	}
	if q := e.owner.setSwitching(map[string]any{"enabled": true}).Queue[0]; q.Limited || q.LimitedUntil != "" {
		t.Errorf("only Opus is full, queue shows %+v", q)
	}
	for _, m := range []string{"sonnet", "haiku", "default", "opus"} {
		if d := done(e.turn(conv, turnBody{Turn: m, CLI: "claude", Model: m, Prompt: "hello"})); d.Status != cliworker.StatusOK {
			t.Fatalf("%s ended %+v", m, d)
		}
	}
	if calls := turnCalls(t, dir); len(calls) != 3 || !contains(calls[0].Args, "--model", "sonnet") || !contains(calls[1].Args, "--model", "haiku") {
		t.Errorf("want Sonnet, Haiku and default on Claude, got %d Claude turns", len(calls))
	}
	sooner := time.Now().Add(time.Hour).UTC().Truncate(time.Second)
	if err := e.svc.recordLimits(t.Context(), at, []cliworker.Limit{{Window: "five_hour", Status: "rejected", ResetsAt: &sooner}}); err != nil {
		t.Fatal(err)
	}
	if q := e.owner.setSwitching(map[string]any{"enabled": true}).Queue[0]; !q.Limited || q.LimitedUntil != sooner.Format(time.RFC3339) {
		t.Errorf("account reset includes a later model-only window: %+v", q)
	}
}

func TestClaudeFailureOnlySwitchesForAMatchingWindow(t *testing.T) {
	for _, tc := range []struct {
		model string
		want  cliworker.Status
	}{
		{"sonnet", cliworker.StatusOK}, {"opus", cliworker.StatusFailed},
	} {
		t.Run(tc.model, func(t *testing.T) {
			e, conv, _ := switchEnv(t, true)
			clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{RejectedWindow: "seven_day_sonnet", Fail: "execution failed"})
			d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: tc.model, Prompt: "hello"}))
			if d.Status != tc.want {
				t.Errorf("turn ended %+v, want %s", d, tc.want)
			}
			if a := e.owner.account(cliworker.Claude); len(a.Limits) != 1 || a.Limits[0].Window != "seven_day_sonnet" {
				t.Errorf("reported windows = %+v", a.Limits)
			}
		})
	}
}

func TestClaudeFallbackSkipsOnlyTheExhaustedModel(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	first := e.dirs(e.owner.id).Config(cliworker.Claude)
	second := e.dirs(e.owner.id).ConfigOf(cliworker.Claude, "2")
	clitest.WriteScenario(t, first, clitest.Scenario{RejectedWindow: "seven_day_opus", Fail: "execution failed"})
	r := e.rowOf(e.owner.id, cliworker.Claude, 2)
	if err := e.svc.recordLimits(t.Context(), r.pin(), []cliworker.Limit{{Window: "seven_day_sonnet", Status: "rejected"}}); err != nil {
		t.Fatal(err)
	}
	conv := e.conversation(e.owner)
	for _, turn := range []string{"first", "again"} {
		d := done(e.turn(conv, turnBody{Turn: turn, CLI: "claude", Model: "opus", Prompt: "hello"}))
		if d.Status != cliworker.StatusOK {
			t.Fatalf("%s ended %+v", turn, d)
		}
	}
	if n := len(turnCalls(t, second)); n != 2 {
		t.Fatalf("second account ran %d turns", n)
	}
}

func TestClaudeLimitsRespectTheSharedModelPin(t *testing.T) {
	e := newTurnEnv(t)
	p := newProvider(t)
	opus := e.owner.addShared(e.ws, cliworker.Claude, p.URL)
	sonnet := e.owner.addShared(e.ws, cliworker.Claude, p.URL)
	for id, model := range map[int64]string{opus.ID: "opus", sonnet.ID: "sonnet"} {
		if _, err := e.db.Exec("UPDATE cli_shared_accounts SET model = ? WHERE id = ?", model, id); err != nil {
			t.Fatal(err)
		}
		if err := e.svc.recordSharedLimits(t.Context(), id, []cliworker.Limit{{Window: "seven_day_opus", Status: "rejected"}}); err != nil {
			t.Fatal(err)
		}
	}
	q := e.other.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"shared": opus.ID}, {"shared": sonnet.ID}}}).Queue
	if !q[0].Limited || q[1].Limited {
		t.Errorf("pinned accounts = %+v", q)
	}
	if got := e.offered(e.other, e.conversation(e.other), cliworker.Claude); !slices.Equal(got, []string{"sonnet"}) {
		t.Errorf("runnable models = %v", got)
	}
}

func TestClaudeModelLimitOnAComputer(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{RejectedWindow: "seven_day_opus", Fail: "execution failed"})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.owner.connectAccount("claude-2")
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "first", CLI: "claude", Model: "opus", Prompt: "hello"}))
	if d.Status != cliworker.StatusOK || len(turnCalls(t, e.dirs(e.owner.id).ConfigOf(cliworker.Claude, "2"))) != 1 {
		t.Fatalf("no fallback from the computer: %+v", d)
	}
}
