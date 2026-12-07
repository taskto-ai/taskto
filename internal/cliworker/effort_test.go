package cliworker

import (
	"slices"
	"strings"
	"testing"
)

func effortSpec(cli CLI, effort Effort, resume bool) TurnSpec {
	s := TurnSpec{CLI: cli, Session: "s1", Prompt: "hi", Effort: effort, Resume: resume}
	if cli == Codex && !resume {
		s.Session = ""
	}
	return s
}

func TestAClaudeTurnAsksForTheEffortWithItsOwnFlag(t *testing.T) {
	for _, e := range []Effort{EffortLow, EffortMedium, EffortHigh} {
		args := turnCommand(effortSpec(Claude, e, false)).args
		i := slices.Index(args, "--effort")
		if i < 0 || i+1 >= len(args) || args[i+1] != string(e) {
			t.Fatalf("effort %q: args %q", e, args)
		}
	}
}

func TestACodexTurnSetsTheReasoningEffortBeforeResume(t *testing.T) {
	for _, resume := range []bool{false, true} {
		args := turnCommand(effortSpec(Codex, EffortHigh, resume)).args
		i := slices.Index(args, "-c")
		if i < 0 || i+1 >= len(args) || args[i+1] != `model_reasoning_effort="high"` {
			t.Fatalf("resume=%v: args %q", resume, args)
		}
		if r := slices.Index(args, "resume"); resume && r < i {
			t.Fatalf("the override comes after resume: %q", args)
		}
		if args[len(args)-1] != "-" {
			t.Fatalf("the prompt is no longer read from stdin: %q", args)
		}
	}
}

func TestATurnWithNoEffortGetsNoEffortFlag(t *testing.T) {
	for _, cli := range []CLI{Claude, Codex, Grok, openCode} {
		joined := strings.Join(turnCommand(effortSpec(cli, "", true)).args, " ")
		for _, flag := range []string{"effort", "reasoning", "-c "} {
			if strings.Contains(joined, flag) {
				t.Fatalf("%s: %q has %q with no effort set", cli, joined, flag)
			}
		}
	}
}

func TestAGrokTurnAsksForTheEffortWithItsOwnFlag(t *testing.T) {
	for _, resume := range []bool{false, true} {
		for _, e := range []Effort{EffortLow, EffortMedium, EffortHigh} {
			args := turnCommand(effortSpec(Grok, e, resume)).args
			i := slices.Index(args, "--effort")
			if i < 0 || i+1 >= len(args) || args[i+1] != string(e) {
				t.Fatalf("resume=%v effort %q: args %q", resume, e, args)
			}
			if slices.Contains(args, "--reasoning-effort") || slices.Contains(args, "-c") {
				t.Fatalf("resume=%v effort %q: another spelling in %q", resume, e, args)
			}
			if !slices.Contains(args, "--prompt-file") {
				t.Fatalf("the prompt is no longer read from its file: %q", args)
			}
		}
	}
}

func TestOpenCodeHasNoEffortControlAndGetsNoFlag(t *testing.T) {
	if openCode.SupportsEffort() {
		t.Fatal("OpenCode reports an effort control")
	}
	with := turnCommand(effortSpec(openCode, EffortHigh, false)).args
	without := turnCommand(effortSpec(openCode, "", false)).args
	if !slices.Equal(with, without) {
		t.Fatalf("the effort changed the arguments: %q vs %q", with, without)
	}
	for _, cli := range []CLI{Claude, Codex, Grok} {
		if !cli.SupportsEffort() {
			t.Fatalf("%s reports no effort control", cli)
		}
	}
}

func TestATurnSpecRefusesAnEffortOutsideTheLevels(t *testing.T) {
	ok := TurnSpec{ID: "t1", User: 1, Identity: IdentityForTest(1), CLI: Claude, Conversation: 2, Session: "s", Prompt: "hi"}
	for _, e := range []Effort{"", EffortLow, EffortMedium, EffortHigh} {
		spec := ok
		spec.Effort = e
		if err := spec.check(); err != nil {
			t.Fatalf("effort %q refused: %v", e, err)
		}
	}
	for _, e := range []Effort{"extreme", "xhigh", "HIGH", " low", "low\n", `high" --x`} {
		spec := ok
		spec.Effort = e
		if err := spec.check(); err == nil {
			t.Fatalf("effort %q accepted", e)
		}
	}
}

func TestANodeTurnSpecCarriesAndChecksTheEffort(t *testing.T) {
	spec := validSpec()
	spec.Effort = EffortMedium
	if got := spec.TurnSpec().Effort; got != EffortMedium {
		t.Fatalf("the turn's effort is %q", got)
	}
	if err := spec.Check(); err != nil {
		t.Fatal(err)
	}
	spec.Effort = "extreme"
	if err := spec.Check(); err == nil {
		t.Fatal("a node spec with an unknown effort passed its check")
	}
}
