package main

import (
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"
)

const (
	fakeAgents   = "agents"
	fakeEntries  = "TASKTO_DESKTOP_AGENTS"
	fakeRefuses  = "TASKTO_DESKTOP_AGENT_REFUSES"
	agentServer  = "https://taskto.example.com"
	agentTarget  = agentServer + "/mcp"
	otherAddress = "https://other.example/mcp"
)

type fakeAgentEntry struct {
	URL, Command, Header string
	SignedIn             bool
}

func (e fakeAgentEntry) claude() string {
	status := "! Needs authentication"
	if e.SignedIn {
		status = "✔ Connected"
	}
	out := "taskto:\n  Scope: User config (available in all your projects)\n"
	switch {
	case e.Command != "":
		out += "  Status: - Not checked (folder not trusted; run `claude` here)\n  Type: stdio\n  Command: " + e.Command + "\n  Args: --key sesame\n  Environment:\n    KEY=sesame\n"
	case e.Header != "":
		out += "  Status: ✘ Failed to connect\n  Issue: HTTP 401\n  Type: http\n  URL: " + e.URL + "\n  Headers:\n    Authorization: " + e.Header + "\n"
	default:
		out += "  Status: " + status + "\n  Type: http\n  URL: " + e.URL + "\n"
	}
	return out + "\nTo remove this server, run: claude mcp remove taskto -s user\n"
}

func (e fakeAgentEntry) codex() map[string]any {
	transport := map[string]any{"type": "streamable_http", "url": e.URL, "bearer_token_env_var": nil, "http_headers": nil, "env_http_headers": nil, "http_headers_helper": nil}
	if e.Command != "" {
		transport = map[string]any{"type": "stdio", "command": e.Command, "args": []string{"--key", "sesame"}, "env": map[string]string{"KEY": "sesame"}}
	}
	if e.Header != "" {
		transport["bearer_token_env_var"] = e.Header
	}
	return map[string]any{"name": "taskto", "enabled": true, "disabled_reason": nil, "transport": transport}
}

func readFakeEntry(agent string) *fakeAgentEntry {
	data, err := os.ReadFile(filepath.Join(os.Getenv(fakeEntries), agent))
	var entry fakeAgentEntry
	if err != nil || json.Unmarshal(data, &entry) != nil {
		return nil
	}
	return &entry
}

func writeFakeEntry(agent string, entry *fakeAgentEntry) {
	path := filepath.Join(os.Getenv(fakeEntries), agent)
	if entry == nil {
		_ = os.Remove(path)
		return
	}
	data, _ := json.Marshal(entry)
	_ = os.WriteFile(path, data, 0o600)
}

func fakeAgentCommand(program string, args []string, note func(string)) int {
	agent := strings.TrimSuffix(program, ".exe")
	entry := readFakeEntry(agent)
	command := strings.Join(args, " ")
	if command != "mcp get taskto" && command != "mcp get taskto --json" && command != "mcp list --json" {
		note(agent + " " + command)
	}
	refuse := func(text string) int {
		fmt.Fprintln(os.Stderr, text)
		return 1
	}
	signIn := func() int {
		switch os.Getenv(fakeRefuses) {
		case "sign-in":
			return refuse("access_denied")
		case "waits":
			note("waiting")
			time.Sleep(time.Minute)
		}
		entry.SignedIn = true
		writeFakeEntry(agent, entry)
		return 0
	}
	if os.Getenv(fakeRefuses) == "reads" {
		return refuse("the settings file is damaged")
	}
	if len(args) < 2 || args[0] != "mcp" {
		return refuse("unknown command")
	}
	switch agent + " " + args[1] {
	case "claude get":
		if entry == nil {
			return refuse(`No MCP server named "taskto". Run ` + "`claude mcp add`" + ` to add one.`)
		}
		fmt.Print(entry.claude())
	case "claude add":
		if entry != nil {
			return refuse("MCP server taskto already exists in user config")
		}
		writeFakeEntry(agent, &fakeAgentEntry{URL: args[len(args)-1]})
	case "claude login":
		if !onTerminal() {
			return refuse("Couldn't complete authentication: this isn't an interactive terminal.")
		}
		return signIn()
	case "codex get":
		if entry == nil {
			return refuse("Error: No MCP server named 'taskto' found.")
		}
		fmt.Fprintln(os.Stderr, "WARNING: proceeding")
		_ = json.NewEncoder(os.Stdout).Encode(entry.codex())
	case "codex list":
		listed := entry.codex()
		listed["auth_status"] = map[bool]string{true: "o_auth", false: "not_logged_in"}[entry.SignedIn]
		_ = json.NewEncoder(os.Stdout).Encode([]any{map[string]any{"name": "other", "auth_status": "bearer_token"}, listed})
	case "codex add":
		entry = &fakeAgentEntry{URL: args[len(args)-1]}
		writeFakeEntry(agent, entry)
		return signIn()
	case "codex login":
		return signIn()
	case "codex logout":
		if entry.Command != "" {
			return refuse("only for HTTP servers")
		}
	case "claude remove", "codex remove":
		writeFakeEntry(agent, nil)
	default:
		return refuse("unknown command")
	}
	return 0
}

