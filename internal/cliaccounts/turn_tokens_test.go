package cliaccounts

import (
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func tokensOf(t *testing.T, ev cliworker.Event) cliworker.Tokens {
	t.Helper()
	if ev.Tokens == nil {
		return cliworker.Tokens{}
	}
	return *ev.Tokens
}

func TestTheDoneEventCarriesAllFourCountsOfEachCLI(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		t.Run(string(cli), func(t *testing.T) {
			e := newTurnEnv(t)
			e.owner.connect(cli)
			conv := e.conversation(e.owner)
			events := e.turn(conv, turnBody{Turn: "counts", CLI: string(cli), Model: "default", Prompt: "hello"})
			if got, want := tokensOf(t, done(events)), (cliworker.Tokens{Input: 10, Output: 5, CacheRead: 3, CacheWrite: 2}); got != want {
				t.Fatalf("done tokens = %+v, want %+v", got, want)
			}
			again := e.turn(conv, turnBody{Turn: "counts", CLI: string(cli), Model: "default", Prompt: "hello"})
			if got, want := tokensOf(t, done(again)), (cliworker.Tokens{Input: 10, Output: 5, CacheRead: 3, CacheWrite: 2}); got != want {
				t.Fatalf("a reattached turn's tokens = %+v, want the same %+v, not a second sum", got, want)
			}
		})
	}
}

func TestTheDoneEventSumsEveryPassOfAnAccountSwitch(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm", FailWithUsage: true})
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "opus", Prompt: "do it", History: history})
	want := cliworker.Tokens{Input: 110, Output: 55, CacheRead: 33, CacheWrite: 22}
	if got := tokensOf(t, done(events)); got != want {
		t.Fatalf("done tokens = %+v, want both passes: %+v", got, want)
	}
	again := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "opus", Prompt: "do it", History: history})
	if got := tokensOf(t, done(again)); got != want {
		t.Fatalf("a reattached chain = %+v, want %+v", got, want)
	}
	var input, output int64
	if err := e.db.QueryRow(`SELECT COALESCE(SUM(input_tokens), 0), COALESCE(SUM(output_tokens), 0) FROM agent_usage_daily WHERE user_id = ? AND source = 'cli'`, e.owner.id).Scan(&input, &output); err != nil {
		t.Fatal(err)
	}
	if input != 110 || output != 55 {
		t.Fatalf("daily rows = %d input, %d output, want 110 and 55 and no cache counts", input, output)
	}
}

func TestATurnWithNoUsageHasNoTokensOnItsDoneEvent(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Codex)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{Fail: "provider failed"})
	events := e.turn(e.conversation(e.owner), turnBody{Turn: "none", CLI: "codex", Model: "default", Prompt: "hello"})
	if done(events).Tokens != nil {
		t.Fatalf("done tokens = %+v, want none", done(events).Tokens)
	}
}

func TestAChainThatEndsOnAnUnreadableRecordKeepsTheTokensAlreadySpent(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm", FailWithUsage: true})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	e.counting()
	e.idle()
	e.svc.worker = &renamer{userWorker: e.svc.worker, after: func() {
		if _, err := e.db.Exec(`ALTER TABLE node_turns RENAME TO node_turns_gone`); err != nil {
			t.Error(err)
		}
	}}
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status != cliworker.StatusFailed || d.Text != errNodeRow.Error() {
		t.Fatalf("done = %+v", d)
	}
	if got, want := tokensOf(t, d), (cliworker.Tokens{Input: 100, Output: 50, CacheRead: 30, CacheWrite: 20}); got != want {
		t.Fatalf("done tokens = %+v, want what the first pass spent: %+v", got, want)
	}
}

func lastOf(ev cliworker.Event) *cliworker.Tokens { return ev.Last }

func TestTheDoneEventCarriesTheLastCallOfEachCLI(t *testing.T) {
	for cli, want := range map[cliworker.CLI]cliworker.Tokens{
		cliworker.Claude: {Input: 7, CacheRead: 2, CacheWrite: 1},
		cliworker.Codex:  {Input: 8, CacheRead: 3, CacheWrite: 1},
	} {
		t.Run(string(cli), func(t *testing.T) {
			e := newTurnEnv(t)
			e.owner.connect(cli)
			conv := e.conversation(e.owner)
			events := e.turn(conv, turnBody{Turn: "last", CLI: string(cli), Model: "default", Prompt: "hello"})
			if got := lastOf(done(events)); got == nil || *got != want {
				t.Fatalf("done last = %+v, want %+v", got, want)
			}
			if tokensOf(t, done(events)) != (cliworker.Tokens{Input: 10, Output: 5, CacheRead: 3, CacheWrite: 2}) {
				t.Fatalf("the totals must stay the sums: %+v", tokensOf(t, done(events)))
			}
			again := e.turn(conv, turnBody{Turn: "last", CLI: string(cli), Model: "default", Prompt: "hello"})
			if got := lastOf(done(again)); got == nil || *got != want {
				t.Fatalf("a reattached turn's last = %+v, want %+v", got, want)
			}
		})
	}
}

func TestTheDoneEventOfAnAccountSwitchToAnotherEngineHasNoLastCall(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm", FailWithUsage: true})
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "opus", Prompt: "do it", History: history}))
	if d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if got := lastOf(d); got != nil {
		t.Fatalf("done last = %+v, want none: the turn's engine is not the one that made the call", got)
	}
	if tokensOf(t, d) == (cliworker.Tokens{}) {
		t.Fatal("the totals of both passes must stay")
	}
}

func TestTheDoneEventOfAnAccountSwitchWithinOneEngineCarriesTheLastCallOfTheFinalPass(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.owner.connectAccount("claude-2")
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm", FailWithUsage: true})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "claude-2"}}})
	e.counting()
	e.idle()
	conv := e.conversation(e.owner)
	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	got := lastOf(d)
	if d.Status != cliworker.StatusOK || got == nil || got.Input+got.CacheRead+got.CacheWrite == 0 {
		t.Fatalf("done = %+v, last = %+v", d, got)
	}
}

func TestATurnWithNoCallFigureHasNoLastCallOnItsDoneEvent(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Codex)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Codex), clitest.Scenario{Fail: "provider failed"})
	events := e.turn(e.conversation(e.owner), turnBody{Turn: "none", CLI: "codex", Model: "default", Prompt: "hello"})
	if got := lastOf(done(events)); got != nil {
		t.Fatalf("done last = %+v, want none", got)
	}
}
