//go:build unix

package main

import (
	"context"
	"encoding/json"
	"fmt"
	"net"
	"net/http"
	"net/http/cookiejar"
	"os"
	"os/exec"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func workerContainer(t *testing.T, dir string) (socket string) {
	t.Helper()
	bins := map[cliworker.CLI]string{}
	for name, path := range clitest.Install(t, t.TempDir()) {
		bins[cliworker.CLI(name)] = path
	}
	worker, err := cliworker.New(cliworker.Config{
		Layout: cliworker.Layout{Root: filepath.Join(dir, "worker")}, Bins: bins, Path: "/usr/bin:/bin",
		StopGrace: time.Second, UnsafePrivileged: privilegedTestMachine(t),
	})
	if err != nil {
		t.Fatal(err)
	}
	t.Cleanup(worker.Close)
	socket = filepath.Join(dir, "worker.sock")
	listener, err := new(net.ListenConfig).Listen(t.Context(), "unix", socket)
	if err != nil {
		t.Fatal(err)
	}
	server := &http.Server{Handler: worker.Handler(), ReadHeaderTimeout: 10 * time.Second}
	go func() { _ = server.Serve(listener) }()
	t.Cleanup(func() { _ = server.Close() })
	return socket
}

func TestADelegatedCodingAgentRunsThroughTheShippedServerAndItsWorker(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	entry, err := filepath.Abs("../../agent/dist/test-entry.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDataDir(t)
	bin := filepath.Join(dir, "taskto")
	if out, err := exec.CommandContext(context.Background(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("go build: %v\n%s", err, out)
	}
	server, addr := startServer(t, bin, "-addr", "127.0.0.1:0", "-data-dir", filepath.Join(dir, "data"), "-agent", "-agent-entry", entry,
		"-insecure-cookies", "-cli-workers", "container", "-cli-worker-socket", workerContainer(t, dir))
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	owner := &api{t: t, base: "http://" + addr, http: &http.Client{Jar: jar}}
	read := func(raw []byte, into any) {
		t.Helper()
		if err := json.Unmarshal(raw, into); err != nil {
			t.Fatal(err)
		}
	}
	token := setupTokenLine.FindStringSubmatch(server.output.String())
	if token == nil {
		t.Fatal("the server logged no setup token")
	}
	var me struct {
		Workspaces []struct {
			ID int64 `json:"id"`
		} `json:"workspaces"`
	}
	read(owner.expect(http.StatusCreated, http.MethodPost, "/api/setup", map[string]string{
		"email": "owner@example.com", "name": "Owner", "password": "fake-password-for-tests", "workspace_name": "Home",
		"setup_token": token[1],
	}), &me)
	owner.expect(http.StatusOK, http.MethodPost, "/api/me/cli-accounts/claude/login", map[string]any{})
	owner.expect(http.StatusAccepted, http.MethodPost, "/api/me/cli-accounts/claude/login/code", map[string]string{"code": clitest.GoodCode})

	base := fmt.Sprintf("/api/workspaces/%d/conversations", me.Workspaces[0].ID)
	var parent struct {
		ID int64 `json:"id"`
	}
	read(owner.expect(http.StatusCreated, http.MethodPost, base, map[string]any{
		"title": "Parent", "model": map[string]string{"provider": "script", "model_id": "script-1"},
	}), &parent)
	chat := fmt.Sprintf("%s/%d", base, parent.ID)
	var offered struct {
		Accounts []struct {
			Account string `json:"account"`
			CLI     string `json:"cli"`
		} `json:"accounts"`
	}
	waitLong(t, "the login to be offered for child chats", func() bool {
		read(owner.expect(http.StatusOK, http.MethodGet, base+"/child-accounts", nil), &offered)
		return len(offered.Accounts) == 1
	})
	owner.expect(http.StatusAccepted, http.MethodPost, chat+"/messages", map[string]any{
		"content":  `delegate-many:[{"title":"Fix","key":"fix","prompt":"fix it","provider":"cli-claude","model_id":"default"}]`,
		"delegate": true, "request_id": "shipped", "coding_account": offered.Accounts[0].Account,
	})
	var family conversations.Family
	waitLong(t, "the coding agent's reply", func() bool {
		read(owner.expect(http.StatusOK, http.MethodGet, chat+"/children", nil), &family)
		if len(family.Children) == 1 && (family.Children[0].State == "failed" || family.Children[0].State == "stopped") {
			t.Fatalf("child = %+v\n%s", family.Children[0], server.output.String())
		}
		return len(family.Children) == 1 && family.Children[0].State == "done"
	})
	if c := family.Children[0]; c.CLI != "claude" || !strings.HasPrefix(c.Reply, "echo: ") || !strings.HasSuffix(c.Reply, "\n\nfix it") || c.Result != "" {
		t.Fatalf("child = %+v", c)
	}
}
