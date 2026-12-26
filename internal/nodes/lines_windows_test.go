package nodes

import (
	"bufio"
	"context"
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"os"
	"os/exec"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"golang.org/x/sys/windows"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/privcheck"
)

const syntheticLineLink = "https://auth.openai.com/codex/device"

var hookCommandLine = regexp.MustCompile(`"command": "((?:[^"\\]|\\.)*)"`)

func syntheticLineEnvironment(home string) bool {
	return home != "" && os.Getenv("TASKTO_TEST_ORDINARY") == "" && os.Getenv("TASKTO_TEST_SECRET") == "" && privcheck.Ordinary(windows.GetCurrentProcessToken()) == nil
}

func syntheticHook(command string, session string) (string, bool) {
	fields := strings.Fields(command)
	if len(fields) != 4 || fields[1] != cliworker.ApproveArg {
		return "", false
	}
	hook := exec.Command(fields[0], fields[1:]...)
	hook.Stdin = strings.NewReader(`{"hook_event_name":"PreToolUse","session_id":"` + session + `","tool_name":"shell","tool_input":{"command":"dir"}}`)
	out, _ := hook.Output()
	var reply struct {
		Output struct {
			Decision string `json:"permissionDecision"`
		} `json:"hookSpecificOutput"`
	}
	if json.Unmarshal(out, &reply) != nil || (reply.Output.Decision != "allow" && reply.Output.Decision != "deny") {
		return "", false
	}
	return reply.Output.Decision, true
}

func syntheticRelay(url, token string) bool {
	ctx, end := context.WithTimeout(context.Background(), 5*time.Second)
	defer end()
	req, err := http.NewRequestWithContext(ctx, http.MethodPost, url, strings.NewReader(relayMessage))
	if err != nil || req.URL.Scheme != "http" || req.URL.Hostname() != "127.0.0.1" || req.URL.Path != "/mcp" {
		return false
	}
	req.Header.Set("Authorization", "Bearer "+token)
	req.Header.Set("Content-Type", "application/json")
	res, err := http.DefaultTransport.RoundTrip(req)
	if err != nil {
		return false
	}
	defer res.Body.Close()
	b, err := io.ReadAll(io.LimitReader(res.Body, 256))
	return err == nil && res.StatusCode == http.StatusOK && string(b) == `{"ok":true}`
}

func syntheticTools(config string) bool {
	token := os.Getenv("TASKTO_TOOLS_TOKEN")
	if len(token) != 64 || token == strings.Repeat("b", 64) || strings.Contains(strings.Join(os.Args, " "), token) {
		return false
	}
	toml, err := os.ReadFile(filepath.Join(config, "config.toml"))
	if err != nil {
		return false
	}
	m := regexp.MustCompile(`url = "([^"]+)"`).FindSubmatch(toml)
	return m != nil && syntheticRelay(string(m[1]), token)
}

func syntheticCodex() int {
	home := os.Getenv("CODEX_HOME")
	if !syntheticLineEnvironment(home) {
		return 1
	}
	credentials := filepath.Join(home, "auth.json")
	switch strings.Join(os.Args[1:], " ") {
	case "login --device-auth":
		fmt.Fprintln(os.Stderr, "Open "+syntheticLineLink+" and enter the code ABCD-12345")
		time.Sleep(time.Second)
		if os.WriteFile(credentials, []byte("token"), 0o600) != nil {
			return 3
		}
		return 0
	case "login status":
		if _, err := os.Stat(credentials); err != nil {
			return 1
		}
		fmt.Println("Logged in using ChatGPT")
		return 0
	case "logout":
		return 0
	}
	if len(os.Args) < 3 || os.Args[1] != "exec" || os.Args[len(os.Args)-1] != "-" {
		return 4
	}
	in := bufio.NewReader(os.Stdin)
	prompt, _ := io.ReadAll(io.LimitReader(in, 1<<10))
	config, err := os.ReadFile(filepath.Join(home, "config.toml"))
	if !strings.Contains(string(prompt), "synthetic prompt") || err != nil || !strings.Contains(string(config), `approval_policy = "never"`) {
		return 2
	}
	hooks, err := os.ReadFile(filepath.Join(home, "hooks.json"))
	m := hookCommandLine.FindSubmatch(hooks)
	if err != nil || m == nil {
		return 5
	}
	var command string
	if json.Unmarshal([]byte(`"`+string(m[1])+`"`), &command) != nil {
		return 5
	}
	fmt.Println(`{"type":"thread.started","thread_id":"thread-1"}`)
	decision, ok := syntheticHook(command, "thread-1")
	if !ok {
		return 6
	}
	if decision == "allow" {
		dir, err := os.Getwd()
		if err != nil || !strings.HasPrefix(filepath.Base(dir), "c") || !syntheticTools(home) {
			return 7
		}
	}
	fmt.Printf(`{"type":"item.completed","item":{"id":"a","type":"agent_message","text":"%s"}}`+"\n", decision)
	fmt.Println(`{"type":"turn.completed","usage":{"input_tokens":1,"output_tokens":1}}`)
	return 0
}

