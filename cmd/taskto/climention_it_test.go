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

func TestAMentionThatLandsDuringACLITurnsFallbackKeepsItsModel(t *testing.T) {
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

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := &api{t: t, base: "http://" + addr, http: &http.Client{Jar: jar}}
	token := setupTokenLine.FindStringSubmatch(server.output.String())
	if token == nil {
		t.Fatal("the server logged no setup token")
	}
	var me struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
		Workspaces []struct {
			ID int64 `json:"id"`
		} `json:"workspaces"`
	}
	if err := json.Unmarshal(owner.expect(http.StatusCreated, http.MethodPost, "/api/setup", map[string]string{
		"email": "owner@example.com", "name": "Owner", "password": "fake-password-for-tests", "workspace_name": "Home",
		"setup_token": token[1],
	}), &me); err != nil {
		t.Fatal(err)
	}
	ownerID, ws := me.User.ID, me.Workspaces[0].ID

	for _, cli := range []string{"claude", "codex"} {
		owner.expect(http.StatusOK, http.MethodPost, "/api/me/cli-accounts/"+cli+"/login", map[string]any{})
		if cli == "claude" {
			owner.expect(http.StatusAccepted, http.MethodPost, "/api/me/cli-accounts/claude/login/code", map[string]string{"code": clitest.GoodCode})
		} else {
			clitest.Approve(t, homeOf(t, layout, ownerID).Config(cliworker.CLI(cli)))
		}
		waitFor(t, cli+" to connect", func() bool {
			var list struct {
				Accounts []struct {
					CLI   string `json:"cli"`
					State string `json:"state"`
				} `json:"accounts"`
			}
			if err := json.Unmarshal(owner.expect(http.StatusOK, http.MethodGet, "/api/me/cli-accounts", nil), &list); err != nil {
				t.Fatal(err)
			}
			for _, a := range list.Accounts {
				if a.CLI == cli && a.State == "connected" {
					return true
				}
			}
			return false
		})
	}
	owner.expect(http.StatusOK, http.MethodPut, "/api/me/cli-switching", map[string]any{
		"enabled": true, "queue": []map[string]string{{"account": "claude"}, {"account": "codex"}},
	})

	base := fmt.Sprintf("/api/workspaces/%d/conversations", ws)
	var conv struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(owner.expect(http.StatusCreated, http.MethodPost, base, map[string]any{
		"title": "mention", "model": map[string]string{"provider": "cli-claude", "model_id": "default"},
	}), &conv); err != nil {
		t.Fatal(err)
	}
	convBase := fmt.Sprintf("%s/%d", base, conv.ID)
	answers := func() []string {
		status, body := owner.do(http.MethodGet, convBase+"/messages", nil)
		if status != http.StatusOK {
			return nil
		}
		var msgs struct {
			Messages []struct {
				Role string `json:"role"`
				Text string `json:"text"`
			} `json:"messages"`
		}
		if err := json.Unmarshal(body, &msgs); err != nil {
			t.Fatal(err)
		}
		var out []string
		for _, m := range msgs.Messages {
			if m.Role == "assistant" && m.Text != "" {
				out = append(out, m.Text)
			}
		}
		return out
	}

	claude := homeOf(t, layout, ownerID).Config(cliworker.Claude)
	codex := homeOf(t, layout, ownerID).Config(cliworker.Codex)
	clitest.WriteScenario(t, claude, clitest.Scenario{SleepMS: 4000, Fail: "You've hit your usage limit · resets 3pm"})

	owner.expect(http.StatusAccepted, http.MethodPost, convBase+"/messages", map[string]string{"content": "work that hits the limit"})
	waitFor(t, "the CLI to start", func() bool { return len(clitest.Calls(t, claude)) > 0 })

	owner.expect(http.StatusAccepted, http.MethodPost, convBase+"/messages", map[string]string{
		"content": "@[Claude Code](agent:cli-claude/default) the mention lands while the first turn runs",
	})

	waitLong(t, "the mention's own answer", func() bool {
		for _, a := range answers() {
			if strings.Contains(a, "the mention lands while the first turn runs") {
				return true
			}
		}
		return false
	})
	for _, c := range clitest.Calls(t, codex) {
		if strings.Contains(c.Prompt, "stopped part-way") {
			t.Fatalf("the fallback of a turn whose model a mention had changed started Codex: %v", c.Args)
		}
	}
	failed := false
	for _, a := range answers() {
		failed = failed || strings.HasPrefix(a, "You've hit your usage limit")
	}
	if !failed {
		t.Fatal("the first turn did not end with its failure")
	}
}