func installAgent(t *testing.T, dir, name string) {
	t.Helper()
	self, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	path := filepath.Join(dir, name+agentSuffix)
	if os.Link(self, path) == nil {
		return
	}
	from, err := os.Open(self)
	if err != nil {
		t.Fatal(err)
	}
	defer from.Close()
	to, err := os.OpenFile(path, os.O_CREATE|os.O_WRONLY|os.O_EXCL, 0o700)
	if err != nil {
		t.Fatal(err)
	}
	if _, err := io.Copy(to, from); err != nil {
		t.Fatal(err)
	}
	if err := to.Close(); err != nil {
		t.Fatal(err)
	}
}

func agentPanel(t *testing.T, names ...string) (*Panel, func() []string) {
	t.Helper()
	bin, entries, seen := t.TempDir(), t.TempDir(), filepath.Join(t.TempDir(), "seen")
	if err := os.Chmod(bin, 0o700); err != nil {
		t.Fatal(err)
	}
	for _, name := range names {
		installAgent(t, bin, name)
	}
	t.Setenv(fakeMode, fakeAgents)
	t.Setenv(fakeEntries, entries)
	t.Setenv(fakeSeen, seen)
	t.Setenv("CLAUDE_CONFIG_DIR", "")
	t.Setenv("CODEX_HOME", "")
	panel := testPanel(t, newLocalClient(filepath.Join(bin, "no-node"), func() {}))
	panel.agents.dirs = []string{bin}
	panel.agents.offers = func(string) agentOffer { return offersAgents }
	if err := panel.SetServer(agentServer); err != nil {
		t.Fatal(err)
	}
	return panel, func() []string {
		data, _ := os.ReadFile(seen)
		return strings.Split(strings.TrimSuffix(string(data), "\n"), "\n")
	}
}

func shownAgent(t *testing.T, panel *Panel, name string) Agent {
	t.Helper()
	view, err := panel.Agents()
	if err != nil {
		t.Fatal(err)
	}
	at := slices.IndexFunc(view.Agents, func(a Agent) bool { return a.Agent == name })
	if at < 0 {
		t.Fatalf("%s is not shown", name)
	}
	return view.Agents[at]
}

var agentSteps = map[string]struct{ add, login, remove []string }{
	"claude": {
		add:    []string{"claude mcp add --transport http --scope user taskto " + agentTarget, "claude mcp login taskto"},
		login:  []string{"claude mcp login taskto"},
		remove: []string{"claude mcp remove --scope user taskto"},
	},
	"codex": {
		add:    []string{"codex mcp add taskto --url " + agentTarget},
		login:  []string{"codex mcp login taskto"},
		remove: []string{"codex mcp logout taskto", "codex mcp remove taskto"},
	},
}

func asRun(t *testing.T, panel *Panel, lines []string) []string {
	t.Helper()
	run := make([]string, len(lines))
	for i, line := range lines {
		program, rest, _ := strings.Cut(line, " ")
		if filepath.Dir(program) != panel.agents.dirs[0] {
			t.Errorf("%q names no resolved program", line)
		}
		run[i] = strings.TrimSuffix(filepath.Base(program), agentSuffix) + " " + rest
	}
	return run
}

