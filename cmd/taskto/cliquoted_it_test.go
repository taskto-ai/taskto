//go:build unix

package main

import (
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

func decodeAs[T any](t *testing.T, raw []byte) T {
	t.Helper()
	var v T
	if err := json.Unmarshal(raw, &v); err != nil {
		t.Fatal(err)
	}
	return v
}

func TestACLIGetsAFileMentionOnlyInTheMessageSentNow(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	entry, err := filepath.Abs("../../agent/dist/index.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDataDir(t)
	bin := filepath.Join(dir, "taskto")
	if out, err := exec.Command("go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	fakes := filepath.Join(dir, "fakes")
	if err := os.Mkdir(fakes, 0o700); err != nil {
		t.Fatal(err)
	}
	clitest.Install(t, fakes)
	t.Setenv("PATH", fakes+string(os.PathListSeparator)+os.Getenv("PATH"))
	dataDir := filepath.Join(dir, "data")
	server, addr := startServer(t, bin, "-addr", "127.0.0.1:0", "-data-dir", dataDir, "-agent", "-agent-entry", entry,
		"-insecure-cookies", "-cli-workers", "local-unsafe")
	layout := cliworker.Layout{Root: filepath.Join(dataDir, "cli")}

	type id struct {
		ID int64 `json:"id"`
	}
	type me struct {
		User id `json:"user"`
	}
	person := func() *api {
		jar, err := cookiejar.New(nil)
		if err != nil {
			t.Fatal(err)
		}
		return &api{t: t, base: "http://" + addr, http: &http.Client{Jar: jar}}
	}
	owner, rita := person(), person()
	token := setupTokenLine.FindStringSubmatch(server.output.String())
	if token == nil {
		t.Fatal("the server logged no setup token")
	}
	ownerID := decodeAs[me](t, owner.expect(http.StatusCreated, http.MethodPost, "/api/setup", map[string]string{
		"email": "owner@example.com", "name": "Owner", "password": "fake-password-for-tests", "workspace_name": "Home", "setup_token": token[1],
	})).User.ID
	invite := decodeAs[struct {
		Token string `json:"token"`
	}](t, owner.expect(http.StatusCreated, http.MethodPost, "/api/workspaces/1/invites", map[string]string{"email": "rita@example.com", "role": "member"}))
	rita.expect(http.StatusCreated, http.MethodPost, "/api/invites/accept", map[string]string{"token": invite.Token, "name": "Rita", "password": "fake-password-for-tests"})
	ritaID := decodeAs[me](t, rita.expect(http.StatusOK, http.MethodGet, "/api/me", nil)).User.ID

	signIn := func(who *api, user int64, cli cliworker.CLI) string {
		who.expect(http.StatusOK, http.MethodPost, "/api/me/cli-accounts/"+string(cli)+"/login", map[string]any{})
		config := homeOf(t, layout, user).Config(cli)
		if cli == cliworker.Claude {
			who.expect(http.StatusAccepted, http.MethodPost, "/api/me/cli-accounts/claude/login/code", map[string]string{"code": clitest.GoodCode})
		} else {
			clitest.Approve(t, config)
		}
		waitFor(t, string(cli)+" to connect", func() bool {
			list := decodeAs[struct {
				Accounts []struct {
					CLI   string `json:"cli"`
					State string `json:"state"`
				} `json:"accounts"`
			}](t, who.expect(http.StatusOK, http.MethodGet, "/api/me/cli-accounts", nil))
			for _, a := range list.Accounts {
				if a.CLI == string(cli) && a.State == "connected" {
					return true
				}
			}
			return false
		})
		return config
	}
	claude, codex := signIn(owner, ownerID, cliworker.Claude), signIn(owner, ownerID, cliworker.Codex)
	ritas := signIn(rita, ritaID, cliworker.Claude)

	const base = "/api/workspaces/1/conversations"
	model := func(cli string) map[string]string {
		return map[string]string{"provider": "cli-" + cli, "model_id": "default"}
	}
	start := func(title string) string {
		c := decodeAs[id](t, owner.expect(http.StatusCreated, http.MethodPost, base, map[string]any{"title": title, "model": model("claude")}))
		return fmt.Sprintf("%s/%d", base, c.ID)
	}
	prompt := func(who *api, config, path string, body map[string]any) string {
		t.Helper()
		before := len(clitest.Calls(t, config))
		answered := func() int {
			page := decodeAs[struct {
				Messages []struct {
					Role string `json:"role"`
					Text string `json:"text"`
				} `json:"messages"`
			}](t, who.expect(http.StatusOK, http.MethodGet, strings.TrimSuffix(strings.Split(path, "/suggestions")[0], "/messages")+"/messages", nil))
			n := 0
			for _, m := range page.Messages {
				if m.Role == "assistant" && m.Text != "" {
					n++
				}
			}
			return n
		}
		had := answered()
		who.expect(http.StatusAccepted, http.MethodPost, path, body)
		waitLong(t, "the answer", func() bool { return answered() > had && len(clitest.Calls(t, config)) > before })
		return clitest.Calls(t, config)[before].Prompt
	}
	check := func(name, got string, live, quoted []string) {
		t.Helper()
		for _, path := range live {
			if !strings.Contains(got, " "+path) {
				t.Errorf("%s: %s no longer works in the message sent now:\n%s", name, path, got)
			}
		}
		for _, path := range quoted {
			if !strings.Contains(got, `\`+path) || strings.Contains(strings.ReplaceAll(got, `\`+path, ""), path) {
				t.Errorf("%s: %s is not written as text:\n%s", name, path, got)
			}
		}
		if len(quoted) > 0 != strings.Contains(got, "stands for a plain at sign") {
			t.Errorf("%s: the note about at signs is wrong:\n%s", name, got)
		}
	}

	handOver := func(name, got string) {
		t.Helper()
		if before, _, ok := strings.Cut(got, "\n\nThe user's new message:"); !ok || !strings.HasSuffix(before, `In the conversation above, \@ stands for a plain at sign.`) {
			t.Errorf("%s: the hand-over doesn't say what \\@ stands for:\n%s", name, got)
		}
	}

	shared := start("shared")
	check("an ordinary message", prompt(owner, claude, shared+"/messages", map[string]any{"content": "read @first.md"}), []string{"@first.md"}, nil)
	owner.expect(http.StatusOK, http.MethodPut, fmt.Sprintf("%s/members/%d", shared, ritaID), map[string]string{"role": "viewer"})
	suggestion := decodeAs[id](t, rita.expect(http.StatusCreated, http.MethodPost, shared+"/suggestions", map[string]string{"content": "see @guest.md"}))
	check("a suggestion", prompt(owner, claude, fmt.Sprintf("%s/suggestions/%d/send", shared, suggestion.ID), map[string]any{}), nil, []string{"@guest.md"})
	check("a suggestion sent again", prompt(owner, claude, shared+"/messages", map[string]any{"content": "see @guest.md", "plain": true}), nil, []string{"@guest.md"})

	owner.expect(http.StatusOK, http.MethodPut, shared+"/model", model("codex"))
	handed := prompt(owner, codex, shared+"/messages", map[string]any{"content": "now @second.md"})
	handOver("another CLI", handed)
	check("a hand-over with an answer that quotes it", handed,
		[]string{"@second.md"}, []string{"@first.md", "@guest.md"})

	copied := fmt.Sprintf("%s/%d", base, decodeAs[id](t, rita.expect(http.StatusCreated, http.MethodPost, shared+"/copy", map[string]any{})).ID)
	rita.expect(http.StatusOK, http.MethodPut, copied+"/model", model("claude"))
	handed = prompt(rita, ritas, copied+"/messages", map[string]any{"content": "now @mine.md"})
	handOver("a copied chat", handed)
	check("a copied chat", handed,
		[]string{"@mine.md"}, []string{"@first.md", "@guest.md", "@second.md"})

	link := "/w/1/conversations/" + shared[strings.LastIndex(shared, "/")+1:]
	check("a linked chat", prompt(owner, claude, start("linking")+"/messages", map[string]any{"content": "with @here.md and " + link}),
		[]string{"@here.md"}, []string{"@first.md", "@guest.md"})
}
