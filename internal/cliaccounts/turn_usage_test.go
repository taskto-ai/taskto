//go:build unix

package cliaccounts

import (
	"context"
	"database/sql"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func TestACacheCountEachCLIReportsOrLeavesOutIsRecordedAsReportedOrUnknown(t *testing.T) {
	type pair struct{ read, write sql.NullInt64 }
	reported := func(n int64) sql.NullInt64 { return sql.NullInt64{Int64: n, Valid: true} }
	for name, tc := range map[string]struct {
		cli   cliworker.CLI
		cache string
		want  pair
	}{
		"claude zero":    {cliworker.Claude, "zero", pair{reported(0), reported(0)}},
		"claude none":    {cliworker.Claude, "none", pair{}},
		"claude counted": {cliworker.Claude, "", pair{reported(3), reported(2)}},
		"codex zero":     {cliworker.Codex, "zero", pair{reported(0), sql.NullInt64{}}},
		"codex none":     {cliworker.Codex, "none", pair{}},
		"codex counted":  {cliworker.Codex, "", pair{reported(3), reported(2)}},
	} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			e.owner.connect(tc.cli)
			clitest.WriteScenario(t, e.dirs(e.owner.id).Config(tc.cli), clitest.Scenario{CacheUsage: tc.cache})
			e.turn(e.conversation(e.owner), turnBody{Turn: "cache", CLI: string(tc.cli), Model: "default", Prompt: "hello"})
			rows := cliUsageRows(t, e, e.owner.id)
			if len(rows) != 1 {
				t.Fatalf("usage rows = %+v, want one", rows)
			}
			if got := (pair{rows[0].cacheRead, rows[0].cacheWrite}); got != tc.want {
				t.Fatalf("cache read and write = %+v, want %+v", got, tc.want)
			}
		})
	}
}

func TestAFreeOpenCodeTurnHasNoFundingAndAKeyedOneIsAPersonalLogin(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	o.turn(o.conversation(o.owner), turnBody{Turn: "keyed", CLI: "opencode", Model: "default", Prompt: "hello"})
	o.turn(o.conversation(o.other), turnBody{Turn: "free", CLI: "opencode", Model: "default", Prompt: "hello"})
	o.turn(o.conversation(o.other), turnBody{Turn: "free-again", CLI: "opencode", Model: "default", Prompt: "hello"})
	if rows := cliUsageRows(t, o.turnEnv, o.owner.id); len(rows) != 1 || rows[0].funding != "personal_cli_login" {
		t.Fatalf("the keyed user's usage rows = %+v, want one funded by a personal login", rows)
	}
	rows := cliUsageRows(t, o.turnEnv, o.other.id)
	if len(rows) != 1 || rows[0].funding != "" || !rows[0].input.Valid || rows[0].input.Int64 != 12 {
		t.Fatalf("the free user's usage rows = %+v, want one with unknown funding and both turns counted", rows)
	}
}

func TestAComputerTurnRecordsTheModelItWasDispatchedWith(t *testing.T) {
	for name, tc := range map[string]struct{ asked, want string }{"default": {"default", ""}, "named": {"opus", "opus"}} {
		t.Run(name, func(t *testing.T) {
			e := newTurnEnv(t)
			n := e.realNode(e.owner.id, clitest.Scenario{})
			e.accountOnNode(n, "claude", cliworker.Claude, 1)
			conv := e.conversation(e.owner)
			e.turn(conv, turnBody{Turn: "node", CLI: "claude", Model: tc.asked, Prompt: "hello"})
			rows := cliUsageRows(t, e, e.owner.id)
			if len(rows) != 1 || rows[0].model != tc.want || rows[0].funding != "paired_computer" {
				t.Fatalf("usage rows = %+v, want model %q funded by the paired computer", rows, tc.want)
			}
			var stored string
			if err := e.db.QueryRow(`SELECT model FROM node_turns WHERE turn_id = ?`, fmtID(conv, "node")).Scan(&stored); err != nil || stored != tc.want {
				t.Fatalf("the turn's stored model = %q, %v, want %q", stored, err, tc.want)
			}
		})
	}
}

func TestAReattachedComputerTurnKeepsTheModelItWasDispatchedWith(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	acct := e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	id := fmtID(conv, "t1")
	p := conversations.Principal{User: e.owner.id, Workspace: e.ws, Conversation: conv}
	row, err := e.svc.insertNodeTurn(context.Background(), p, choice{row: acct}, id, "boot", "opus")
	if err != nil {
		t.Fatal(err)
	}
	found, ok, err := e.svc.nodeRowOf(context.Background(), e.owner.id, id)
	if err != nil || !ok || found.model != "opus" || row.model != "opus" {
		t.Fatalf("the stored row = %+v, %v, %v", found, ok, err)
	}
	if got := e.svc.attachedTurn(context.Background(), found).Spec().Model; got != "opus" {
		t.Fatalf("a reattached turn's model = %q, want the dispatched opus", got)
	}
	e.lose(id)
	if err := e.svc.claimStoppedSlot(context.Background(), lost(e, id)); err != nil {
		t.Fatal(err)
	}
	replacement, err := e.svc.nodeRowByExecution(context.Background(), executionOf(id, 2))
	if err != nil || replacement.model != "opus" {
		t.Fatalf("the replacement attempt = %+v, %v, want the model of the turn it replaces", replacement, err)
	}
}

func TestTheFundingOfAReattachedTurnComesFromItsAccountNotAnyGuess(t *testing.T) {
	o := newOpenCodeTurnEnv(t)
	free := o.conversation(o.other)
	o.turn(free, turnBody{Turn: "first", CLI: "opencode", Model: "default", Prompt: "hello"})
	spec := cliworker.TurnSpec{ID: "later", User: o.other.id, CLI: cliworker.OpenCode, Slot: cliworker.Slot("1")}
	p := conversations.Principal{User: o.other.id, Workspace: o.ws, Conversation: free}
	if got := o.svc.fundingOf(context.Background(), p, plainTurn{spec}); got != "" {
		t.Fatalf("the funding of a turn on a free account = %q, want unknown", got)
	}
	spec.User, p.User = o.owner.id, o.owner.id
	if got := o.svc.fundingOf(context.Background(), p, plainTurn{spec}); got != "personal_cli_login" {
		t.Fatalf("the funding of a turn on a keyed account = %q, want a personal login", got)
	}
	if got := fundingOfChoice(choice{free: true}); got != "" {
		t.Fatalf("the funding of the free path = %q, want unknown", got)
	}
}

type plainTurn struct{ spec cliworker.TurnSpec }

func (p plainTurn) Spec() cliworker.TurnSpec { return p.spec }

func (p plainTurn) Wait(context.Context, int) ([]cliworker.Event, bool, error) {
	return nil, true, nil
}

func (p plainTurn) Over() bool { return true }