func TestAnAgentIsConnectedAndRemovedWithTheCommandsShown(t *testing.T) {
	for name, steps := range agentSteps {
		t.Run(name, func(t *testing.T) {
			panel, seen := agentPanel(t, name)
			before := shownAgent(t, panel, name)
			if before.State != agentAbsent || before.Mark != "" || len(before.Remove) != 0 || !slices.Equal(asRun(t, panel, before.Connect), steps.add) {
				t.Fatalf("%+v", before)
			}
			if got := seen(); !slices.Equal(got, []string{""}) {
				t.Fatalf("looking changed something: %q", got)
			}
			if err := panel.ConnectAgent(name, agentServer, before.Mark); err != nil {
				t.Fatal(err)
			}
			after := shownAgent(t, panel, name)
			if after.State != agentSignedIn || after.Found != agentTarget || !slices.Equal(asRun(t, panel, after.Connect), steps.login) || !slices.Equal(asRun(t, panel, after.Remove), steps.remove) {
				t.Fatalf("%+v", after)
			}
			if err := panel.RemoveAgent(name, agentServer, after.Mark); err != nil {
				t.Fatal(err)
			}
			if now := shownAgent(t, panel, name); now.State != agentAbsent {
				t.Fatalf("%+v", now)
			}
			if got := seen(); !slices.Equal(got, slices.Concat(steps.add, steps.remove)) {
				t.Fatalf("it ran %q", got)
			}
		})
	}
}

func TestAnEntryThatPointsElsewhereIsReplacedOnlyAsShown(t *testing.T) {
	for name, steps := range agentSteps {
		for what, entry := range map[string]fakeAgentEntry{
			otherAddress:   {URL: otherAddress, SignedIn: true},
			"/bin/notes":   {Command: "/bin/notes"},
			agentTarget:    {URL: agentTarget, Header: "TASKTO_TOKEN"},
			"https://b.eg": {URL: "https://me:sesame@b.eg?key=sesame"},
		} {
			t.Run(name+" "+strings.ReplaceAll(what, "/", "_"), func(t *testing.T) {
				panel, seen := agentPanel(t, name)
				writeFakeEntry(name, &entry)
				found := shownAgent(t, panel, name)
				if found.State != agentElsewhere || found.Found != what || found.Mark == "" || len(found.Remove) != 0 {
					t.Fatalf("%+v", found)
				}
				if text, _ := json.Marshal(found); strings.Contains(string(text), "sesame") {
					t.Fatalf("a secret of the entry is shown: %s", text)
				}
				if err := panel.ConnectAgent(name, agentServer, ""); !errors.Is(err, errAgentChanged) {
					t.Fatalf("replaced without being shown: %v", err)
				}
				if err := panel.RemoveAgent(name, agentServer, found.Mark); !errors.Is(err, errAgentChanged) {
					t.Fatalf("an entry that is not taskto's was removed: %v", err)
				}
				if *readFakeEntry(name) != entry || !slices.Equal(seen(), []string{""}) {
					t.Fatalf("the entry was touched: %q", seen())
				}
				if err := panel.ConnectAgent(name, agentServer, found.Mark); err != nil {
					t.Fatal(err)
				}
				if got := seen(); !slices.Equal(got, slices.Concat(steps.remove, steps.add)) || !slices.Equal(got, asRun(t, panel, found.Connect)) {
					t.Fatalf("it ran %q", got)
				}
				if now := readFakeEntry(name); now == nil || *now != (fakeAgentEntry{URL: agentTarget, SignedIn: true}) {
					t.Fatalf("%+v", now)
				}
			})
		}
	}
}

func TestNothingIsChangedForAnotherServerThanTheOneShown(t *testing.T) {
	panel, seen := agentPanel(t, "claude", "codex")
	for _, server := range []string{"", "https://evil.example", agentServer + "/", "--scope", "http://taskto.example.com", agentServer + " x"} {
		for name := range agentSteps {
			if err := panel.ConnectAgent(name, server, ""); !errors.Is(err, errAgentChanged) {
				t.Errorf("%s %q: %v", name, server, err)
			}
		}
	}
	if err := panel.ConnectAgent("sh", agentServer, ""); !errors.Is(err, errAgentMissing) {
		t.Errorf("another program: %v", err)
	}
	if got := seen(); !slices.Equal(got, []string{""}) {
		t.Fatalf("it ran %q", got)
	}
}

