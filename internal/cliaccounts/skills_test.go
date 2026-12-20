//go:build unix

package cliaccounts

import (
	"context"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/skills"
)

type skillSource struct {
	mu    sync.Mutex
	text  map[int64]string
	asked [][2]int64
}

func (s *skillSource) index(_ context.Context, workspace, user, conversation int64) string {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.asked = append(s.asked, [2]int64{workspace, user})
	return s.text[user]
}

func (s *skillSource) set(user int64, text string) {
	s.mu.Lock()
	defer s.mu.Unlock()
	s.text[user] = text
}

type specSpy struct {
	Worker
	mu    sync.Mutex
	specs []cliworker.TurnSpec
}

func (s *specSpy) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	s.mu.Lock()
	s.specs = append(s.specs, spec)
	s.mu.Unlock()
	return s.Worker.StartTurn(spec)
}

func (e *turnEnv) withSkills(texts map[int64]string) (*skillSource, *specSpy) {
	src := &skillSource{text: texts}
	e.svc.guidance.SetSkillIndex(src.index)
	spy := &specSpy{Worker: LocalWorker(e.worker)}
	e.swappable().use(spy)
	return src, spy
}

func (e *turnEnv) prompts(c *client, cli cliworker.CLI) []string {
	e.t.Helper()
	var out []string
	for _, call := range clitest.Calls(e.t, e.dirs(c.id).Config(cli)) {
		out = append(out, call.Prompt)
	}
	return out
}

const (
	indexOne = "- quote (yours): Quote. When asked for a quote.\n"
	indexTwo = "- quote (yours): Quote. When asked for a quote.\n- tone (workspace): Tone. When writing to a customer.\n"
)

func TestAFreshCLISessionStartsWithTheIndex(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex, cliworker.Grok} {
		t.Run(string(cli), func(t *testing.T) {
			e := newToolsEnv(t)
			e.withSkills(map[int64]string{e.owner.id: indexOne})
			e.owner.connect(cli)
			conv := e.conversation(e.owner)
			e.turn(conv, turnBody{Turn: "t1", CLI: string(cli), Model: "default", Prompt: "write the quote"})
			prompts := e.prompts(e.owner, cli)
			if len(prompts) != 1 || !strings.HasPrefix(prompts[0], skills.IndexPreamble+indexOne) || !strings.HasSuffix(prompts[0], "write the quote") {
				t.Fatalf("prompts = %q", prompts)
			}
		})
	}
}

func TestAResumedSessionIsToldAgainOnlyWhenTheIndexChanged(t *testing.T) {
	for _, cli := range []cliworker.CLI{cliworker.Claude, cliworker.Codex} {
		t.Run(string(cli), func(t *testing.T) {
			e := newToolsEnv(t)
			src, _ := e.withSkills(map[int64]string{e.owner.id: indexOne})
			e.owner.connect(cli)
			conv := e.conversation(e.owner)
			turn := func(id, prompt string) {
				e.turn(conv, turnBody{Turn: id, CLI: string(cli), Model: "default", Prompt: prompt})
			}
			turn("t1", "first")
			turn("t2", "second")
			src.set(e.owner.id, indexTwo)
			turn("t3", "third")
			turn("t4", "fourth")
			src.set(e.owner.id, "")
			turn("t5", "fifth")
			turn("t5b", "fifth again")
			src.set(e.owner.id, indexTwo)
			turn("t6", "sixth")

			prompts := e.prompts(e.owner, cli)
			want := []string{
				skills.IndexPreamble + indexOne + "\nfirst",
				"second",
				skills.IndexPreamble + indexTwo + "\nthird",
				"fourth",
				skills.EmptyIndexNotice + "fifth",
				"fifth again",
				skills.IndexPreamble + indexTwo + "\nsixth",
			}
			if len(prompts) != len(want) {
				t.Fatalf("%d prompts: %q", len(prompts), prompts)
			}
			for i := range want {
				if prompts[i] != want[i] {
					t.Errorf("prompt %d = %q, want %q", i+1, prompts[i], want[i])
				}
			}
		})
	}
}

func TestEachCLITurnCarriesOnlyItsOwnersIndex(t *testing.T) {
	e := newToolsEnv(t)
	src, _ := e.withSkills(map[int64]string{e.owner.id: "- owner-only (yours): O. D.\n", e.other.id: "- other-only (yours): O. D.\n"})
	e.owner.connect(cliworker.Claude)
	e.other.connect(cliworker.Claude)
	e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi"})
	e.turn(e.conversation(e.other), turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi"})

	if got := e.prompts(e.owner, cliworker.Claude); len(got) != 1 || !strings.Contains(got[0], "owner-only") || strings.Contains(got[0], "other-only") {
		t.Errorf("owner's prompts = %q", got)
	}
	if got := e.prompts(e.other, cliworker.Claude); len(got) != 1 || !strings.Contains(got[0], "other-only") || strings.Contains(got[0], "owner-only") {
		t.Errorf("other's prompts = %q", got)
	}
	want := [][2]int64{{e.ws, e.owner.id}, {e.ws, e.owner.id}, {e.ws, e.other.id}, {e.ws, e.other.id}}
	if len(src.asked) != len(want) || src.asked[0] != want[0] || src.asked[1] != want[1] || src.asked[2] != want[2] || src.asked[3] != want[3] {
		t.Errorf("the index was asked for %v, want %v", src.asked, want)
	}
}

func TestATurnWithoutTaskToToolsIsNotToldOfSkillsItCannotRead(t *testing.T) {
	e := newTurnEnv(t)
	src, _ := e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Claude)
	e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "write the quote"})
	if got := e.prompts(e.owner, cliworker.Claude); len(got) != 1 || got[0] != "write the quote" || len(src.asked) != 0 {
		t.Fatalf("prompts = %q, asked %v", got, src.asked)
	}
}

