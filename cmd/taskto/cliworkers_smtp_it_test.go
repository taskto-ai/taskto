//go:build unix

package main

import (
	"encoding/hex"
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
	"taskto.ai/taskto/internal/db"
)

func TestASavedSMTPPasswordIsNotReachableByACLITurn(t *testing.T) {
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
	canary := "canary-" + "smtp-" + "password-for-the-cli-turn"
	dataDir := filepath.Join(dir, "data")
	server, addr := startServer(t, bin, "-addr", "127.0.0.1:0", "-data-dir", dataDir, "-agent", "-agent-entry", entry,
		"-insecure-cookies", "-cli-workers", "local-unsafe")
	layout := cliworker.Layout{Root: filepath.Join(dataDir, "cli")}

	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := &api{t: t, base: "http://" + addr, http: &http.Client{Jar: jar}}
	var me struct {
		User struct {
			ID int64 `json:"id"`
		} `json:"user"`
		Workspaces []struct {
			ID int64 `json:"id"`
		} `json:"workspaces"`
	}
	token := setupTokenLine.FindStringSubmatch(server.output.String())
	if token == nil {
		t.Fatal("the server logged no setup token")
	}
	if err := json.Unmarshal(owner.expect(http.StatusCreated, http.MethodPost, "/api/setup", map[string]string{
		"email": "owner@example.com", "name": "Owner", "password": "fake-password-for-tests", "workspace_name": "Home",
		"setup_token": token[1],
	}), &me); err != nil {
		t.Fatal(err)
	}
	ws := me.Workspaces[0].ID

	owner.expect(http.StatusOK, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/server-settings", ws), map[string]any{"changes": []map[string]any{
		{"name": "smtp_host", "value": "mail.example.org"}, {"name": "smtp_from", "value": "taskto@example.org"},
		{"name": "smtp_username", "value": "robot"}, {"name": "smtp_password", "value": canary},
	}})
	if _, body := owner.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/server-settings", ws), nil); strings.Contains(string(body), canary) {
		t.Fatal("the list of settings holds the password")
	}

	owner.expect(http.StatusOK, http.MethodPost, "/api/me/cli-accounts/claude/login", map[string]any{})
	owner.expect(http.StatusAccepted, http.MethodPost, "/api/me/cli-accounts/claude/login/code", map[string]string{"code": clitest.GoodCode})
	waitFor(t, "claude to connect", func() bool {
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
			if a.CLI == "claude" && a.State == "connected" {
				return true
			}
		}
		return false
	})

	planted := "planted-marker-" + "in-the-cli-directory"
	config := homeOf(t, layout, me.User.ID).Config(cliworker.Claude)
	if err := os.WriteFile(filepath.Join(config, "planted.txt"), []byte(planted), 0o600); err != nil {
		t.Fatal(err)
	}
	clitest.WriteScenario(t, config, clitest.Scenario{Probes: []string{"dump"}})

	base := fmt.Sprintf("/api/workspaces/%d/conversations", ws)
	var conv struct {
		ID int64 `json:"id"`
	}
	if err := json.Unmarshal(owner.expect(http.StatusCreated, http.MethodPost, base, map[string]any{
		"title": "dump", "model": map[string]string{"provider": "cli-claude", "model_id": "default"},
	}), &conv); err != nil {
		t.Fatal(err)
	}
	owner.expect(http.StatusAccepted, http.MethodPost, fmt.Sprintf("%s/%d/messages", base, conv.ID), map[string]string{"content": "dump yourself"})
	var answer string
	waitLong(t, "the dump", func() bool {
		var msgs struct {
			Messages []struct {
				Role string `json:"role"`
				Text string `json:"text"`
			} `json:"messages"`
		}
		status, body := owner.do(http.MethodGet, fmt.Sprintf("%s/%d/messages", base, conv.ID), nil)
		if status != http.StatusOK {
			return false
		}
		if err := json.Unmarshal(body, &msgs); err != nil {
			t.Fatal(err)
		}
		for _, m := range msgs.Messages {
			if m.Role == "assistant" && strings.Contains(m.Text, "probe dump: ") {
				answer = m.Text
			}
		}
		return answer != ""
	})
	if !strings.Contains(answer, planted) || !strings.Contains(answer, "PATH=") {
		t.Fatalf("the dump doesn't show the CLI's own environment and directory, so it proves nothing: %.300s", answer)
	}
	if strings.Contains(answer, canary) {
		t.Fatal("the CLI turn's environment, arguments or directory hold the SMTP password")
	}
	sqlDB, err := db.Open(t.Context(), filepath.Join(dataDir, db.FileName))
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = sqlDB.Close() }()
	var sealed []byte
	if err := sqlDB.QueryRow(`SELECT sealed FROM server_settings WHERE name = 'smtp_password'`).Scan(&sealed); err != nil || len(sealed) < 16 {
		t.Fatalf("the sealed row: %d bytes, %v", len(sealed), err)
	}
	if strings.Contains(answer, string(sealed[:16])) || strings.Contains(answer, hex.EncodeToString(sealed[:16])) {
		t.Fatal("the CLI turn holds the sealed password")
	}
	if strings.Contains(server.output.String(), canary) {
		t.Fatal("the server's log holds the password")
	}
}
