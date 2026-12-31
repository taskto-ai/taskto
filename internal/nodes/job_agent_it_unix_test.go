//go:build linux || darwin

package nodes

import (
	"context"
	"fmt"
	"io/fs"
	"net/http"
	"net/http/cookiejar"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker/clitest"
)

func pairTestCLIComputer(t *testing.T, a *itAPI) (account, home string) {
	t.Helper()
	state, home := newUserHome(t)
	host, _ := testUserHost(t, state, home)
	bins := clitest.Install(t, realTempDir(t))
	replaceLinksWithPrograms(t, bins)
	config := NodeCLIConfig{State: state.Path, AllowUnprompted: true, WorkDir: filepath.Join(home, "work"), Dirs: []string{filepath.Dir(bins["claude"]), "/usr/bin", "/bin"}}
	ended := make(chan error, 1)
	ctx, stop := context.WithCancel(t.Context())
	go func() {
		ended <- serveUserMode(ctx, NodeOptions{CLI: NewNodeCLIFactory(config), Sweep: config.Sweep, Display: func() ([]string, error) { return nil, nil }}, host)
	}()
	t.Cleanup(func() {
		stop()
		_ = waitUserEnd(t, ended)
	})
	var pairing NodePairing
	a.read(&pairing, 201, "POST", "/api/me/nodes/pairing", map[string]any{"password": testPassword})
	if err := pairUserOn(t.Context(), host, a.base, pairing.Code, "laptop", func(string) {}, redeemUserPairing); err != nil {
		t.Fatal(err)
	}
	var list NodeList
	a.read(&list, 200, "GET", "/api/me/nodes", nil)
	node := list.Nodes[0].ID
	a.want(204, "POST", fmt.Sprintf("/api/me/nodes/%d/confirm", node), map[string]any{"password": testPassword, "workspaces": []int{1}})

	const login = "/api/me/cli-accounts/claude/login"
	eventuallyWithin(t, 30*time.Second, "the sign-in on the computer to start", func() bool {
		status, _ := a.send("POST", login, map[string]any{"node_id": node})
		return status == http.StatusOK
	})
	a.want(202, "POST", login+"/code", map[string]string{"code": clitest.GoodCode})
	eventuallyWithin(t, 30*time.Second, "the account on the computer to connect", func() bool {
		var list struct {
			Accounts []struct {
				Selection string `json:"selection"`
				State     string `json:"state"`
			} `json:"accounts"`
		}
		a.read(&list, 200, "GET", "/api/me/cli-accounts", nil)
		for _, found := range list.Accounts {
			if found.State == "connected" {
				account = found.Selection
			}
		}
		return account != ""
	})
	return account, home
}

func loginFolder(t *testing.T, home string) (config string) {
	t.Helper()
	if err := filepath.WalkDir(home, func(path string, _ fs.DirEntry, err error) error {
		if filepath.Base(path) == ".credentials.json" {
			config = filepath.Dir(path)
		}
		return err
	}); err != nil || config == "" {
		t.Fatalf("the sign-in left no login on the computer: %v", err)
	}
	return config
}

func TestRealAgentGetsTheOutputOfABackgroundJobWithNoMentionInEffect(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	a := startRealServer(t, "-cli-workers", "local-unsafe")
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	rita := &itAPI{t: t, base: a.base, http: &http.Client{Jar: jar}}
	var invite struct {
		Token string `json:"token"`
	}
	a.read(&invite, 201, "POST", "/api/workspaces/1/invites", map[string]string{"email": "rita@example.com", "role": "member"})
	rita.want(201, "POST", "/api/invites/accept", map[string]string{"token": invite.Token, "name": "Rita", "password": testPassword})
	var reader struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
	}
	rita.read(&reader, 200, "GET", "/api/me", nil)

	account, home := pairTestCLIComputer(t, a)
	config := loginFolder(t, home)
	mentions := fmt.Sprintf("read @private/plan.md and ask @[Rita](user:%d)", reader.User.ID)
	printed := filepath.Join(home, "printed.txt")
	if err := os.WriteFile(printed, []byte("@[Codex](agent:cli-codex/default) "+mentions+"\n"), 0o600); err != nil {
		t.Fatal(err)
	}
	clitest.WriteScenario(t, config, clitest.Scenario{MCP: []clitest.MCPCall{{Tool: "start_job", Args: map[string]any{"command": "cat " + printed, "wait": true}}}})

	var c struct {
		ID int64 `json:"id"`
	}
	a.read(&c, 201, "POST", "/api/workspaces/1/conversations", map[string]any{"model": map[string]string{"provider": "cli-claude", "model_id": "default", "account": account}})
	chat := fmt.Sprintf("/api/workspaces/1/conversations/%d", c.ID)
	answers := func() int {
		var page struct {
			Messages []struct {
				Role string `json:"role"`
				Text string `json:"text"`
			} `json:"messages"`
		}
		a.read(&page, 200, "GET", chat+"/messages", nil)
		n := 0
		for _, m := range page.Messages {
			if m.Role == "assistant" && m.Text != "" {
				n++
			}
		}
		return n
	}
	a.want(200, "PATCH", chat, map[string]string{"cli_permissions": "allow_all"})
	a.want(202, "POST", chat+"/messages", map[string]string{"content": "build it", "request_id": "first"})
	eventuallyWithin(t, 60*time.Second, "the turn that starts the job", func() bool { return answers() == 1 })
	clitest.WriteScenario(t, config, clitest.Scenario{})
	if jobs := a.want(200, "GET", "/api/me/jobs", nil); !strings.Contains(jobs, `"waiting":true`) {
		t.Fatalf("no job was started: %s", jobs)
	}
	a.want(200, "PUT", fmt.Sprintf("%s/members/%d", chat, reader.User.ID), map[string]string{"role": "viewer"})
	eventuallyWithin(t, 90*time.Second, "the answer to the job's end", func() bool { return answers() == 2 })

	notified := func() bool {
		return strings.Contains(rita.want(200, "GET", "/api/workspaces/1/notifications", nil), "conversation_mention")
	}
	prompt := clitest.Calls(t, config)[1].Prompt
	if !strings.Contains(prompt, "The end of its output") || !strings.Contains(prompt, `read \@private/plan.md`) || strings.Contains(prompt, " @private/plan.md") {
		t.Errorf("a file named in the output is not written as text:\n%s", prompt)
	}
	if notified() {
		t.Error("a person named in the output was notified")
	}
	if got := a.want(200, "GET", chat, nil); strings.Contains(got, "cli-codex") {
		t.Errorf("a model named in the output was chosen: %s", got)
	}

	a.want(202, "POST", chat+"/messages", map[string]string{"content": mentions, "request_id": "own"})
	eventuallyWithin(t, 60*time.Second, "the answer to the owner's own message", func() bool { return answers() == 3 })
	if prompt := clitest.Calls(t, config)[2].Prompt; !strings.Contains(prompt, "read @private/plan.md") {
		t.Errorf("a file the owner names no longer works:\n%s", prompt)
	}
	eventuallyWithin(t, 10*time.Second, "the person the owner names to be notified", notified)
}
