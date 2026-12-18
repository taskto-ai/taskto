package cliworker

import (
	"encoding/json"
	"os"
	"reflect"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliowner"
)

const agyModel = "gemini-4-hydrogen-medium"
const agySession = "9ec58bfd-4d67-4f5e-83a5-9d907e9c6b1f"

func agyFixture(t *testing.T, name string) string {
	t.Helper()
	data, err := os.ReadFile("testdata/antigravity-" + name)
	if err != nil {
		t.Fatal(err)
	}
	return string(data)
}

func agyTestAccount(t *testing.T) (AntigravityAccount, TurnSpec) {
	t.Helper()
	s := TurnSpec{ID: "turn", User: 1, Identity: strings.Repeat("a", 32), CLI: Antigravity, Conversation: 1,
		Prompt: "Reply with exactly the word: apple. Nothing else.", Permissions: AllowAll}
	a, err := NewAntigravityAccount(s.Account(), s.Slot, Layout{Root: t.TempDir()}.Home(1))
	if err != nil {
		t.Fatal(err)
	}
	return a, s
}

func TestAntigravityIsAContainerCLIAndNeverOnAPairedComputer(t *testing.T) {
	_, s := agyTestAccount(t)
	s.Session = ""
	if !Antigravity.Valid() || !Antigravity.Runs() || !slices.Contains(Binaries, Antigravity) || s.check() != nil {
		t.Fatal("Antigravity doesn't run on a server's worker")
	}
	if slices.Contains(CLIs, Antigravity) || Antigravity.OnComputer() || !Antigravity.NeedsContainer() {
		t.Fatal("Antigravity is offered where each person isn't a Unix user of their own")
	}
	node := NodeTurnSpec{CLI: Antigravity, ID: s.ID, User: s.User, Identity: s.Identity, Conversation: 1, Prompt: s.Prompt, Permissions: AllowAll, TTLMillis: 1000}
	if node.Check() == nil {
		t.Fatal("paired turn admitted")
	}
	health := NodeHealth{Version: "1", Protocol: 1, OS: "linux", Arch: "amd64", Boot: "boot", CLIs: map[CLI]NodeCLI{Antigravity: {Found: true}}}
	if health.Check() == nil {
		t.Fatal("paired worker advertised Antigravity")
	}
}

func TestAntigravityPersonalLogin(t *testing.T) {
	_, s := agyTestAccount(t)
	layout := Layout{Root: t.TempDir()}
	first, err := NewAntigravityAccount(s.Account(), "", layout.Home(1))
	if err != nil {
		t.Fatal(err)
	}
	second, err := NewAntigravityAccount(s.Account(), "2", layout.Home(1))
	if err != nil {
		t.Fatal(err)
	}
	other, err := NewAntigravityAccount(cliowner.Account{User: 2, Identity: strings.Repeat("b", 32)}, "", layout.Home(2))
	if err != nil {
		t.Fatal(err)
	}
	if first.home == second.home || first.home == other.home || second.home == other.home {
		t.Fatal("shared home")
	}
	for _, slot := range []Slot{"s1", "s9", "../", "1"} {
		if _, err := NewAntigravityAccount(s.Account(), slot, layout.Home(1)); err == nil {
			t.Fatal("accepted", slot)
		}
	}
	if _, err := NewAntigravityAccount(cliowner.Account{}, "", layout.Home(1)); err == nil {
		t.Fatal("no account")
	}
	for op, want := range map[string]string{"login": "acp --login", "status": "login --status", "logout": "logout", "usage": "usage --json", "models": "models"} {
		cmd, err := first.Command(op)
		if err != nil || cmd.Home != first.home || strings.Join(cmd.Args, " ") != want || len(cmd.Stdin) != 0 {
			t.Fatalf("%s: %+v %v", op, cmd, err)
		}
	}
	if _, err := first.Command("login --no-browser"); err == nil {
		t.Fatal("arbitrary arguments accepted")
	}
	for _, code := range []string{"", "a\nb", "--status", "https://example.org/", strings.Repeat("a", 513)} {
		if data, err := AntigravityLoginInput(code); err == nil || len(data) > 0 {
			t.Fatal("unsafe code accepted")
		}
	}
	if data, err := AntigravityLoginInput(" abc123 "); err != nil || string(data) != "abc123\n" {
		t.Fatal("code was not one line")
	}
	for _, exit := range []int{-1, 0, 1, 2} {
		status, err := AntigravityLoginStatus(exit)
		if (err == nil) != (exit == 0 || exit == 1) || status.LoggedIn != (exit == 0) || status.Method != "" {
			t.Fatalf("status %d: %+v %v", exit, status, err)
		}
	}
}