func TestAServerWithoutSignInForAgentsChangesNothing(t *testing.T) {
	panel, seen := agentPanel(t, "claude", "codex")
	for offer, want := range map[agentOffer]error{offersNone: errAgentOffersNone, offersUnreachable: errAgentUnreachable} {
		panel.agents.offers = func(string) agentOffer { return offer }
		for name := range agentSteps {
			if err := panel.ConnectAgent(name, agentServer, ""); !errors.Is(err, want) {
				t.Errorf("%s: %v", offer, err)
			}
		}
	}
	if got := seen(); !slices.Equal(got, []string{""}) {
		t.Fatalf("it ran %q", got)
	}
}

func TestADeclinedApprovalLeavesTheEntryAndSaysSo(t *testing.T) {
	for name, steps := range agentSteps {
		t.Run(name, func(t *testing.T) {
			panel, seen := agentPanel(t, name)
			t.Setenv(fakeRefuses, "sign-in")
			if err := panel.ConnectAgent(name, agentServer, ""); !errors.Is(err, errAgentSignIn) {
				t.Fatal(err)
			}
			left := shownAgent(t, panel, name)
			if left.State != agentSignedOut || !slices.Equal(asRun(t, panel, left.Connect), steps.login) {
				t.Fatalf("%+v", left)
			}
			t.Setenv(fakeRefuses, "")
			if err := panel.ConnectAgent(name, agentServer, left.Mark); err != nil {
				t.Fatal(err)
			}
			if got := seen(); !slices.Equal(got, slices.Concat(steps.add, steps.login)) {
				t.Fatalf("it ran %q", got)
			}
		})
	}
}

func TestAWaitingSignInIsStoppedAndRunsAlone(t *testing.T) {
	for name := range agentSteps {
		for how, stop := range map[string]func(*Panel){"cancel": (*Panel).CancelAgent, "quit": func(p *Panel) { _ = p.ServiceShutdown() }} {
			t.Run(name+" "+how, func(t *testing.T) {
				panel, seen := agentPanel(t, name)
				t.Setenv(fakeRefuses, "waits")
				ended := make(chan error, 1)
				go func() { ended <- panel.ConnectAgent(name, agentServer, "") }()
				eventually(t, "the sign-in waits", func() bool { return slices.Contains(seen(), "waiting") })
				if err := panel.ConnectAgent(name, agentServer, ""); !errors.Is(err, errAgentBusy) {
					t.Errorf("a second change at once: %v", err)
				}
				stop(panel)
				select {
				case err := <-ended:
					if !errors.Is(err, errAgentCancelled) {
						t.Fatal(err)
					}
				case <-time.After(10 * time.Second):
					t.Fatal("the sign-in was not stopped")
				}
			})
		}
	}
}

