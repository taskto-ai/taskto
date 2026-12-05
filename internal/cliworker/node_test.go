//go:build unix

package cliworker_test

import (
	"encoding/json"
	"errors"
	"fmt"
	"os"
	"path/filepath"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliowner"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

type nodeHarness struct {
	w     *cliworker.Worker
	state string
	work  string
	fakes map[string]string
	mode  cliworker.NodeMode
}

func newNode(t *testing.T, tune func(*cliworker.NodeMode, *cliworker.Config)) *nodeHarness {
	t.Helper()
	return newNodeAt(t, t.TempDir(), t.TempDir(), tune)
}

func newNodeAt(t *testing.T, state, work string, tune func(*cliworker.NodeMode, *cliworker.Config)) *nodeHarness {
	t.Helper()
	h := &nodeHarness{state: state, work: work, fakes: clitest.Install(t, t.TempDir())}
	h.mode = cliworker.NodeMode{StateDir: state, WorkDir: work}
	cfg := cliworker.Config{Bins: map[cliworker.CLI]string{}, Path: "/usr/bin:/bin", StopGrace: 2 * time.Second}
	for name, path := range h.fakes {
		cfg.Bins[cliworker.CLI(name)] = path
	}
	if tune != nil {
		tune(&h.mode, &cfg)
	}
	cfg.Node = &h.mode
	w, err := cliworker.New(cfg)
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(w.Close)
	h.w = w
	return h
}

func (h *nodeHarness) dirs(t *testing.T, user int64, cli cliworker.CLI, s clitest.Scenario) cliworker.Dirs {
	t.Helper()
	dirs, err := h.w.LayoutForTest().Ensure(h.w.NodeHomeForTest(user))
	if err != nil {
		t.Fatal(err)
	}
	clitest.SignIn(t, string(cli), dirs.Config(cli))
	clitest.WriteScenario(t, dirs.Config(cli), s)
	return dirs
}

func nspec(id string, user int64, cli cliworker.CLI, prompt string) cliworker.NodeTurnSpec {
	s := cliworker.NodeTurnSpec{ID: id, User: user, Identity: cliworker.IdentityForTest(user), CLI: cli, Conversation: 7, Prompt: prompt, TTLMillis: 60000}
	if cli != cliworker.Codex {
		s.Session = fmt.Sprintf("00000000-0000-4000-8000-%012d", user*1000+int64(len(id)))
	}
	return s
}

func nacct(user int64) cliowner.Account {
	return cliowner.Account{User: user, Identity: cliworker.IdentityForTest(user)}
}

func (h *nodeHarness) start(t *testing.T, s cliworker.NodeTurnSpec) *cliworker.Turn {
	t.Helper()
	attached, err := h.w.StartNode(s)
	if err != nil || attached {
		t.Fatalf("StartNode = %v, %v", attached, err)
	}
	turn, err := h.w.NodeTurnOf(nacct(s.User), s.ID)
	if err != nil {
		t.Fatal(err)
	}
	return turn
}

func (h *nodeHarness) run(t *testing.T, s cliworker.NodeTurnSpec) []cliworker.Event {
	t.Helper()
	return waitDone(t, h.start(t, s), 30*time.Second)
}

func (h *nodeHarness) pairing(t *testing.T) string {
	t.Helper()
	b, err := os.ReadFile(filepath.Join(h.state, "pairing-id"))
	if err != nil {
		t.Fatal(err)
	}
	return string(b)
}

func realPath(t *testing.T, p string) string {
	t.Helper()
	r, err := filepath.EvalSymlinks(p)
	if err != nil {
		t.Fatal(err)
	}
	return r
}

func nodeQuestion(t *testing.T, h *nodeHarness, user int64) cliworker.PermissionRequest {
	t.Helper()
	deadline := time.Now().Add(20 * time.Second)
	for time.Now().Before(deadline) {
		qs, err := h.w.NodeQuestions(nacct(user), 7)
		if err != nil {
			t.Fatal(err)
		}
		if len(qs) > 0 {
			return qs[0]
		}
		time.Sleep(20 * time.Millisecond)
	}
	t.Fatal("no permission question came")
	return cliworker.PermissionRequest{}
}

func TestNodeTurnRunsInThePairingsFolderAndKeepsTheDescriptorFromTheCLI(t *testing.T) {
	work := t.TempDir()
	one, two := newNodeAt(t, t.TempDir(), work, nil), newNodeAt(t, t.TempDir(), work, nil)
	var dirs []string
	for _, h := range []*nodeHarness{one, two} {
		d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{Probes: []string{"dirfds"}})
		events := h.run(t, nspec("turn", 1, cliworker.Claude, "hi"))
		done := last(events)
		if done.Status != cliworker.StatusOK || strings.TrimSpace(probeResult(done.Text, "dirfds")) != "ok" {
			t.Fatalf("done = %+v", done)
		}
		calls := clitest.Calls(t, d.Config(cliworker.Claude))
		if len(calls) != 1 {
			t.Fatalf("calls = %d", len(calls))
		}
		want := filepath.Join(realPath(t, work), h.pairing(t), "c7")
		if realPath(t, calls[0].Dir) != want {
			t.Errorf("working directory = %q, want %q", calls[0].Dir, want)
		}
		dirs = append(dirs, calls[0].Dir)
		if strings.Contains(done.Text, h.pairing(t)) {
			t.Errorf("the pairing id reached the turn's events")
		}
		turn, _ := h.w.NodeTurnOf(nacct(1), "turn")
		if !workClosesSoon(turn) {
			t.Errorf("the held folder stayed open after the turn")
		}
	}
	if dirs[0] == dirs[1] {
		t.Fatalf("two pairings of one folder share %q", dirs[0])
	}
}

