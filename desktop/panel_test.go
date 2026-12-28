package main

import (
	"encoding/json"
	"errors"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
)

func says(t *testing.T, text string) (*Panel, func() string) {
	t.Helper()
	seen := filepath.Join(t.TempDir(), "seen")
	t.Setenv(fakeSeen, seen)
	t.Setenv(fakeSays, text)
	return testPanel(t, fakeClient(t, "client")), func() string {
		data, _ := os.ReadFile(seen)
		return string(data)
	}
}

type question struct {
	name, runs, reply, shown string
	ask                      func(*Panel) (any, error)
}

func questions() []question {
	return []question{
		{"folders", "node folder list --json", `{"folders":[{"id":"f1","mode":"read-only","label":"a\tb","path":"/x"}]}`, `[{"id":"f1","mode":"read-only","label":"a\tb","path":"/x"}]`,
			func(p *Panel) (any, error) { return p.Folders() }},
		{"no folders", "node folder list --json", `{"folders":[]}`, `[]`, func(p *Panel) (any, error) { return p.Folders() }},
		{"terminal", "node terminal status --json", `{"on":true,"shell":"pwsh"}`, `{"on":true}`, func(p *Panel) (any, error) { return p.Terminal() }},
		{"checks", "node doctor --json", `{"ok":true,"checks":[{"code":"service","result":"ok","what":"it runs","note":"n","fix":"f"}],"status":{"state":"current","tunnel":"connected","written":"2026-01-01T00:00:00Z"}}`,
			`{"ok":true,"checks":[{"id":"service","status":"ok","what":"it runs","note":"n","fix":"f"}]}`, func(p *Panel) (any, error) { return p.Checks() }},
		{"settings", "node settings show --json", `{"settings":[{"key":"updates","value":""}]}`, `[{"key":"updates","value":""}]`, func(p *Panel) (any, error) { return p.Settings() }},
		{"sign-ins", "node clis --json", `{"clis":[{"cli":"codex","installed":true,"state":"unknown"}]}`, `[{"cli":"codex","installed":true,"state":"unknown"}]`, func(p *Panel) (any, error) { return p.SignIns() }},
		{"model", "node model show --json", `{"on":true,"program":"lmstudio","address":"127.0.0.1:1234","key":true}`, `{"on":true,"program":"lmstudio","address":"127.0.0.1:1234","key":true}`,
			func(p *Panel) (any, error) { return p.LocalModel() }},
		{"model check", "node model check --json", `{"state":"answers","models":3}`, `{"state":"answers","models":3}`, func(p *Panel) (any, error) { return p.CheckLocalModel() }},
	}
}

func TestThePanelReadsWhatTheClientAnswers(t *testing.T) {
	for _, q := range questions() {
		t.Run(q.name, func(t *testing.T) {
			panel, seen := says(t, q.reply+"\n")
			got, err := q.ask(panel)
			shown, _ := json.Marshal(got)
			if err != nil || string(shown) != q.shown {
				t.Errorf("%s %v", shown, err)
			}
			if seen() != q.runs+"\n" {
				t.Errorf("it ran %q", seen())
			}
		})
	}
}

func TestAnAnswerThePanelDoesNotKnowIsRefused(t *testing.T) {
	for _, q := range questions() {
		t.Run(q.name, func(t *testing.T) {
			for _, reply := range []string{"", "on\n", "null", "{}", "[]", q.reply + "{}", strings.Replace(q.reply, "{", `{"extra":1,`, 1), "warning\n" + q.reply, q.reply[:len(q.reply)-1]} {
				panel, _ := says(t, reply)
				if got, err := q.ask(panel); !errors.Is(err, errReply) {
					t.Errorf("%q was read as %+v, %v", reply, got, err)
				}
			}
		})
	}
}

func TestTheClientsOwnWordsAreShownAsTheyAre(t *testing.T) {
	for _, q := range questions() {
		t.Run(q.name, func(t *testing.T) {
			panel, _ := says(t, "")
			t.Setenv(fakeFail, "node.json is damaged\n")
			if _, err := q.ask(panel); err == nil || err.Error() != "node.json is damaged" {
				t.Errorf("%v", err)
			}
			t.Setenv(fakeFail, "")
			if _, err := q.ask(panel); !errors.Is(err, errClient) {
				t.Errorf("a client that said nothing: %v", err)
			}
		})
	}
}

