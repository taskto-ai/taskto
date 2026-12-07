//go:build unix

package cliaccounts

import (
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func (e *turnEnv) setEffort(conversation int64, level any) {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE conversations SET effort = ? WHERE id = ?`, level, conversation); err != nil {
		e.t.Fatal(err)
	}
}

func effortFlags(args []string) string {
	var out []string
	for i, a := range args {
		if a == "--effort" || (a == "-c" && i+1 < len(args) && strings.Contains(args[i+1], "reasoning_effort")) {
			out = append(out, a, args[i+1])
		}
	}
	return strings.Join(out, " ")
}

func noEffortInEnvironment(t *testing.T, env []string) {
	t.Helper()
	for _, kv := range env {
		name, _, _ := strings.Cut(kv, "=")
		if strings.Contains(strings.ToLower(name), "effort") {
			t.Fatalf("the environment has %q", name)
		}
	}
}

func TestEachTurnStartsWithTheEffortTheConversationHasThen(t *testing.T) {
	for cli, flag := range map[cliworker.CLI]func(string) string{
		cliworker.Claude: func(level string) string { return "--effort " + level },
		cliworker.Codex:  func(level string) string { return `-c model_reasoning_effort="` + level + `"` },
	} {
		t.Run(string(cli), func(t *testing.T) {
			e := newTurnEnv(t)
			e.owner.connect(cli)
			conv := e.conversation(e.owner)
			turn := func(id string) {
				t.Helper()
				if d := done(e.turn(conv, turnBody{Turn: id, CLI: string(cli), Model: "default", Prompt: "hi"})); d.Status != cliworker.StatusOK {
					t.Fatalf("%s: %+v", id, d)
				}
			}

			turn("t1")
			e.setEffort(conv, "high")
			turn("t2")
			e.setEffort(conv, "low")
			turn("t3")
			e.setEffort(conv, nil)
			turn("t4")

			calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cli))
			if len(calls) != 4 {
				t.Fatalf("calls = %d", len(calls))
			}
			for i, want := range []string{"", flag("high"), flag("low"), ""} {
				if got := effortFlags(calls[i].Args); got != want {
					t.Errorf("turn %d: effort arguments %q, want %q (all: %q)", i+1, got, want, calls[i].Args)
				}
				noEffortInEnvironment(t, calls[i].Env)
			}
		})
	}
}

func TestAConversationsEffortNeverReachesAnotherConversationsTurn(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	mine, other := e.conversation(e.owner), e.conversation(e.owner)
	e.setEffort(mine, "high")
	e.turn(other, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi"})
	calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude))
	if len(calls) != 1 || effortFlags(calls[0].Args) != "" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAGrokTurnGetsNoEffortFlag(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Grok)
	conv := e.conversation(e.owner)
	e.setEffort(conv, "high")
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "grok", Model: "default", Prompt: "hi"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Grok))
	if len(calls) != 1 {
		t.Fatalf("calls = %+v", calls)
	}
	for _, a := range calls[0].Args {
		if strings.Contains(a, "effort") || strings.Contains(a, "reasoning") {
			t.Fatalf("a Grok turn got %q in %q", a, calls[0].Args)
		}
	}
}

func TestAComputersTurnStartsWithTheEffortTheConversationHasThen(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi"})
	e.setEffort(conv, "medium")
	e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "again"})

	calls := clitest.Calls(t, n.dirs[cliworker.Claude].Config(cliworker.Claude))
	if len(calls) != 2 || effortFlags(calls[0].Args) != "" || effortFlags(calls[1].Args) != "--effort medium" {
		t.Fatalf("calls = %+v", calls)
	}
	noEffortInEnvironment(t, calls[1].Env)
	if len(clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude))) != 0 {
		t.Fatal("the server's own CLI ran")
	}
}

func TestTheCLIModelListOffersEffortOnlyForTheCLIsWithAControl(t *testing.T) {
	e := newTurnEnv(t)
	by := map[string][]bool{}
	for _, p := range e.svc.Providers() {
		for _, m := range p.Models {
			by[p.CLI] = append(by[p.CLI], m.Effort)
		}
	}
	for _, cli := range []string{"claude", "codex"} {
		if len(by[cli]) == 0 {
			t.Fatalf("no models for %s in %+v", cli, by)
		}
		for _, offered := range by[cli] {
			if !offered {
				t.Errorf("%s does not offer effort: %+v", cli, by[cli])
			}
		}
	}
	for _, cli := range []string{"grok", "opencode"} {
		for _, offered := range by[cli] {
			if offered {
				t.Errorf("%s offers effort though it has no control: %+v", cli, by[cli])
			}
		}
	}
}

func TestAServerTurnUsesTheEffortAsItIsWhenItIsDispatched(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.setEffort(conv, "low")
	e.svc.beforeServerStart = func() { e.setEffort(conv, "high") }
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude))
	if len(calls) != 1 || effortFlags(calls[0].Args) != "--effort high" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAComputersTurnUsesTheEffortAsItIsWhenItIsDispatched(t *testing.T) {
	e := newTurnEnv(t)
	n := e.realNode(e.owner.id, clitest.Scenario{})
	e.accountOnNode(n, "claude", cliworker.Claude, 1)
	conv := e.conversation(e.owner)
	e.setEffort(conv, "low")
	e.svc.beforeNodeSend = func() { e.setEffort(conv, "high") }
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi"})
	calls := clitest.Calls(t, n.dirs[cliworker.Claude].Config(cliworker.Claude))
	if len(calls) != 1 || effortFlags(calls[0].Args) != "--effort high" {
		t.Fatalf("calls = %+v", calls)
	}
}