func workClosesSoon(turn *cliworker.Turn) bool {
	deadline := time.Now().Add(5 * time.Second)
	for !turn.WorkClosedForTest() {
		if time.Now().After(deadline) {
			return false
		}
		time.Sleep(time.Millisecond)
	}
	return true
}

func TestNodeBindsTheFirstAccountThatPassesAdmission(t *testing.T) {
	h := newNode(t, func(_ *cliworker.NodeMode, c *cliworker.Config) { delete(c.Bins, cliworker.Codex) })
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	if _, err := h.w.StartNode(nspec("b", 2, cliworker.Codex, "x")); !errors.Is(err, cliworker.ErrUnavailable) {
		t.Fatalf("a missing CLI: %v", err)
	}
	h.run(t, nspec("c", 1, cliworker.Claude, "mine"))
	if _, err := h.w.StartNode(nspec("g", 2, cliworker.Codex, "x")); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("a second account asking for a missing CLI: %v", err)
	}
	if _, err := h.w.StartNode(nspec("d", 2, cliworker.Claude, "theirs")); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("a second account: %v", err)
	}
	wrongNumber := nspec("e", 2, cliworker.Claude, "theirs")
	wrongNumber.Identity = cliworker.IdentityForTest(1)
	if _, err := h.w.StartNode(wrongNumber); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("the paired identity under another user number: %v", err)
	}
	wrongIdentity := nspec("f", 1, cliworker.Claude, "theirs")
	wrongIdentity.Identity = cliworker.IdentityForTest(2)
	if _, err := h.w.StartNode(wrongIdentity); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("another identity under the paired user number: %v", err)
	}
	if calls := clitest.Calls(t, h.dirsOf(t, 1).Config(cliworker.Claude)); len(calls) != 1 {
		t.Fatalf("calls = %d", len(calls))
	}
}

func (h *nodeHarness) dirsOf(t *testing.T, user int64) cliworker.Dirs {
	t.Helper()
	return h.w.LayoutForTest().Home(h.w.NodeHomeForTest(user))
}

func TestNodeFailedAdmissionLeavesTheNodeUnpaired(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	h.dirs(t, 2, cliworker.Claude, clitest.Scenario{})
	if err := os.WriteFile(filepath.Join(h.work, h.pairing(t)), []byte("not a folder"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := h.w.StartNode(nspec("a", 2, cliworker.Claude, "x")); err == nil {
		t.Fatal("a turn started with no folder")
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused first start paired the node: %v", err)
	}
	if err := os.Remove(filepath.Join(h.work, h.pairing(t))); err != nil {
		t.Fatal(err)
	}
	h.run(t, nspec("b", 1, cliworker.Claude, "mine"))
}

func TestNodeRefusedStartAfterAdmissionLeavesTheNodeUnpaired(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 2, cliworker.Claude, clitest.Scenario{})
	h.w.SetAllocateHookForTest(func() error { return errors.New("disk") })
	if _, err := h.w.StartNode(nspec("a", 1, cliworker.Claude, "x")); err == nil {
		t.Fatal("a turn started although its account could not be made")
	}
	h.w.SetAllocateHookForTest(nil)
	if _, err := os.Stat(filepath.Join(h.state, "identity")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused first start paired the node: %v", err)
	}
	h.run(t, nspec("b", 2, cliworker.Claude, "mine"))
}

func TestNodeOpenCodeNeverRunsOnAPairedComputer(t *testing.T) {
	h := newNode(t, func(_ *cliworker.NodeMode, c *cliworker.Config) {
		c.Bins[cliworker.OpenCode] = c.Bins[cliworker.Claude]
	})
	spec := nspec("a", 1, cliworker.OpenCode, "x")
	spec.Session = ""
	if err := spec.Check(); err == nil || !strings.Contains(err.Error(), "does not run on a paired computer") {
		t.Fatalf("Check = %v", err)
	}
	if _, err := h.w.StartNode(spec); err == nil {
		t.Fatal("OpenCode ran on a paired computer")
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a refused OpenCode start paired the node: %v", err)
	}
}

func TestNodeReadsSeeOnlyThePairedAccountsTurns(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	if turns, err := h.w.NodeTurnList(nacct(1)); err != nil || len(turns) != 0 {
		t.Fatalf("an unpaired node lists %v, %v", turns, err)
	}
	h.run(t, nspec("mine", 1, cliworker.Claude, "x"))
	if _, err := h.w.NodeTurnOf(nacct(1), "mine"); err != nil {
		t.Fatal(err)
	}
	for _, other := range []cliowner.Account{nacct(2), {User: 1, Identity: cliworker.IdentityForTest(2)}} {
		if _, err := h.w.NodeTurnOf(other, "mine"); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%+v reads the turn: %v", other, err)
		}
		if _, err := h.w.NodeTurnList(other); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%+v lists turns: %v", other, err)
		}
		if _, err := h.w.NodeQuestions(other, 7); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%+v lists questions: %v", other, err)
		}
		if err := h.w.NodeAnswerQuestion(other, 7, "x", true); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%+v answers: %v", other, err)
		}
		if _, err := h.w.StopNode(other, "mine"); !errors.Is(err, cliworker.ErrUnknownAccount) {
			t.Errorf("%+v stops: %v", other, err)
		}
	}
	if err := h.w.NodeAnswerQuestion(nacct(1), 7, "nothing", true); !errors.Is(err, cliworker.ErrNoPermission) {
		t.Errorf("an answer to nothing: %v", err)
	}
}