func TestChecksThatFailAreStillShown(t *testing.T) {
	panel, _ := says(t, `{"ok":false,"checks":[{"code":"service","result":"failed","what":"it runs","note":"","fix":"start it"}],"status":{"state":"missing"}}`+"\n")
	t.Setenv(fakeFail, "some checks failed")
	got, err := panel.Checks()
	if err != nil || got.OK || len(got.Checks) != 1 || got.Checks[0].Fix != "start it" {
		t.Fatalf("%+v %v", got, err)
	}
}

func TestAnEmptySettingIsUnset(t *testing.T) {
	panel, seen := says(t, "")
	for _, value := range []string{"off", ""} {
		if err := panel.SetSetting("updates", value); err != nil {
			t.Fatal(err)
		}
	}
	if seen() != "node settings set updates off\nnode settings unset updates\n" {
		t.Fatalf("%q", seen())
	}
	t.Setenv(fakeFail, "there is no setting x")
	if err := panel.SetSetting("x", "1"); err == nil || err.Error() != "there is no setting x" {
		t.Fatalf("%v", err)
	}
}

func TestAPairingWithNoReadablePhraseStillStartsTheClient(t *testing.T) {
	for _, reply := range []string{"", "Paired. this phrase: one two three\n", `{"phrase":""}`} {
		panel, _ := says(t, reply)
		if got, err := panel.Pair("https://a.example", testCode); !errors.Is(err, errPhrase) || got != (Pairing{}) {
			t.Errorf("%q: %+v %v", reply, got, err)
		}
		if state, _ := panel.client.snapshot(); state != clientRunning || panel.Overview().Server != "https://a.example" {
			t.Errorf("%q: the paired client is %s", reply, state)
		}
		panel.Stop(false)
	}
}

func TestAPairedComputersPhraseIsShownWhateverFailsAfterIt(t *testing.T) {
	const server = "https://a.example"
	for name, c := range map[string]struct {
		unsaved, unstarted bool
		problem            string
		state              clientState
	}{
		"the save":  {unsaved: true, problem: "not_saved", state: clientRunning},
		"the start": {unstarted: true, problem: "client_failed", state: clientFailed},
		"both":      {unsaved: true, unstarted: true, problem: "client_failed", state: clientFailed},
	} {
		t.Run(name, func(t *testing.T) {
			panel, _ := says(t, `{"phrase":"one two three"}`)
			serve, folder := panel.client.args, filepath.Dir(panel.settings.path)
			if c.unsaved {
				if err := os.WriteFile(folder, nil, 0o600); err != nil {
					t.Fatal(err)
				}
			}
			if c.unstarted {
				panel.client.args = []string{"\x00"}
			}
			if got, err := panel.Pair(server, testCode); err != nil || got.Phrase != "one two three" {
				t.Fatalf("%+v %v", got, err)
			}
			view := panel.Overview()
			if view.Problem != c.problem || view.Client != c.state || view.Server != server {
				t.Fatalf("%+v", view)
			}
			if saved := panel.settings.load().Server; (saved == server) == c.unsaved {
				t.Fatalf("the saved server is %q", saved)
			}
			panel.client.args = serve
			if err := panel.Start(); err != nil {
				t.Fatal(err)
			}
			left := ""
			if c.unsaved {
				left = "not_saved"
			}
			if view = panel.Overview(); view.Problem != left || view.Client != clientRunning {
				t.Fatalf("once the client runs: %+v", view)
			}
			if c.unsaved {
				if err := os.Remove(folder); err != nil {
					t.Fatal(err)
				}
				if err := panel.SetServer(server); err != nil || panel.Overview().Problem != "" {
					t.Fatalf("once the server is saved: %v %+v", err, panel.Overview())
				}
			}
			panel.Stop(false)
		})
	}
}