func syntheticGrok() int {
	home := os.Getenv("GROK_HOME")
	if !syntheticLineEnvironment(home) || os.Getenv("GROK_DISABLE_AUTOUPDATER") != "1" {
		return 1
	}
	switch strings.Join(os.Args[1:], " ") {
	case "login --device-auth":
		fmt.Fprintln(os.Stderr, "Open https://x.ai/device and enter the code ABCD-12345")
		time.Sleep(time.Second)
		if os.WriteFile(filepath.Join(home, "auth.json"), []byte("token"), 0o600) != nil {
			return 3
		}
		return 0
	case "logout":
		return 0
	}
	i := -1
	for n, arg := range os.Args {
		if arg == "--prompt-file" {
			i = n
		}
	}
	if i < 0 || i+1 >= len(os.Args) {
		return 4
	}
	prompt, err := os.ReadFile(os.Args[i+1])
	config, configErr := os.ReadFile(filepath.Join(home, "config.toml"))
	if err != nil || configErr != nil || !strings.Contains(string(prompt), "synthetic prompt") || strings.Contains(strings.Join(os.Args, " "), "synthetic prompt") {
		return 2
	}
	text := string(config)
	cm := regexp.MustCompile(`command = ("(?:[^"\\]|\\.)*"), args = (\[[^\]]*\])`).FindStringSubmatch(text)
	if cm == nil || !strings.Contains(text, "failClosed = true") {
		return 5
	}
	var program string
	var args []string
	if json.Unmarshal([]byte(cm[1]), &program) != nil || json.Unmarshal([]byte(cm[2]), &args) != nil {
		return 5
	}
	decision, ok := syntheticHook(strings.Join(append([]string{program}, args...), " "), "session")
	if !ok {
		return 6
	}
	if decision == "allow" {
		dir, err := os.Getwd()
		if err != nil || !strings.HasPrefix(filepath.Base(dir), "c") || !syntheticTools(home) {
			return 7
		}
	}
	fmt.Printf(`{"type":"result","session_id":"session","subtype":"success","result":"%s"}`+"\n", decision)
	return 0
}

func lineSession(t *testing.T) *windowsSession {
	t.Helper()
	s := syntheticSession(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.dir)
	for _, name := range []string{"codex.exe", "grok.exe"} {
		if err := s.policy.WriteNew(dir, name, body); err != nil {
			t.Fatal(err)
		}
	}
	s.operations.Codex = filepath.Join(dir, "codex.exe")
	s.operations.Grok = filepath.Join(dir, "grok.exe")
	s.operations.Helper = exe
	return s
}

func lineFiles(t *testing.T, s *windowsSession, cli cliworker.CLI, name string) []string {
	t.Helper()
	files, err := filepath.Glob(filepath.Join(filepath.Dir(s.dir), "work", "*", "cli", string(cli), name))
	if err != nil {
		t.Fatal(err)
	}
	return files
}

func lineSpec(cli cliworker.CLI, id string, conversation int64) cliworker.NodeTurnSpec {
	a := testAccount
	spec := cliworker.NodeTurnSpec{ID: id, User: a.User, Identity: a.Identity, CLI: cli, Conversation: conversation, Prompt: "synthetic prompt", ToolsToken: strings.Repeat("b", 64), TTLMillis: 40000}
	if cli == cliworker.Grok {
		spec.Session = "session"
	}
	return spec
}