func TestNodeWorkerRefusesTheOtherStartPathsAndPrivilege(t *testing.T) {
	h := newNode(t, nil)
	if _, _, err := h.w.Start(spec("a", 1, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrNotNode) {
		t.Fatalf("the container start on a node worker: %v", err)
	}
	plain := newHarness(t, nil)
	if _, err := plain.w.StartNode(nspec("a", 1, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrNotNode) {
		t.Fatalf("a node start on a container worker: %v", err)
	}
	bad := nspec("b", 1, cliworker.Claude, "x")
	bad.Slot = "s1"
	if _, err := h.w.StartNode(bad); err == nil {
		t.Fatal("a shared slot ran on a node")
	}
	bad = nspec("c", 1, cliworker.Claude, "x")
	bad.TTLMillis = 0
	if _, err := h.w.StartNode(bad); err == nil {
		t.Fatal("a turn with no time to live ran")
	}
	for name, tune := range map[string]func(*cliworker.NodeMode, *cliworker.Config){
		"privileged": func(_ *cliworker.NodeMode, c *cliworker.Config) { c.UnsafePrivileged = true },
		"isolated":   func(_ *cliworker.NodeMode, c *cliworker.Config) { c.Isolation = &cliworker.Isolation{} },
		"relative":   func(m *cliworker.NodeMode, _ *cliworker.Config) { m.StateDir = "state" },
	} {
		cfg := cliworker.Config{Bins: map[cliworker.CLI]string{}}
		mode := cliworker.NodeMode{StateDir: t.TempDir(), WorkDir: t.TempDir()}
		tune(&mode, &cfg)
		cfg.Node = &mode
		w, err := cliworker.New(cfg)
		if err == nil {
			w.Close()
			t.Errorf("%s: a paired computer's worker started", name)
		} else if !strings.Contains(err.Error(), "paired computer's") {
			t.Errorf("%s: refused for another reason: %v", name, err)
		}
	}
}

func TestNodeStateOwnsTheLockAndTheTurnLimit(t *testing.T) {
	h := newNode(t, func(_ *cliworker.NodeMode, c *cliworker.Config) {
		c.MaxTurns, c.MaxTurnsPerUser = 10, 10
		c.Layout = cliworker.Layout{Root: filepath.Join(t.TempDir(), "elsewhere")}
	})
	if h.w.LayoutForTest().Root != filepath.Join(h.state, "cli") {
		t.Fatalf("layout = %q", h.w.LayoutForTest().Root)
	}
	cfg := cliworker.Config{Bins: map[cliworker.CLI]string{}, Layout: cliworker.Layout{Root: filepath.Join(t.TempDir(), "other")}}
	cfg.Node = &cliworker.NodeMode{StateDir: h.state, WorkDir: t.TempDir()}
	if w, err := cliworker.New(cfg); err == nil {
		w.Close()
		t.Fatal("two workers share one state folder")
	}
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	long := func(i int) *cliworker.Turn {
		s := nspec(fmt.Sprintf("long%d", i), 1, cliworker.Claude, "x")
		s.Conversation = int64(10 + i)
		s.Session = fmt.Sprintf("00000000-0000-4000-8000-%012d", 5000+i)
		return h.start(t, s)
	}
	for i := range 3 {
		long(i)
	}
	deadline := time.Now().Add(20 * time.Second)
	for len(clitest.Calls(t, d.Config(cliworker.Claude))) < 3 {
		if time.Now().After(deadline) {
			t.Fatal("the first three turns did not all start")
		}
		time.Sleep(20 * time.Millisecond)
	}
	fourth := long(3)
	for {
		events, _, _ := fourth.Events(0)
		if len(events) > 0 && events[0].Type == cliworker.EventNotice && strings.Contains(events[0].Text, "waiting") {
			break
		}
		if time.Now().After(deadline) {
			t.Fatalf("the fourth turn did not wait: %+v", events)
		}
		time.Sleep(20 * time.Millisecond)
	}
}

func TestNodeAllowAllNeedsTheOwnersOptIn(t *testing.T) {
	touch := &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "touch proof.txt"}}
	cases := []struct {
		name        string
		optIn       bool
		permissions cliworker.Permissions
		asks        bool
	}{
		{"not opted in", false, cliworker.AllowAll, true},
		{"opted in", true, cliworker.AllowAll, false},
		{"opted in but asked", true, cliworker.Ask, true},
	}
	for _, c := range cases {
		t.Run(c.name, func(t *testing.T) {
			h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) { m.AllowUnprompted = c.optIn })
			h.dirs(t, 1, cliworker.Codex, clitest.Scenario{Tool: touch})
			s := nspec("t", 1, cliworker.Codex, "go")
			s.Permissions = c.permissions
			turn := h.start(t, s)
			if c.asks {
				q := nodeQuestion(t, h, 1)
				if err := h.w.NodeAnswerQuestion(nacct(1), 7, q.ID, true); err != nil {
					t.Fatal(err)
				}
			}
			events := waitDone(t, turn, 30*time.Second)
			if done := last(events); toolOutcome(done.Text) != "ran" {
				t.Fatalf("done = %+v", done)
			}
			notice := events[0].Type == cliworker.EventNotice && strings.Contains(events[0].Text, "asks before it acts")
			if notice != (c.asks && c.permissions == cliworker.AllowAll) {
				t.Errorf("notice = %v, events %+v", notice, events)
			}
		})
	}
}