func TestAntigravityOwnerConsentAndPinnedModel(t *testing.T) {
	a, s := agyTestAccount(t)
	models := agyFixture(t, "models.txt")
	s.Model = agyModel
	s.Prompt = "/usage\n\"}\n{\"event\":\"user\"}"
	s.Resume, s.Session = true, agySession
	turn, err := a.planTurn(s, strings.NewReader(models))
	if err != nil {
		t.Fatal(err)
	}
	if !slices.Equal(turn.Args, []string{"--input-format", "stream-json", "--output-format", "stream-json", "--disable-slash-commands", "--settings", `{"agentMode":"","toolPermission":"request-review","useG1Credits":false}`, "--model", agyModel, "--conversation", agySession}) ||
		turn.Home != a.home || strings.Count(string(turn.Stdin), "\n") != 1 {
		t.Fatalf("turn: %+v", turn)
	}
	var prompt struct {
		Event   string
		Message struct{ Content string }
	}
	if json.Unmarshal(turn.Stdin, &prompt) != nil || prompt.Event != "user" || prompt.Message.Content != s.Prompt {
		t.Fatal("prompt was changed")
	}
	for name, change := range map[string]func(*TurnSpec){
		"ask":          func(s *TurnSpec) { s.Permissions = Ask },
		"default":      func(s *TurnSpec) { s.Permissions = "" },
		"user":         func(s *TurnSpec) { s.User++ },
		"identity":     func(s *TurnSpec) { s.Identity = strings.Repeat("b", 32) },
		"slot":         func(s *TurnSpec) { s.Slot = "2" },
		"shared":       func(s *TurnSpec) { s.Slot = "s1"; s.Proxy = &Proxy{} },
		"model":        func(s *TurnSpec) { s.Model = "does-not-exist-model" },
		"tools":        func(s *TurnSpec) { s.Tools = &Tools{} },
		"resume":       func(s *TurnSpec) { s.Session = "" },
		"session":      func(s *TurnSpec) { s.Resume = false },
		"option":       func(s *TurnSpec) { s.Session = "--continue" },
		"cli":          func(s *TurnSpec) { s.CLI = Claude },
		"conversation": func(s *TurnSpec) { s.Conversation = 0 },
	} {
		bad := s
		change(&bad)
		if _, err := a.planTurn(bad, strings.NewReader(models)); err == nil {
			t.Errorf("accepted %s", name)
		}
	}
	for _, text := range []string{"", models + models, models + "--continue flag", models + strings.Repeat("x", NodeMaxSmallReply)} {
		if _, err := a.planTurn(s, strings.NewReader(text)); err == nil {
			t.Fatal("accepted invalid model list")
		}
	}
}