func TestWindowsGateCodexAndGrokAskBeforeActing(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := lineSession(t)
	h := sessionHarness(t, s)
	gate := serveRelayGate(t, &nodeRig{t: t, harness: h}, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{"ok":true}`) })
	client, _ := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	a := testAccount
	for n, cli := range []cliworker.CLI{cliworker.Codex, cliworker.Grok} {
		for _, want := range []string{"allow", "deny"} {
			spec := lineSpec(cli, string(cli)+"-"+want, int64(30+n))
			spec.Permissions = cliworker.AllowAll
			if attached, err := client.StartNodeTurn(ctx, spec); err != nil || attached {
				t.Fatal("start", cli, attached, err)
			}
			var id string
			awaitGate(t, string(cli)+" approval", func() bool {
				qs, err := client.NodePermissions(ctx, a, spec.Conversation)
				if err != nil || len(qs) != 1 || qs[0].Turn != spec.ID || qs[0].CLI != cli {
					return false
				}
				id = qs[0].ID
				return true
			})
			if err := client.NodeAnswer(ctx, a, spec.Conversation, id, want == "allow"); err != nil {
				t.Fatal(err)
			}
			guard := cliworker.NewNodeEventGuard(spec.CLI, spec.Session, "", nil)
			for after := 0; ; {
				events, done, next, err := client.NodeEventsUpTo(ctx, a, spec.ID, after, guard)
				if err != nil {
					t.Fatal(err)
				}
				if done {
					if last := events[len(events)-1]; last.Status != cliworker.StatusOK || last.Text != want {
						t.Fatal(cli, want, last)
					}
					break
				}
				after = next
			}
		}
	}
	if calls := gate.seen(); len(calls) != 2 || calls[0].token != strings.Repeat("b", 64) {
		t.Fatal("wrong relay calls", len(calls))
	}
	log := windowsLog(t, s, "session.log")
	if strings.Count(log, " turn-start\n") != 4 || strings.Count(log, " ask-command\n") != 4 || strings.Count(log, " permission-allowed\n") != 2 || strings.Count(log, " permission-denied\n") != 2 {
		t.Fatal(log)
	}
	for _, value := range []string{"synthetic prompt", "thread-1", "codex.exe", "grok.exe", testAccount.Identity} {
		if strings.Contains(log, value) {
			t.Fatal("log contains input", value)
		}
	}
}

func TestWindowsGateCodexAndGrokSignInStatusAndSignOut(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := lineSession(t)
	h := sessionHarness(t, s)
	client, _ := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	a := testAccount
	if _, err := client.NodeStartLogin(ctx, a, cliworker.Antigravity, ""); err == nil {
		t.Fatal("Antigravity ran on a computer")
	}
	for _, cli := range []cliworker.CLI{cliworker.Codex, cliworker.Grok} {
		if st, err := client.NodeStatus(ctx, a, cli, ""); err != nil || st.LoggedIn {
			t.Fatal("signed in before any sign-in", cli, st, err)
		}
		info, err := client.NodeStartLogin(ctx, a, cli, "")
		if err != nil || (info.State != cliworker.LoginWaiting && info.State != cliworker.LoginConnected) || !info.URLTrusted || info.NeedsCode {
			t.Fatal("start", cli, info, err)
		}
		attempt := cliworker.AttemptOf(info.StartedAt)
		var final cliworker.LoginInfo
		awaitGate(t, string(cli)+" sign-in", func() bool {
			final, err = client.NodeLogin(ctx, a, cli, "", attempt)
			return err == nil && final.State.Final()
		})
		if final.State != cliworker.LoginConnected {
			t.Fatal("not connected", cli, final)
		}
		if st, err := client.NodeStatus(ctx, a, cli, ""); err != nil || !st.LoggedIn {
			t.Fatal("status after sign-in", cli, st, err)
		}
		if st, err := client.NodeStatus(ctx, a, cli, "2"); err != nil || st.LoggedIn {
			t.Fatal("another account is signed in", cli, st, err)
		}
		files := lineFiles(t, s, cli, "auth.json")
		if len(files) != 1 {
			t.Fatal("the CLI's files are not in the private state directory", cli, files)
		}
		if got := lineFiles(t, s, cli+"2", "auth.json"); len(got) != 0 {
			t.Fatal("status made another account's folder", got)
		}
		if err := client.NodeLogout(ctx, a, cli, ""); err != nil {
			t.Fatal(err)
		}
		if st, err := client.NodeStatus(ctx, a, cli, ""); err != nil || st.LoggedIn {
			t.Fatal("signed in after logout", cli, st, err)
		}
		if _, err := os.Stat(filepath.Dir(files[0])); err == nil {
			t.Fatal("logout kept the account's folder", cli)
		}
	}
	log := windowsLog(t, s, "session.log")
	if strings.Count(log, " login-start\n") != 2 {
		t.Fatal(log)
	}
}

func lineSessionOnly(t *testing.T, cli cliworker.CLI) *windowsSession {
	t.Helper()
	s := testWindowsSession(t)
	exe, err := os.Executable()
	if err != nil {
		t.Fatal(err)
	}
	body, err := os.ReadFile(exe)
	if err != nil {
		t.Fatal(err)
	}
	dir := filepath.Dir(s.dir)
	name := string(cli) + ".exe"
	if err := s.policy.WriteNew(dir, name, body); err != nil {
		t.Fatal(err)
	}
	s.operations = &cliworker.WindowsNode{Helper: exe}
	if cli == cliworker.Codex {
		s.operations.Codex = filepath.Join(dir, name)
	} else {
		s.operations.Grok = filepath.Join(dir, name)
	}
	return s
}

func lineTurnFinal(t *testing.T, ctx context.Context, client *cliworker.Remote, spec cliworker.NodeTurnSpec) cliworker.Event {
	t.Helper()
	guard := cliworker.NewNodeEventGuard(spec.CLI, spec.Session, "", nil)
	for after := 0; ; {
		events, done, next, err := client.NodeEventsUpTo(ctx, testAccount, spec.ID, after, guard)
		if err != nil {
			t.Fatal(err)
		}
		if done {
			return events[len(events)-1]
		}
		after = next
	}
}

func awaitLineQuestion(t *testing.T, ctx context.Context, client *cliworker.Remote, spec cliworker.NodeTurnSpec) string {
	t.Helper()
	var id string
	awaitGate(t, string(spec.CLI)+" approval", func() bool {
		qs, err := client.NodePermissions(ctx, testAccount, spec.Conversation)
		if err != nil || len(qs) != 1 || qs[0].Turn != spec.ID {
			return false
		}
		id = qs[0].ID
		return true
	})
	return id
}

func TestWindowsGateOneLineCLIAloneRunsToolTurns(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	for _, cli := range []cliworker.CLI{cliworker.Codex, cliworker.Grok} {
		t.Run(string(cli), func(t *testing.T) {
			s := lineSessionOnly(t, cli)
			h := sessionHarness(t, s)
			gate := serveRelayGate(t, &nodeRig{t: t, harness: h}, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{"ok":true}`) })
			client, _ := sessionClient(t, h, 1)
			ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
			defer cancel()
			spec := lineSpec(cli, "alone", 40)
			if _, err := client.StartNodeTurn(ctx, spec); err != nil {
				t.Fatal("start", err)
			}
			if err := client.NodeAnswer(ctx, testAccount, spec.Conversation, awaitLineQuestion(t, ctx, client, spec), true); err != nil {
				t.Fatal(err)
			}
			if last := lineTurnFinal(t, ctx, client, spec); last.Status != cliworker.StatusOK || last.Text != "allow" {
				t.Fatal(last)
			}
			if calls := gate.seen(); len(calls) != 1 || calls[0].token != spec.ToolsToken {
				t.Fatal("wrong relay calls", len(calls))
			}
		})
	}
}