func TestNodeAnswersTasktoToolsAtOnceAndAsksTheRest(t *testing.T) {
	type call struct {
		cli   cliworker.CLI
		tool  clitest.ToolUse
		asked bool
	}
	read := map[string]any{"id": 1}
	cases := map[string]call{
		"claude taskto tool":          {cliworker.Claude, clitest.ToolUse{Name: "mcp__taskto__read_doc", Input: read}, false},
		"codex taskto tool":           {cliworker.Codex, clitest.ToolUse{Name: "mcp__taskto__update_doc", Input: read}, false},
		"claude lookalike server":     {cliworker.Claude, clitest.ToolUse{Name: "mcp__taskto2__read_doc", Input: read}, true},
		"claude other server":         {cliworker.Claude, clitest.ToolUse{Name: "mcp__other__read_doc", Input: read}, true},
		"grok taskto tool":            {cliworker.Grok, clitest.ToolUse{Name: "taskto__read_doc", Input: read}, false},
		"grok wrapped taskto":         {cliworker.Grok, clitest.ToolUse{Name: "use_tool", Input: map[string]any{"tool_name": "taskto__read_doc", "tool_input": read}}, false},
		"grok wrapped other":          {cliworker.Grok, clitest.ToolUse{Name: "use_tool", Input: map[string]any{"tool_name": "other__read_doc", "tool_input": read}}, true},
		"grok wrapped with extra":     {cliworker.Grok, clitest.ToolUse{Name: "use_tool", Input: map[string]any{"tool_name": "taskto__read_doc", "tool_input": read, "extra": 1}}, true},
		"grok claude's name":          {cliworker.Grok, clitest.ToolUse{Name: "mcp__taskto__read_doc", Input: read}, true},
		"claude grok's name":          {cliworker.Claude, clitest.ToolUse{Name: "taskto__read_doc", Input: read}, true},
		"grok search tool":            {cliworker.Grok, clitest.ToolUse{Name: "search_tool", Input: read}, false},
		"grok wrapped without a tool": {cliworker.Grok, clitest.ToolUse{Name: "use_tool", Input: map[string]any{"tool_name": "taskto__", "tool_input": read}}, true},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			h := relayNode(t, &fakeRelay{})
			h.dirs(t, 1, c.cli, clitest.Scenario{Tool: &clitest.ToolUse{Name: c.tool.Name, Input: c.tool.Input}})
			turn := h.start(t, tokenSpec("t", 1, c.cli, serverTurnToken()))
			if c.asked {
				q := nodeQuestion(t, h, 1)
				if err := h.w.NodeAnswerQuestion(nacct(1), 7, q.ID, false); err != nil {
					t.Fatal(err)
				}
			}
			done := last(waitDone(t, turn, 30*time.Second))
			outcome := toolOutcome(done.Text)
			if c.asked && !strings.HasPrefix(outcome, "denied") || !c.asked && outcome != "ran" {
				t.Fatalf("outcome = %q, done %+v", outcome, done)
			}
			if !c.asked {
				if qs, _ := h.w.NodeQuestions(nacct(1), 7); len(qs) != 0 {
					t.Fatalf("a question was asked: %+v", qs)
				}
			}
		})
	}
}

func TestATurnWithNoRelayAsksEvenForATasktoToolName(t *testing.T) {
	for _, c := range []struct {
		cli  cliworker.CLI
		tool clitest.ToolUse
	}{
		{cliworker.Claude, clitest.ToolUse{Name: "mcp__taskto__update_doc", Input: map[string]any{"id": 1}}},
		{cliworker.Grok, clitest.ToolUse{Name: "taskto__update_doc", Input: map[string]any{"id": 1}}},
	} {
		h := relayNode(t, &fakeRelay{})
		h.dirs(t, 1, c.cli, clitest.Scenario{Tool: &c.tool})
		turn := h.start(t, nspec("t", 1, c.cli, "go"))
		q := nodeQuestion(t, h, 1)
		if err := h.w.NodeAnswerQuestion(nacct(1), 7, q.ID, false); err != nil {
			t.Fatal(err)
		}
		if outcome := toolOutcome(last(waitDone(t, turn, 30*time.Second)).Text); !strings.HasPrefix(outcome, "denied") {
			t.Fatalf("%s: outcome %q", c.cli, outcome)
		}
	}
}

func TestTasktoCallRecognizer(t *testing.T) {
	cases := []struct {
		cli   cliworker.CLI
		tool  string
		input string
		want  bool
	}{
		{cliworker.Claude, "mcp__taskto__read_doc", `{}`, true},
		{cliworker.Claude, "mcp__taskto__", `{}`, false},
		{cliworker.Claude, "mcp__taskto__Read", `{}`, false},
		{cliworker.Grok, "taskto__read_doc", `{}`, true},
		{cliworker.Grok, "use_tool", `{"tool_name":"taskto__read_doc","tool_input":{}}`, true},
		{cliworker.Grok, "use_tool", `{"tool_name":"taskto__read_doc","tool_name":"other__x","tool_input":{}}`, false},
		{cliworker.Grok, "use_tool", `{"tool_name":"taskto__read_doc","tool_input":{},"tool_input":{}}`, false},
		{cliworker.Grok, "use_tool", `{"tool_name":"taskto__read_doc"}`, false},
		{cliworker.Grok, "use_tool", `{"tool_name":"taskto__read_doc","tool_input":[]}`, false},
		{cliworker.Grok, "use_tool", `{"tool_name":"taskto__read_doc","tool_input":{},"x":1}`, false},
		{cliworker.Grok, "use_tool", `{"tool_name":"taskto__read_doc","Tool_Input":{}}`, false},
	}
	for _, c := range cases {
		if got := cliworker.TasktoCallForTest(c.cli, c.tool, json.RawMessage(c.input)); got != c.want {
			t.Errorf("%s %s %s = %v", c.cli, c.tool, c.input, got)
		}
	}
}