func TestAntigravityDocumentedStreams(t *testing.T) {
	a, s := agyTestAccount(t)
	turn, err := a.planTurn(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	if slices.Contains(turn.Args, "--continue") || slices.Contains(turn.Args, "--conversation") {
		t.Fatal("new session would resume another conversation")
	}
	if turn.directory != a.dirs.Conversation(s.Conversation) {
		t.Fatal("wrong directory")
	}
	turn.directory = "/home/user/project"
	events, err := turn.Read(strings.NewReader(agyFixture(t, "chunked.jsonl")), 0)
	if err != nil || len(events) != 5 || events[0].Session != agySession || events[1].Text != "apple" || events[2].Text != "\n" ||
		events[3].Type != EventUsage || !reflect.DeepEqual(*events[3].Tokens, Tokens{Input: 30384, Output: 4, CacheRead: Count(0)}) ||
		events[4].Status != StatusOK || events[4].Text != "apple\n" {
		t.Fatalf("%+v %v", events, err)
	}
	events, err = turn.Read(strings.NewReader(agyFixture(t, "turn.jsonl")), 0)
	if err != nil || len(events) != 4 || events[1].Text != events[3].Text || !reflect.DeepEqual(*events[2].Tokens, Tokens{Input: 10418, Output: 589, CacheRead: Count(8113)}) {
		t.Fatalf("%+v %v", events, err)
	}
	s.Resume, s.Session = true, agySession
	resumed, err := a.planTurn(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	resumed.directory = turn.directory
	events, err = resumed.Read(strings.NewReader(agyFixture(t, "chunked.jsonl")), 0)
	if err != nil || len(events) != 4 || events[3].Status != StatusOK {
		t.Fatalf("counted cumulative usage twice: %+v %v", events, err)
	}
	if _, err := resumed.Read(strings.NewReader(agyFixture(t, "turn.jsonl")), 0); err == nil {
		t.Fatal("resumed an unrelated session")
	}
}

func TestAntigravityRejectsAmbiguousOrPartialOutput(t *testing.T) {
	a, s := agyTestAccount(t)
	turn, err := a.planTurn(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn.directory = "/home/user/project"
	raw := agyFixture(t, "chunked.jsonl")
	for _, status := range []string{"ERROR", "INVALID", "RUNNING", "WAITING", "CANCELED", "INTERRUPTED"} {
		events, err := turn.Read(strings.NewReader(strings.Replace(raw, "SUCCESS", status, 1)), 1)
		if status == "CANCELED" || status == "INTERRUPTED" {
			if err != nil || len(events) != 1 || events[0].Status != StatusStopped {
				t.Errorf("%s: %+v %v", status, events, err)
			}
		} else if err == nil || len(events) != 0 {
			t.Errorf("accepted %s", status)
		}
	}
	if _, err := turn.Read(strings.NewReader(raw), 1); err == nil {
		t.Fatal("nonzero exit")
	}
	lines := strings.SplitAfter(raw, "\n")
	for name, text := range map[string]string{
		"empty":            "",
		"wrong directory":  strings.Replace(raw, "/home/user/project", "/home/user", 1),
		"missing init":     raw[len(lines[0]):],
		"unequal sessions": strings.Replace(raw, agySession, "different", 1),
		"duplicate init":   lines[0] + raw,
		"truncated":        strings.Join(lines[:4], ""),
		"second turn":      raw + lines[4],
		"trailing data":    raw + "x",
		"unknown event":    strings.Replace(raw, "step_update", "other", 1),
		"wrong mode":       strings.Replace(raw, "request-review", "always-proceed", 1),
		"wrong model":      strings.Replace(raw, `"cwd":`, `"model":"`+agyModel+`","cwd":`, 1),
		"duplicate status": strings.Replace(raw, `"status":`, `"status":"ERROR","status":`, 1),
		"result error":     strings.Replace(raw, `"status":`, `"error":"private diagnostic","status":`, 1),
		"usage":            strings.ReplaceAll(raw, "30388", "30387"),
		"oversize":         strings.Repeat(" ", NodeMaxEventsReply) + raw,
	} {
		if events, err := turn.Read(strings.NewReader(text), 0); err == nil || len(events) != 0 || strings.Contains(err.Error(), "private diagnostic") {
			t.Errorf("%s: %+v %v", name, events, err)
		}
	}
}

func TestAntigravityRejectsSecondPromptStep(t *testing.T) {
	a, s := agyTestAccount(t)
	turn, err := a.planTurn(s, nil)
	if err != nil {
		t.Fatal(err)
	}
	turn.directory = "/home/user/project"
	lines := strings.SplitAfter(agyFixture(t, "chunked.jsonl"), "\n")
	prompt := lines[1]
	second := strings.Replace(prompt, `"step_index":0`, `"step_index":7`, 1)
	if second == prompt {
		t.Fatal("fixture changed")
	}
	again := strings.Join(append(append([]string{}, lines[:2]...), append([]string{second}, lines[2:]...)...), "")
	if events, err := turn.Read(strings.NewReader(again), 0); err == nil || len(events) != 0 {
		t.Fatalf("two prompts passed: %+v", events)
	}
	same := strings.Join(append(append([]string{}, lines[:2]...), append([]string{prompt}, lines[2:]...)...), "")
	if _, err := turn.Read(strings.NewReader(same), 0); err != nil {
		t.Fatalf("update of one prompt step: %v", err)
	}
}

func TestAntigravityToolMetadataOnly(t *testing.T) {
	raw := []byte(`{"event":"step_update","step_update":{"conversation_id":"edb1c8c1-50ba-4f3f-87eb-412d0e9d47c3","step_index":4,"state":"DONE","step_type":"tool","tool_name":"run_command","duration_seconds":0.07,"tool_info":{"name":"run_command","parameters":{"CommandLine":"echo hello_headless_demo"},"output":"hello_headless_demo\r\n"}}}`)
	var e agyEvent
	if err := decodeStrictBytes(raw, &e); err != nil {
		t.Fatal(err)
	}
	got, err := e.Step.event()
	if err != nil || got.Type != EventTool || got.Tool == nil || got.Tool.Name != "run_command" || got.Tool.ID != "4" || got.Tool.Status != "completed" || got.Tool.Input != "" || got.Tool.Output != "" {
		t.Fatalf("tool metadata: %+v %v", got.Tool, err)
	}
}