func TestTheIndexNeverReachesACLIsEnvironmentOrArguments(t *testing.T) {
	e := newToolsEnv(t)
	e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Claude)
	e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hi"})
	calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude))
	if len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
	for _, v := range append(calls[0].Args, calls[0].Env...) {
		if strings.Contains(v, "quote") || strings.Contains(v, "Quote") {
			t.Errorf("the skills index is in an argument or variable: %q", v)
		}
	}
}

func TestAResumedTurnThatFallsBackToAFreshSessionStillHasTheIndex(t *testing.T) {
	e := newToolsEnv(t)
	_, spy := e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "first"})
	e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "second"})
	spy.mu.Lock()
	defer spy.mu.Unlock()
	if len(spy.specs) != 2 {
		t.Fatalf("%d specs", len(spy.specs))
	}
	second := spy.specs[1]
	if !second.Resume || second.Prompt != "second" || second.FreshPrompt != skills.IndexPreamble+indexOne+"\nsecond" {
		t.Fatalf("second = resume %v, prompt %q, fresh %q", second.Resume, second.Prompt, second.FreshPrompt)
	}
}

func TestAnIndexIsNotMarkedToldWhenTheWorkerRefusesTheTurn(t *testing.T) {
	e := newToolsEnv(t)
	e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "first"})
	e.svc.guidance.SetSkillIndex(func(context.Context, int64, int64, int64) string { return indexTwo })
	sw := e.swappable()
	sw.use(startOutage{LocalWorker(e.worker)})
	if code, _, _ := e.post(conv, "/cli/turn", turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "second"}); code == 200 {
		t.Fatal("the refused turn was accepted")
	}
	sw.use(LocalWorker(e.worker))
	e.turn(conv, turnBody{Turn: "t3", CLI: "claude", Model: "default", Prompt: "third"})
	prompts := e.prompts(e.owner, cliworker.Claude)
	if len(prompts) != 2 || prompts[1] != skills.IndexPreamble+indexTwo+"\nthird" {
		t.Fatalf("prompts = %q", prompts)
	}
}

func TestAHandedOffSessionOnAnotherAccountIsToldTheIndex(t *testing.T) {
	e := newToolsEnv(t)
	e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Grok)
	history := []historyEntry{{Role: "user", Text: "remember zup"}, {Role: "assistant", Text: "ok: zup"}}
	e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: "grok", Model: "default", Prompt: "what was it?", History: history})
	got := e.prompts(e.owner, cliworker.Grok)
	if len(got) != 1 || !strings.HasPrefix(got[0], skills.IndexPreamble+indexOne) || !strings.Contains(got[0], "user: remember zup") {
		t.Fatalf("prompts = %q", got)
	}
}

func TestAVeryLongPromptStillStartsWithTheIndex(t *testing.T) {
	e := newToolsEnv(t)
	_, spy := e.withSkills(map[int64]string{e.owner.id: indexTwo})
	e.owner.connect(cliworker.Claude)
	long := strings.Repeat("x", 100<<10) + "the end"
	e.turn(e.conversation(e.owner), turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: long})
	spy.mu.Lock()
	defer spy.mu.Unlock()
	prompt := spy.specs[0].Prompt
	if len(prompt) > maxPromptBytes || !strings.HasPrefix(prompt, skills.IndexPreamble+indexTwo) || !strings.HasSuffix(prompt, "the end") {
		t.Fatalf("a prompt of %d bytes, starting %q", len(prompt), prompt[:40])
	}
}

type mute struct{ Worker }

func (m mute) StartTurn(spec cliworker.TurnSpec) (Turn, bool, error) {
	return &mutedTurn{spec: spec}, false, nil
}

type mutedTurn struct{ spec cliworker.TurnSpec }

func (m *mutedTurn) Spec() cliworker.TurnSpec { return m.spec }
func (m *mutedTurn) Over() bool               { return true }
func (m *mutedTurn) Wait(_ context.Context, after int) ([]cliworker.Event, bool, error) {
	if after >= 1 {
		return nil, true, nil
	}
	return []cliworker.Event{{Seq: 1, Type: cliworker.EventDone, Status: cliworker.StatusFailed, Text: "the CLI did not start"}}, true, nil
}

func TestAResumedSessionIsToldAgainWhenItNeverReportedItself(t *testing.T) {
	e := newToolsEnv(t)
	e.withSkills(map[int64]string{e.owner.id: indexOne})
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "first"})
	e.svc.guidance.SetSkillIndex(func(context.Context, int64, int64, int64) string { return indexTwo })
	sw := e.swappable()
	sw.use(mute{LocalWorker(e.worker)})
	e.post(conv, "/cli/turn", turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "second"})
	sw.use(LocalWorker(e.worker))
	e.turn(conv, turnBody{Turn: "t3", CLI: "claude", Model: "default", Prompt: "third"})
	prompts := e.prompts(e.owner, cliworker.Claude)
	if len(prompts) != 2 || prompts[1] != skills.IndexPreamble+indexTwo+"\nthird" {
		t.Fatalf("prompts = %q", prompts)
	}
}