func TestNodeReadOnlyPolicyFollowsLinksAndTheWorkingDirectory(t *testing.T) {
	root := realPath(t, t.TempDir())
	outside := realPath(t, t.TempDir())
	for path, body := range map[string]string{filepath.Join(root, "x.txt"): "inside", filepath.Join(outside, "secret.txt"): "outside"} {
		if err := os.WriteFile(path, []byte(body), 0o600); err != nil {
			t.Fatal(err)
		}
	}
	if err := os.Mkdir(filepath.Join(root, "sub"), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(filepath.Join(outside, "secret.txt"), filepath.Join(root, "sub", "x.txt")); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(root, "out")); err != nil {
		t.Fatal(err)
	}
	cases := []struct {
		name  string
		tool  string
		input string
		want  bool
	}{
		{"a file inside", "Bash", `{"command":"cat x.txt"}`, true},
		{"a link out by name", "Bash", `{"command":"cat out/secret.txt"}`, false},
		{"a link out by the working directory", "Bash", `{"command":"cat x.txt","workdir":"sub"}`, false},
		{"a file inside the working directory", "Bash", `{"command":"ls","workdir":"sub"}`, true},
		{"a read tool through a link", "Read", `{"file_path":"` + filepath.Join(root, "sub", "x.txt") + `"}`, false},
		{"a read tool inside", "Read", `{"file_path":"` + filepath.Join(root, "x.txt") + `"}`, true},
		{"a recursive search that follows links", "Bash", `{"command":"grep -R inside ."}`, false},
		{"a search that follows links by name", "Bash", `{"command":"rg --follow inside"}`, false},
		{"a plain search", "Bash", `{"command":"grep inside x.txt"}`, true},
		{"a file that does not exist yet", "Bash", `{"command":"cat new.txt"}`, true},
		{"a new file behind a link", "Bash", `{"command":"cat out/new.txt"}`, false},
		{"a path under a file", "Bash", `{"command":"cat x.txt/y"}`, false},
		{"a parent step behind a link", "Bash", `{"command":"cat out/../x.txt"}`, false},
		{"an absolute parent step behind a link", "Read", `{"file_path":"` + root + "/out/../x.txt" + `"}`, false},
		{"a parent step in the working directory", "Bash", `{"command":"cat x.txt","workdir":"out/.."}`, false},
		{"a tree that follows links", "Bash", `{"command":"tree -l"}`, false},
		{"a plain tree", "Bash", `{"command":"tree sub"}`, true},
		{"a recursive diff", "Bash", `{"command":"diff -r sub x.txt"}`, false},
		{"a recursive diff by name", "Bash", `{"command":"diff --recursive sub x.txt"}`, false},
		{"a clustered recursive diff", "Bash", `{"command":"diff -ru sub x.txt"}`, false},
		{"a plain diff", "Bash", `{"command":"diff x.txt new.txt"}`, true},
		{"a long listing", "Bash", `{"command":"ls -l"}`, true},
	}
	for _, c := range cases {
		if got := cliworker.ReadOnlyResolvedForTest(c.tool, []byte(c.input), root); got != c.want {
			t.Errorf("%s: %v, want %v", c.name, got, c.want)
		}
	}
	for _, command := range []string{"grep -R inside .", "cat sub/x.txt", "cat out/secret.txt", "tree -l", "diff -r sub x.txt"} {
		if !cliworker.ReadOnlyForTest("Bash", json.RawMessage(`{"command":"`+command+`"}`), root) {
			t.Errorf("the container worker's policy changed for %q", command)
		}
	}
}

func TestNodeHookDeclinesAutoApprovalWhenTheFolderIsNoLongerTheHeldOne(t *testing.T) {
	cat := &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "cat note.txt"}}
	run := func(t *testing.T, swap string) (outcome string, asked bool) {
		h := newNode(t, nil)
		d := h.dirs(t, 1, cliworker.Codex, clitest.Scenario{Tool: cat, SleepMS: 1500})
		s := nspec("t", 1, cliworker.Codex, "go")
		turn := h.start(t, s)
		deadline := time.Now().Add(20 * time.Second)
		for len(clitest.Calls(t, d.Config(cliworker.Codex))) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("the CLI did not start")
			}
			time.Sleep(10 * time.Millisecond)
		}
		folder := filepath.Join(h.work, h.pairing(t), "c7")
		if swap != "" {
			if err := os.Rename(folder, folder+".held"); err != nil {
				t.Fatal(err)
			}
		}
		switch swap {
		case "a link":
			if err := os.Symlink(t.TempDir(), folder); err != nil {
				t.Fatal(err)
			}
		case "another folder":
			if err := os.Mkdir(folder, 0o700); err != nil {
				t.Fatal(err)
			}
		}
		if swap != "" {
			q := nodeQuestion(t, h, 1)
			asked = true
			if err := h.w.NodeAnswerQuestion(nacct(1), 7, q.ID, false); err != nil {
				t.Fatal(err)
			}
		}
		done := last(waitDone(t, turn, 30*time.Second))
		return toolOutcome(done.Text), asked
	}
	if outcome, asked := run(t, ""); outcome != "ran" || asked {
		t.Fatalf("an untouched folder: %q, asked %v", outcome, asked)
	}
	for _, swap := range []string{"a link", "another folder"} {
		if outcome, asked := run(t, swap); !strings.HasPrefix(outcome, "denied") || !asked {
			t.Fatalf("a folder swapped for %s: %q, asked %v", swap, outcome, asked)
		}
	}
}