func TestAPairingThatIsRefusedStartsNothing(t *testing.T) {
	panel, seen := says(t, "")
	t.Setenv(fakeFail, "the code is wrong")
	for _, c := range []struct{ server, code, want string }{
		{"http://a.example", testCode, "server_invalid"},
		{"https://a.example", "--help", "code_invalid"},
		{"https://a.example", testCode, "the code is wrong"},
	} {
		if _, err := panel.Pair(c.server, c.code); err == nil || err.Error() != c.want {
			t.Errorf("%s %s: %v", c.server, c.code, err)
		}
	}
	if state, _ := panel.client.snapshot(); state != clientStopped || strings.Count(seen(), "pair") != 1 || panel.Overview().Server != "" {
		t.Fatalf("%s %q", state, seen())
	}
	if err := os.WriteFile(filepath.Join(panel.stateDir, "credential"), []byte("x"), 0o600); err != nil {
		t.Fatal(err)
	}
	if _, err := panel.Pair("https://a.example", testCode); !errors.Is(err, errPaired) || strings.Count(seen(), "pair") != 1 {
		t.Fatalf("a paired computer: %v", err)
	}
}

func panelErrors(t *testing.T, tag string) map[string]string {
	t.Helper()
	data, err := os.ReadFile("../web/src/desktopPanel/locales/" + tag + "/panel.json")
	if err != nil {
		t.Fatal(err)
	}
	var file struct {
		Panel struct {
			Errors map[string]string `json:"errors"`
		} `json:"panel"`
	}
	if err := json.Unmarshal(data, &file); err != nil {
		t.Fatal(err)
	}
	return file.Panel.Errors
}

func appErrors(t *testing.T) map[string]string {
	t.Helper()
	sources, err := filepath.Glob("*.go")
	if err != nil {
		t.Fatal(err)
	}
	declared, found := regexp.MustCompile(`errors\.New\("([a-z]+(?:_[a-z]+)*)"\)`), map[string]string{}
	for _, path := range sources {
		if strings.HasSuffix(path, "_test.go") {
			continue
		}
		source, err := os.ReadFile(path)
		if err != nil {
			t.Fatal(err)
		}
		for _, match := range declared.FindAllStringSubmatch(string(source), -1) {
			found[match[1]] = path
		}
	}
	return found
}

func TestThePanelExplainsEveryUpdateReason(t *testing.T) {
	bridge, err := os.ReadFile("../web/src/desktopPanel/bridge.ts")
	if err != nil {
		t.Fatal(err)
	}
	for _, tag := range []string{english, portuguese} {
		data, err := os.ReadFile("../web/src/desktopPanel/locales/" + tag + "/panel.json")
		if err != nil {
			t.Fatal(err)
		}
		var file struct {
			Panel struct {
				Updates struct {
					Reasons map[string]string `json:"reasons"`
				} `json:"updates"`
			} `json:"panel"`
		}
		if err := json.Unmarshal(data, &file); err != nil {
			t.Fatal(err)
		}
		reasons := file.Panel.Updates.Reasons
		if len(reasons) != len(updateReasons) {
			t.Errorf("%s explains %d reasons, the app has %d", tag, len(reasons), len(updateReasons))
		}
		for _, reason := range updateReasons {
			if reasons[string(reason)] == "" || !strings.Contains(string(bridge), "'"+string(reason)+"'") {
				t.Errorf("the panel doesn't know %q in %s", reason, tag)
			}
		}
	}
}

func TestTheAppsOwnErrorsAreCodeWords(t *testing.T) {
	known := []error{
		errPaired, errOffer, errUnchecked, errPhrase, errCode, errReply, errClient, errNotSaved, errWindow, errLink, errServer, errPairingOff,
		errServiceUser, errServiceStopped, errServiceProtected, errServiceUnknown, errWorkRunning,
		errAgentChanged, errAgentBusy, errAgentMissing, errAgentUnread, errAgentFailed, errAgentSignIn, errAgentCancelled, errAgentOffersNone, errAgentUnreachable,
		errModelProgram, errModelAddress, errModelKey, errModelContext,
	}
	words := appErrors(t)
	for _, err := range known {
		if words[err.Error()] == "" {
			t.Errorf("%q is not a code word", err)
		}
	}
	for _, tag := range []string{english, portuguese} {
		messages := panelErrors(t, tag)
		for word, path := range words {
			if messages[word] == "" {
				t.Errorf("%s: the panel has no %s message for %q", path, tag, word)
			}
		}
	}
	if text := windowFailure(errServer); strings.Contains(text, "server_invalid") {
		t.Errorf("a code word is shown to a person: %q", text)
	}
}