func TestWindowsGateLineTurnsLeaveNoPrivateFilesAfterAnyEnd(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := lineSession(t)
	h := sessionHarness(t, s)
	serveRelayGate(t, &nodeRig{t: t, harness: h}, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{"ok":true}`) })
	client, _ := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 90*time.Second)
	defer cancel()
	a := testAccount
	left := func() []string {
		files, err := filepath.Glob(filepath.Join(filepath.Dir(s.dir), "work", "*", "tmp", "*"))
		if err != nil {
			t.Fatal(err)
		}
		return files
	}
	for n, cli := range []cliworker.CLI{cliworker.Codex, cliworker.Grok} {
		conversation := int64(50 + n)
		finished := lineSpec(cli, string(cli)+"-finished", conversation)
		if _, err := client.StartNodeTurn(ctx, finished); err != nil {
			t.Fatal(err)
		}
		if err := client.NodeAnswer(ctx, a, conversation, awaitLineQuestion(t, ctx, client, finished), false); err != nil {
			t.Fatal(err)
		}
		if last := lineTurnFinal(t, ctx, client, finished); last.Status != cliworker.StatusOK {
			t.Fatal(last)
		}
		awaitGate(t, "no private files after a finished turn", func() bool { return len(left()) == 0 })

		failed := lineSpec(cli, string(cli)+"-failed", conversation)
		failed.Prompt = "something else"
		if _, err := client.StartNodeTurn(ctx, failed); err != nil {
			t.Fatal(err)
		}
		if last := lineTurnFinal(t, ctx, client, failed); last.Status != cliworker.StatusFailed {
			t.Fatal(last)
		}
		awaitGate(t, "no private files after a failed turn", func() bool { return len(left()) == 0 })

		stopped := lineSpec(cli, string(cli)+"-stopped", conversation)
		if _, err := client.StartNodeTurn(ctx, stopped); err != nil {
			t.Fatal(err)
		}
		awaitLineQuestion(t, ctx, client, stopped)
		if over, err := client.StopNodeTurn(ctx, a, stopped.ID); err != nil || !over {
			t.Fatal(over, err)
		}
		if last := lineTurnFinal(t, ctx, client, stopped); last.Status != cliworker.StatusStopped {
			t.Fatal(last)
		}
		awaitGate(t, "no private files after a stopped turn", func() bool { return len(left()) == 0 })
	}
}

func TestWindowsGateLineTurnThatLeavesPrivateFilesHasOneEndInTheLog(t *testing.T) {
	if !runFilteredNode(t) {
		return
	}
	s := lineSession(t)
	h := sessionHarness(t, s)
	serveRelayGate(t, &nodeRig{t: t, harness: h}, func(relayCall) (int, []byte) { return http.StatusOK, []byte(`{"ok":true}`) })
	client, _ := sessionClient(t, h, 1)
	ctx, cancel := context.WithTimeout(t.Context(), 60*time.Second)
	defer cancel()
	stuck := lineSpec(cliworker.Grok, "stuck", 60)
	if _, err := client.StartNodeTurn(ctx, stuck); err != nil {
		t.Fatal(err)
	}
	question := awaitLineQuestion(t, ctx, client, stuck)
	private, err := filepath.Glob(filepath.Join(filepath.Dir(s.dir), "work", "*", "tmp", "*"))
	if err != nil || len(private) != 1 {
		t.Fatalf("the turn's private folder: %v %v", private, err)
	}
	held, err := s.policy.Lock(private[0], "held")
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = held.Close() }()
	if err := client.NodeAnswer(ctx, testAccount, stuck.Conversation, question, false); err != nil {
		t.Fatal(err)
	}
	if last := lineTurnFinal(t, ctx, client, stuck); last.Status != cliworker.StatusFailed || !strings.Contains(last.Text, "private files") {
		t.Fatal(last)
	}
	live := lineSpec(cliworker.Grok, "live", 61)
	if _, err := client.StartNodeTurn(ctx, live); err != nil {
		t.Fatal(err)
	}
	awaitLineQuestion(t, ctx, client, live)
	log := windowsLog(t, s, "session.log")
	if strings.Count(log, " turn-start\n") != 2 || strings.Count(log, " turn-failed\n") != 1 || strings.Contains(log, " turn-finished\n") || len(openInSession(log)) != 1 {
		t.Fatalf("one turn ended and one runs, but the log says:\n%s", log)
	}
	if over, err := client.StopNodeTurn(ctx, testAccount, live.ID); err != nil || !over {
		t.Fatal(over, err)
	}
}