func TestNodeHookDeclinesAReadThroughALinkOutOfTheHeldFolder(t *testing.T) {
	h := newNode(t, nil)
	outside := realPath(t, t.TempDir())
	if err := os.WriteFile(filepath.Join(outside, "secret.txt"), []byte("outside"), 0o600); err != nil {
		t.Fatal(err)
	}
	folder := filepath.Join(h.work, h.pairing(t), "c7")
	if err := os.MkdirAll(folder, 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.Symlink(outside, filepath.Join(folder, "out")); err != nil {
		t.Fatal(err)
	}
	cat := &clitest.ToolUse{Name: "Bash", Input: map[string]any{"command": "cat out/secret.txt"}}
	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{Tool: cat})
	turn := h.start(t, nspec("t", 1, cliworker.Codex, "go"))
	q := nodeQuestion(t, h, 1)
	if err := h.w.NodeAnswerQuestion(nacct(1), 7, q.ID, false); err != nil {
		t.Fatal(err)
	}
	if outcome := toolOutcome(last(waitDone(t, turn, 30*time.Second)).Text); !strings.HasPrefix(outcome, "denied") {
		t.Fatalf("a read through a link out of the folder: %q", outcome)
	}
}

func TestNodeMissingSessionUsesTheServersFallbackOnly(t *testing.T) {
	missing := "00000000-0000-4000-8000-00000000dead"
	fallback := "00000000-0000-4000-8000-00000000beef"
	t.Run("with a fallback", func(t *testing.T) {
		h := newNode(t, nil)
		d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
		s := nspec("t", 1, cliworker.Claude, "hi")
		s.Session, s.Resume, s.FreshPrompt, s.FallbackSession = missing, true, "the story so far, then: hi", fallback
		events := h.run(t, s)
		if done := last(events); done.Status != cliworker.StatusOK || done.Text != "echo: the story so far, then: hi" {
			t.Fatalf("done = %+v", done)
		}
		calls := clitest.Calls(t, d.Config(cliworker.Claude))
		if len(calls) != 2 || !strings.Contains(strings.Join(calls[1].Args, " "), "--session-id "+fallback) {
			t.Fatalf("calls = %+v", calls)
		}
		guard := cliworker.NewNodeEventGuard(cliworker.Claude, missing, fallback, time.Now)
		if _, err := guard.Page(0, cliworker.NodeEventsPage{Events: events, Done: true}); err != nil {
			t.Fatalf("the server's guard refuses the page: %v", err)
		}
	})
	t.Run("without a fallback", func(t *testing.T) {
		h := newNode(t, nil)
		d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
		s := nspec("t", 1, cliworker.Claude, "hi")
		s.Session, s.Resume, s.FreshPrompt = missing, true, "the story so far, then: hi"
		events := h.run(t, s)
		if done := last(events); done.Status != cliworker.StatusFailed {
			t.Fatalf("done = %+v", done)
		}
		if calls := clitest.Calls(t, d.Config(cliworker.Claude)); len(calls) != 1 {
			t.Fatalf("calls = %d", len(calls))
		}
	})
	t.Run("codex that reported a session first", func(t *testing.T) {
		h := newNode(t, nil)
		d := h.dirs(t, 1, cliworker.Codex, clitest.Scenario{ReportThenFail: true})
		s := nspec("t", 1, cliworker.Codex, "hi")
		s.Session, s.Resume, s.FreshPrompt = missing, true, "again: hi"
		events := h.run(t, s)
		if done := last(events); done.Status != cliworker.StatusFailed {
			t.Fatalf("done = %+v", done)
		}
		if calls := clitest.Calls(t, d.Config(cliworker.Codex)); len(calls) != 1 {
			t.Fatalf("calls = %d", len(calls))
		}
	})
	t.Run("codex with no session reported", func(t *testing.T) {
		h := newNode(t, nil)
		d := h.dirs(t, 1, cliworker.Codex, clitest.Scenario{})
		s := nspec("t", 1, cliworker.Codex, "hi")
		s.Session, s.Resume, s.FreshPrompt = missing, true, "again: hi"
		events := h.run(t, s)
		if done := last(events); done.Status != cliworker.StatusOK {
			t.Fatalf("done = %+v", done)
		}
		if calls := clitest.Calls(t, d.Config(cliworker.Codex)); len(calls) != 2 {
			t.Fatalf("calls = %d", len(calls))
		}
	})
}

func TestNodeEventsStayWithinWhatTheServerAccepts(t *testing.T) {
	t.Run("a long answer", func(t *testing.T) {
		h := newNode(t, nil)
		h.dirs(t, 1, cliworker.Claude, clitest.Scenario{Answer: strings.Repeat("a", 70_000)})
		events := h.run(t, nspec("t", 1, cliworker.Claude, "hi"))
		done := last(events)
		if done.Status != cliworker.StatusOK || len(done.Text) > 64<<10 {
			t.Fatalf("done = %d bytes, %s", len(done.Text), done.Status)
		}
		guard := cliworker.NewNodeEventGuard(cliworker.Claude, nspec("t", 1, cliworker.Claude, "").Session, "", time.Now)
		if _, err := guard.Page(0, cliworker.NodeEventsPage{Events: events, Done: true}); err != nil {
			t.Fatalf("the server's guard refuses the page: %v", err)
		}
	})
	t.Run("a flood of small events", func(t *testing.T) {
		h := newNode(t, nil)
		h.dirs(t, 1, cliworker.Codex, clitest.Scenario{ExtraUsageEvents: cliworker.NodeMaxTurnEvents + 100})
		events := h.run(t, nspec("t", 1, cliworker.Codex, "hi"))
		if len(events) > cliworker.NodeMaxTurnEvents || last(events).Type != cliworker.EventDone {
			t.Fatalf("%d events, last %+v", len(events), last(events))
		}
		for i, e := range events {
			if e.Seq != i+1 {
				t.Fatalf("event %d has seq %d", i, e.Seq)
			}
		}
	})
}

