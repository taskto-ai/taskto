package providers

import (
	"context"
	"encoding/json"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
)

type fakeComputers struct{ list []Computer }

func (f fakeComputers) ComputersWithModels(_ context.Context, user, _ int64) ([]Computer, error) {
	var out []Computer
	for _, c := range f.list {
		if c.User == user {
			out = append(out, c)
		}
	}
	return out, nil
}

func (f fakeComputers) AllComputersWithModels(context.Context) ([]Computer, error) {
	return f.list, nil
}

func TestAComputersNameIsReadBackExactly(t *testing.T) {
	if user, node, ok := ParseComputer(ComputerProvider(12, 34)); !ok || user != 12 || node != 34 {
		t.Fatal(user, node, ok)
	}
	for _, bad := range []string{"", "u1-computer2", "u1-_computer02", "u01-_computer2", "ws1-_computer2", "u1-_computer2 ", "u1-_computer2\n", "xu1-_computer2", "u1-_computer99999999999999999999"} {
		if _, _, ok := ParseComputer(bad); ok {
			t.Errorf("%q was read as a computer", bad)
		}
	}
	if Usable(ComputerProvider(1, 9), 2, 1) || !Usable(ComputerProvider(1, 9), 1, 1) {
		t.Error("a computer is usable by its own person only")
	}
	if IsComputer("cli-claude") || nameRe.MatchString("_computer9") {
		t.Error("an account can take a computer's name")
	}
}

func TestAPersonSeesTheirOwnComputersWithTheirState(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	e.modelsFeed(gatewayWithModels, nil)
	model := []ModelChoice{{ID: "qwen", Name: "Qwen", ToolsOff: "context_small"}}
	computer := func(user, node int64, name string, change func(*Computer)) Computer {
		c := Computer{User: user, Node: node, Name: name, Program: "other", Online: true, Models: model}
		change(&c)
		return c
	}
	e.api.SetComputers(fakeComputers{[]Computer{
		computer(owner.id, 1, "ready", func(*Computer) {}),
		computer(owner.id, 2, "offline", func(c *Computer) { c.Online = false }),
		computer(owner.id, 3, "paused", func(c *Computer) { c.Paused = true }),
		computer(owner.id, 4, "unsafe", func(c *Computer) { c.Unsafe = true }),
	}})
	list := decode[ModelsReply](t, owner.do(http.MethodGet, wsPath(ws, "models"), nil))
	for node, want := range map[int64]Verdict{1: Ready, 2: {State: StateUnavailable, Reason: ReasonComputerOffline}, 3: {State: StateUnavailable, Reason: ReasonComputerPaused}, 4: {State: StateUnavailable, Reason: ReasonComputerUnsafe}} {
		c := findChoice(t, list, ComputerProvider(owner.id, node))
		if c.Scope != ScopeComputer || c.Program != "other" || c.State != want.State || c.Reason != want.Reason || c.Models[0].ToolsOff != "context_small" {
			t.Errorf("computer %d: %+v", node, c)
		}
	}
	if list.Default == nil || list.Default.Provider != "gateway" {
		t.Errorf("a computer is the default: %+v", list.Default)
	}
	if theirs := decode[ModelsReply](t, member.do(http.MethodGet, wsPath(ws, "models"), nil)); len(theirs.Providers) != 1 {
		t.Errorf("another member sees %+v", theirs.Providers)
	}
}

func TestTheRuntimesFileNamesAComputerWithNoAddressKeyOrName(t *testing.T) {
	e := newEnv(t)
	e.setup()
	dir := t.TempDir()
	feed, err := NewFeed(e.store, FeedConfig{Dir: filepath.Join(dir, "agent"), Computers: fakeComputers{[]Computer{
		{User: 1, Node: 9, Name: "private laptop", Models: []ModelChoice{{ID: "qwen", Name: "Qwen", ContextWindow: 40_000, Images: true}}},
		{User: 1, Node: 10, Name: "empty"},
	}}})
	if err != nil {
		t.Fatal(err)
	}
	if err := feed.Write(t.Context()); err != nil {
		t.Fatal(err)
	}
	raw, err := os.ReadFile(feed.Path())
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Providers []map[string]any `json:"providers"`
	}
	if err := json.Unmarshal(raw, &file); err != nil || len(file.Providers) != 1 {
		t.Fatalf("%s %v", raw, err)
	}
	for field := range file.Providers[0] {
		if field != "id" && field != "kind" && field != "name" && field != "models" {
			t.Errorf("the file has %q", field)
		}
	}
	if p := file.Providers[0]; p["id"] != "u1-_computer9" || p["kind"] != "computer" || strings.Contains(string(raw), "private laptop") || strings.Contains(string(raw), "://") {
		t.Errorf("%s", raw)
	}
	if got := feed.Instance(); len(got) != 0 {
		t.Errorf("the server's own providers list a person's computer: %+v", got)
	}
}
