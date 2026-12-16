//go:build unix

package cliworker_test

import (
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func effortArgs(args []string) []string {
	var out []string
	for i, a := range args {
		if a == "--effort" || a == "--reasoning-effort" || (a == "-c" && i+1 < len(args) && strings.Contains(args[i+1], "reasoning_effort")) {
			out = append(out, a, args[i+1])
		}
	}
	return out
}

func TestAPairedComputersTurnRunsTheCLIWithTheEffortAndNoEffortInItsEnvironment(t *testing.T) {
	want := map[cliworker.CLI][]string{
		cliworker.Claude: {"--effort", "high"},
		cliworker.Codex:  {"-c", `model_reasoning_effort="high"`},
		cliworker.Grok:   {"--effort", "high"},
	}
	for cli, flags := range want {
		t.Run(string(cli), func(t *testing.T) {
			h := newNode(t, nil)
			dirs := h.dirs(t, 1, cli, clitest.Scenario{})
			spec := nspec("t", 1, cli, "go")
			spec.Effort = cliworker.EffortHigh
			if done := last(h.run(t, spec)); done.Status != cliworker.StatusOK {
				t.Fatalf("done = %+v", done)
			}
			calls := clitest.Calls(t, dirs.Config(cli))
			if len(calls) != 1 {
				t.Fatalf("calls = %+v", calls)
			}
			if got := effortArgs(calls[0].Args); strings.Join(got, " ") != strings.Join(flags, " ") {
				t.Fatalf("effort arguments = %q, want %q (all: %q)", got, flags, calls[0].Args)
			}
			for _, kv := range calls[0].Env {
				name, _, _ := strings.Cut(kv, "=")
				if strings.Contains(strings.ToLower(name), "effort") {
					t.Fatalf("the environment has %q", name)
				}
			}
		})
	}
}

func TestAPairedComputersTurnWithNoEffortRunsTheCLIWithoutOne(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok} {
		h := newNode(t, nil)
		dirs := h.dirs(t, 1, cli, clitest.Scenario{})
		if done := last(h.run(t, nspec("t", 1, cli, "go"))); done.Status != cliworker.StatusOK {
			t.Fatalf("done = %+v", done)
		}
		calls := clitest.Calls(t, dirs.Config(cli))
		if len(calls) != 1 || len(effortArgs(calls[0].Args)) != 0 {
			t.Fatalf("%s: calls = %+v", cli, calls)
		}
	}
}