func TestNodeStopReapsAndRemembersStopsOfUnknownTurns(t *testing.T) {
	now := time.Date(2026, 12, 4, 9, 0, 0, 0, time.UTC)
	var clock atomic.Int64
	clock.Store(now.UnixNano())
	h := newNode(t, func(m *cliworker.NodeMode, _ *cliworker.Config) {
		m.Now = func() time.Time { return time.Unix(0, clock.Load()).UTC() }
	})
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, Background: true})
	turn := h.start(t, nspec("long", 1, cliworker.Claude, "x"))
	waitForCalls := func() {
		deadline := time.Now().Add(20 * time.Second)
		for len(clitest.Calls(t, h.dirsOf(t, 1).Config(cliworker.Claude))) == 0 {
			if time.Now().After(deadline) {
				t.Fatal("the CLI did not start")
			}
			time.Sleep(10 * time.Millisecond)
		}
	}
	waitForCalls()
	pid := clitest.Calls(t, h.dirsOf(t, 1).Config(cliworker.Claude))[0].PID
	var asked, wrongGroup atomic.Int32
	restore := cliworker.SetGroupLiveForTest(func(g int) bool {
		if g != pid {
			wrongGroup.Add(1)
		}
		return asked.Add(1) < 4
	})
	over, err := h.w.StopNode(nacct(1), "long")
	restore()
	if err != nil || !over || asked.Load() < 4 || !turn.Over() || wrongGroup.Load() != 0 {
		t.Fatalf("stop = %v, %v after %d group probes, %d of the wrong group", over, err, asked.Load(), wrongGroup.Load())
	}
	if over, err := h.w.StopNode(nacct(1), "long"); err != nil || !over {
		t.Fatalf("a second stop: %v, %v", over, err)
	}

	h.dirs(t, 1, cliworker.Codex, clitest.Scenario{SleepMS: 60_000})
	slow := h.start(t, nspec("slow", 1, cliworker.Codex, "x"))
	waitCodex := time.Now().Add(20 * time.Second)
	for len(clitest.Calls(t, h.dirsOf(t, 1).Config(cliworker.Codex))) == 0 && time.Now().Before(waitCodex) {
		time.Sleep(10 * time.Millisecond)
	}
	defer cliworker.SetNodeStopWaitForTest(150 * time.Millisecond)()
	defer cliworker.SetGroupLiveForTest(func(int) bool { return true })()
	result := make(chan bool, 1)
	go func() {
		over, err := h.w.StopNode(nacct(1), "slow")
		result <- err == nil && over
	}()
	select {
	case over := <-result:
		if over {
			t.Fatal("a stop whose group stays up said it was over")
		}
	case <-time.After(10 * time.Second):
		t.Fatal("a stop whose group stays up never answered")
	}
	_ = slow

	if over, err := h.w.StopNode(nacct(1), "never-started"); err != nil || !over {
		t.Fatalf("a stop of an unknown turn: %v, %v", over, err)
	}
	if _, err := h.w.StartNode(nspec("never-started", 1, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrStopped) {
		t.Fatalf("the start after its stop: %v", err)
	}
	other := nspec("never-started", 1, cliworker.Claude, "x")
	other.Conversation = 9
	if _, err := h.w.StartNode(other); !errors.Is(err, cliworker.ErrStopped) {
		t.Fatalf("the start in another conversation: %v", err)
	}
	clock.Add(int64(16 * time.Minute))
	again := nspec("never-started", 1, cliworker.Claude, "x")
	again.Conversation = 12
	if _, err := h.w.StartNode(again); err != nil {
		t.Fatalf("the start after the tombstone expired: %v", err)
	}
	if _, err := h.w.StopNode(nacct(2), "someone-elses"); !errors.Is(err, cliworker.ErrUnknownAccount) {
		t.Fatalf("another account's stop: %v", err)
	}
	theirs := nspec("someone-elses", 1, cliworker.Claude, "x")
	theirs.Conversation = 13
	if _, err := h.w.StartNode(theirs); err != nil {
		t.Fatalf("a refused stop left a tombstone: %v", err)
	}
}

func TestNodeStopWaitsForTheTurnToEnd(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000, TermWriteMS: 600})
	turn := h.start(t, nspec("slowexit", 1, cliworker.Claude, "x"))
	for len(clitest.Calls(t, d.Config(cliworker.Claude))) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	defer cliworker.SetNodeStopWaitForTest(3 * time.Second)()
	pid := clitest.Calls(t, d.Config(cliworker.Claude))[0].PID
	defer cliworker.SetGroupLiveForTest(func(g int) bool { return g != pid })()
	if over, err := h.w.StopNode(nacct(1), "slowexit"); err != nil || !over || !turn.Over() {
		t.Fatalf("stop = %v, %v, turn over = %v", over, err, turn.Over())
	}
}

