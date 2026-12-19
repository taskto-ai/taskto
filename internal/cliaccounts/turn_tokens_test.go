//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"reflect"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/usageprices"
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
			if got, want := tokensOf(t, done(events)), tokens(10, 5, 3, 2); !reflect.DeepEqual(got, want) {
				t.Fatalf("done tokens = %+v, want %+v", got, want)
			}
			again := e.turn(conv, turnBody{Turn: "counts", CLI: string(cli), Model: "default", Prompt: "hello"})
			if got, want := tokensOf(t, done(again)), tokens(10, 5, 3, 2); !reflect.DeepEqual(got, want) {
				t.Fatalf("a reattached turn's tokens = %+v, want the same %+v, not a second sum", got, want)
			}
		})
	}
}

func TestTheDoneEventSumsEveryPassOfAnAccountSwitch(t *testing.T) {
	e, conv, _ := switchEnv(t, true)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm", FailWithUsage: true})
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "opus", Prompt: "do it", History: history})
	want := tokens(110, 55, 33, 22)
	if got := tokensOf(t, done(events)); !reflect.DeepEqual(got, want) {
		t.Fatalf("done tokens = %+v, want both passes: %+v", got, want)
	}
	again := e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "opus", Prompt: "do it", History: history})
	if got := tokensOf(t, done(again)); !reflect.DeepEqual(got, want) {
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
	if got, want := tokensOf(t, d), tokens(100, 50, 30, 20); !reflect.DeepEqual(got, want) {
		t.Fatalf("done tokens = %+v, want what the first pass spent: %+v", got, want)
	}
}

func tokens(input, output, read, write int64) cliworker.Tokens {
	return cliworker.Tokens{Input: input, Output: output, CacheRead: cliworker.Count(read), CacheWrite: cliworker.Count(write)}
}

func lastOf(ev cliworker.Event) *cliworker.Tokens { return ev.Last }