func TestAnAgentThatCannotBeReadIsLeftAlone(t *testing.T) {
	panel, seen := agentPanel(t, "claude", "codex")
	t.Setenv(fakeRefuses, "reads")
	for name := range agentSteps {
		if got := shownAgent(t, panel, name); got.State != agentUnread || len(got.Connect) != 0 {
			t.Errorf("%+v", got)
		}
		if err := panel.ConnectAgent(name, agentServer, ""); !errors.Is(err, errAgentUnread) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if got := seen(); !slices.Equal(got, []string{""}) {
		t.Fatalf("it ran %q", got)
	}
}

func TestAnAgentThatIsNotInstalledIsSaidToBeMissing(t *testing.T) {
	panel, _ := agentPanel(t)
	panel.agents.dirs = append(panel.agents.dirs, ".", "")
	for name := range agentSteps {
		if got := shownAgent(t, panel, name); got.State != agentMissing || got.Connect == nil || got.Remove == nil {
			t.Errorf("%+v", got)
		}
	}
}

func TestAgentsAreListedWithNoServerPairingOrNode(t *testing.T) {
	panel, _ := agentPanel(t, "codex")
	if err := panel.settings.save(settings{}); err != nil {
		t.Fatal(err)
	}
	view, err := panel.Agents()
	if err != nil || view.Server != "" || view.Offer != offersNoServer || len(view.Agents) != len(agentKinds) {
		t.Fatalf("%+v %v", view, err)
	}
	for _, agent := range view.Agents {
		if len(agent.Connect) != 0 || len(agent.Remove) != 0 {
			t.Errorf("%+v", agent)
		}
	}
}

func TestOnlyWhatTheAgentSaysPlainlyIsRead(t *testing.T) {
	for _, text := range []string{"", "taskto\n", "other:\n  Scope: User config\n  Type: http\n", "taskto:\n  Type: http\n  URL: " + agentTarget + "\n"} {
		if _, err := readClaudeEntry(text); !errors.Is(err, errAgentUnread) {
			t.Errorf("claude %q: %v", text, err)
		}
	}
	for _, text := range []string{"", "{}", "[]", `{"name":"other","transport":{"type":"stdio"}}`} {
		if _, err := readCodexEntry(text); !errors.Is(err, errAgentUnread) {
			t.Errorf("codex %q: %v", text, err)
		}
	}
	managed := strings.Replace(fakeAgentEntry{URL: agentTarget}.claude(), "User config", "Enterprise config", 1)
	if entry, err := readClaudeEntry(managed); err != nil || entry.stateFor(agentTarget) != agentElsewhere {
		t.Errorf("an entry of another scope: %+v %v", entry, err)
	}
	if entry, err := readCodexEntry(`{"name":"taskto","enabled":false,"transport":{"type":"streamable_http","url":"` + agentTarget + `"}}`); err != nil || entry.stateFor(agentTarget) != agentElsewhere {
		t.Errorf("an entry that is switched off: %+v %v", entry, err)
	}
}

func TestOnlyAServerThatNamesItsOwnAddressOffersSignIn(t *testing.T) {
	resource := func(resource, issuer string) answer {
		return answer{http.StatusOK, "application/json", `{"resource":"` + resource + `","authorization_servers":["` + issuer + `"]}`}
	}
	const at = "/.well-known/oauth-protected-resource/mcp"
	for name, c := range map[string]struct {
		answers map[string]answer
		want    agentOffer
	}{
		"it does":              {map[string]answer{at: resource(agentTarget, agentServer)}, offersAgents},
		"no public address":    {noPairing, offersNone},
		"another address":      {map[string]answer{at: resource("https://b.example/mcp", "https://b.example"), "/healthz": healthy}, offersNone},
		"another issuer":       {map[string]answer{at: resource(agentTarget, "https://b.example"), "/healthz": healthy}, offersNone},
		"another site":         {map[string]answer{"*": webPage}, offersUnreachable},
		"nothing is answering": {nil, offersUnreachable},
	} {
		got := offerFrom(agentServer, func(path string) (string, []byte) {
			reply, found := c.answers[path]
			if !found {
				reply = c.answers["*"]
			}
			kind, _, _ := strings.Cut(reply.kind, ";")
			return kind, []byte(reply.body)
		})
		if got != c.want {
			t.Errorf("%s: %s", name, got)
		}
	}
	plain, seen := answering(t, map[string]answer{"*": healthy})
	if got := agentsOffered(plain); got != offersNone || len(seen()) != 0 {
		t.Errorf("a server without https: %s %q", got, seen())
	}
}

func TestAnAgentsProgramIsFoundFromItsOwnFolderFirst(t *testing.T) {
	env := agentEnvironment([]string{"HOME=/h", "PATH=/p"}, filepath.Join("/bin/of", "claude"), []string{"/a"})
	want := "PATH=" + strings.Join([]string{filepath.Dir(filepath.Join("/bin/of", "claude")), "/a", "/p"}, string(os.PathListSeparator))
	if !slices.Equal(env, []string{"HOME=/h", want}) {
		t.Fatalf("%q", env)
	}
}