func TestNodeStopAnswersAtItsDeadlineWhateverTheProbeIsDoing(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	h.start(t, nspec("slowprobe", 1, cliworker.Claude, "x"))
	for len(clitest.Calls(t, d.Config(cliworker.Claude))) == 0 {
		time.Sleep(10 * time.Millisecond)
	}
	defer cliworker.SetNodeStopWaitForTest(100 * time.Millisecond)()
	release := make(chan struct{})
	defer cliworker.SetGroupLiveForTest(func(int) bool { <-release; return false })()
	defer close(release)
	result := make(chan bool, 1)
	go func() {
		over, err := h.w.StopNode(nacct(1), "slowprobe")
		result <- err == nil && over
	}()
	select {
	case over := <-result:
		if over {
			t.Fatal("a stop whose probe never came back said it was over")
		}
	case <-time.After(2 * time.Second):
		t.Fatal("a stop waited for a probe that never came back")
	}
}

func TestNodeStopBeforeTheFirstStartDoesNotPairTheNode(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	h.dirs(t, 2, cliworker.Claude, clitest.Scenario{})
	if over, err := h.w.StopNode(nacct(2), "early"); err != nil || !over {
		t.Fatalf("stop = %v, %v", over, err)
	}
	if _, err := os.Stat(filepath.Join(h.state, "identity")); !errors.Is(err, os.ErrNotExist) {
		t.Fatalf("a stop paired the node: %v", err)
	}
	if _, err := h.w.StartNode(nspec("early", 2, cliworker.Claude, "x")); !errors.Is(err, cliworker.ErrStopped) {
		t.Fatalf("the start after its stop: %v", err)
	}
	h.run(t, nspec("early", 1, cliworker.Claude, "x"))
}

func TestNodeStopAndStartOfOneTurnNeverLeaveItRunning(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	for i := range 40 {
		id := fmt.Sprintf("race%d", i)
		var wg sync.WaitGroup
		gate := make(chan struct{})
		wg.Add(2)
		go func() {
			defer wg.Done()
			<-gate
			_, _ = h.w.StartNode(nspec(id, 1, cliworker.Claude, "x"))
		}()
		go func() {
			defer wg.Done()
			<-gate
			_, _ = h.w.StopNode(nacct(1), id)
		}()
		close(gate)
		wg.Wait()
		if turn, err := h.w.NodeTurnOf(nacct(1), id); err == nil {
			if over, err := h.w.StopNode(nacct(1), id); err != nil || !over || !turn.Over() {
				t.Fatalf("%s: a running turn survived its stop: %v, %v", id, over, err)
			}
		}
	}
}

func TestNodeListsLiveTurnsFirstAndAtMostSixtyFour(t *testing.T) {
	h := newNode(t, func(_ *cliworker.NodeMode, c *cliworker.Config) { c.Keep = time.Hour })
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	for i := range 66 {
		s := nspec(fmt.Sprintf("t%02d", i), 1, cliworker.Claude, "x")
		s.Conversation = 100
		h.run(t, s)
	}
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	live := nspec("zz-live", 1, cliworker.Claude, "x")
	live.Conversation = 101
	h.start(t, live)
	turns, err := h.w.NodeTurnList(nacct(1))
	if err != nil || len(turns) != cliworker.NodeMaxListed || turns[0].ID != "zz-live" || turns[0].Over || !turns[1].Over {
		t.Fatalf("turns = %v, %v", len(turns), err)
	}
}

func TestNodeStopWaitsForAStartThatIsBeingAdmitted(t *testing.T) {
	h := newNode(t, nil)
	h.dirs(t, 1, cliworker.Claude, clitest.Scenario{SleepMS: 60_000})
	paused, release := make(chan struct{}), make(chan struct{})
	defer cliworker.SetStartPauseForTest(func() {
		close(paused)
		<-release
	})()
	started := make(chan error, 1)
	go func() {
		_, err := h.w.StartNode(nspec("held", 1, cliworker.Claude, "x"))
		started <- err
	}()
	<-paused
	stopped := make(chan bool, 1)
	go func() {
		over, _ := h.w.StopNode(nacct(1), "held")
		stopped <- over
	}()
	select {
	case over := <-stopped:
		close(release)
		t.Fatalf("a stop answered over=%v while the start was being admitted", over)
	case <-time.After(300 * time.Millisecond):
	}
	close(release)
	if err := <-started; err != nil {
		t.Fatal(err)
	}
	if over := <-stopped; !over {
		t.Fatal("the stop did not end the turn that was admitted")
	}
	turn, err := h.w.NodeTurnOf(nacct(1), "held")
	if err != nil || !turn.Over() {
		t.Fatalf("the turn after the stop: %v", err)
	}
}

func TestNodeFailedPairingWriteNeverLaunchesATurn(t *testing.T) {
	h := newNode(t, nil)
	d := h.dirs(t, 1, cliworker.Claude, clitest.Scenario{})
	restore := cliworker.SetFaultForTest(func(op, path string) error {
		if op == "filesync" && filepath.Base(path) == "paired" {
			return errors.New("disk")
		}
		return nil
	})
	s := nspec("a", 1, cliworker.Claude, "x")
	if _, err := h.w.StartNode(s); err == nil {
		t.Fatal("a turn started although the pairing could not be written")
	}
	restore()
	time.Sleep(300 * time.Millisecond)
	if calls := clitest.Calls(t, d.Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times for a start that was refused", len(calls))
	}
	if _, running := h.w.Turn("a"); running {
		t.Fatal("a refused start left its turn published")
	}
	h.run(t, s)
}