func TestTheDoneEventCarriesTheLastCallOfEachCLI(t *testing.T) {
	for cli, want := range map[cliworker.CLI]cliworker.Tokens{
		cliworker.Claude: {Input: 7, CacheRead: cliworker.Count(2), CacheWrite: cliworker.Count(1)},
		cliworker.Codex:  {Input: 8, CacheRead: cliworker.Count(3), CacheWrite: cliworker.Count(1)},
	} {
		t.Run(string(cli), func(t *testing.T) {
			e := newTurnEnv(t)
			e.owner.connect(cli)
			conv := e.conversation(e.owner)
			events := e.turn(conv, turnBody{Turn: "last", CLI: string(cli), Model: "default", Prompt: "hello"})
			if got := lastOf(done(events)); got == nil || !reflect.DeepEqual(*got, want) {
				t.Fatalf("done last = %+v, want %+v", got, want)
			}
			if !reflect.DeepEqual(tokensOf(t, done(events)), tokens(10, 5, 3, 2)) {
				t.Fatalf("the totals must stay the sums: %+v", tokensOf(t, done(events)))
			}
			again := e.turn(conv, turnBody{Turn: "last", CLI: string(cli), Model: "default", Prompt: "hello"})
			if got := lastOf(done(again)); got == nil || !reflect.DeepEqual(*got, want) {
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
	if tokensOf(t, d).Empty() {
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
	if d.Status != cliworker.StatusOK || got == nil || got.Input+*got.CacheRead+*got.CacheWrite == 0 {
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

type usageRow struct {
	model, funding               string
	input, cacheRead, cacheWrite sql.NullInt64
}

func cliUsageRows(t *testing.T, e *turnEnv, user int64) []usageRow {
	t.Helper()
	rows, err := e.db.Query(`SELECT model, funding, input_tokens, cache_read_tokens, cache_write_tokens FROM agent_usage_daily WHERE user_id = ? AND source = 'cli' ORDER BY model, funding`, user)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []usageRow
	for rows.Next() {
		var r usageRow
		if err := rows.Scan(&r.model, &r.funding, &r.input, &r.cacheRead, &r.cacheWrite); err != nil {
			t.Fatal(err)
		}
		out = append(out, r)
	}
	if err := rows.Err(); err != nil {
		t.Fatal(err)
	}
	return out
}

func wantUsageRow(t *testing.T, rows []usageRow, funding string) {
	t.Helper()
	if len(rows) != 1 {
		t.Fatalf("usage rows = %+v, want one", rows)
	}
	r := rows[0]
	if r.funding != funding || r.model != "" || !r.input.Valid || r.input.Int64 != 10 || !r.cacheRead.Valid || r.cacheRead.Int64 != 3 || !r.cacheWrite.Valid || r.cacheWrite.Int64 != 2 {
		t.Fatalf("usage row = %+v, want an unknown model, funding %s, 10 input, 3 cache read and 2 cache write", r, funding)
	}
}

func TestAPersonalLoginTurnRecordsItsModelCacheCountsAndFunding(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Codex)
	e.turn(e.conversation(e.owner), turnBody{Turn: "own", CLI: "codex", Model: "default", Prompt: "hello"})
	wantUsageRow(t, cliUsageRows(t, e, e.owner.id), "personal_cli_login")
}

func TestASharedAccountTurnRecordsItsFundingOnTheTurnsOwner(t *testing.T) {
	e := newTurnEnv(t)
	p := newProvider(t)
	e.owner.addShared(e.ws, cliworker.Claude, p.URL)
	e.turn(e.conversation(e.other), turnBody{Turn: "shared", CLI: "claude", Model: "default", Prompt: "hello"})
	wantUsageRow(t, cliUsageRows(t, e, e.other.id), "workspace_cli_account")
	if rows := cliUsageRows(t, e, e.owner.id); len(rows) != 0 {
		t.Fatalf("the account's creator has usage rows %+v", rows)
	}
}

func TestAComputerTurnRecordsItsFundingAsAPairedComputer(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	e.turn(e.conversation(e.owner), turnBody{Turn: "node", CLI: "claude", Model: "default", Prompt: "hello"})
	rows := cliUsageRows(t, e, e.owner.id)
	if len(rows) != 1 || rows[0].funding != "paired_computer" {
		t.Fatalf("usage rows = %+v, want one funded by the paired computer", rows)
	}
}

func TestAChosenModelIsRecordedWithTheTurnsUsage(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.turn(e.conversation(e.owner), turnBody{Turn: "named", CLI: "claude", Model: "opus", Prompt: "hello"})
	rows := cliUsageRows(t, e, e.owner.id)
	if len(rows) != 1 || rows[0].model != "opus" {
		t.Fatalf("usage rows = %+v, want one for model opus", rows)
	}
}

func storedModels(t *testing.T, e *turnEnv, engine string) []sql.NullString {
	t.Helper()
	rows, err := e.db.Query(`SELECT model FROM agent_usage_daily WHERE user_id = ? AND source = 'cli' AND engine = ?`, e.owner.id, engine)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var out []sql.NullString
	for rows.Next() {
		var m sql.NullString
		if err := rows.Scan(&m); err != nil {
			t.Fatal(err)
		}
		out = append(out, m)
	}
	return out
}

func TestATurnIsRecordedUnderTheModelTheCLIReportedAndPricedByTheDefaults(t *testing.T) {
	for _, requested := range []string{"default", "opus"} {
		t.Run(requested, func(t *testing.T) {
			e := newTurnEnv(t)
			e.owner.connect(cliworker.Claude)
			clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Reports: "claude-opus-5-5"})
			events := e.turn(e.conversation(e.owner), turnBody{Turn: "priced", CLI: "claude", Model: requested, Prompt: "hello"})
			if got := done(events).Status; got != cliworker.StatusOK {
				t.Fatalf("done = %+v", done(events))
			}
			if got := storedModels(t, e, "claude"); len(got) != 1 || got[0].String != "claude-opus-5-5" {
				t.Fatalf("stored models = %+v, want the model the CLI reported, not %q", got, requested)
			}
			month := time.Now().UTC().Format("2006-01")
			est, err := usageprices.New(e.db).Estimate(context.Background(), e.ws, month, month)
			if err != nil {
				t.Fatal(err)
			}
			if est.DefaultRows != 1 || est.UnpricedRows != 0 || est.EstimatedCost == "0" {
				t.Fatalf("estimate = %+v, want the row priced by the defaults", est)
			}
		})
	}
}

func TestATurnWhoseCLIReportsNoUsableModelIsRecordedUnderTheRequestedOne(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Reports: "unknown"})
	e.turn(e.conversation(e.owner), turnBody{Turn: "fallback", CLI: "claude", Model: "opus", Prompt: "hello"})
	if got := storedModels(t, e, "claude"); len(got) != 1 || got[0].String != "opus" {
		t.Fatalf("stored models = %+v, want the requested model", got)
	}
}

func TestACodexTurnIsRecordedUnderTheRequestedModelBecauseItsStreamNamesNone(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Codex)
	e.turn(e.conversation(e.owner), turnBody{Turn: "codex", CLI: "codex", Model: "default", Prompt: "hello"})
	got := storedModels(t, e, "codex")
	if len(got) != 1 || got[0].String != "" {
		t.Fatalf("stored models = %+v, want one row with no model name", got)
	}
}
