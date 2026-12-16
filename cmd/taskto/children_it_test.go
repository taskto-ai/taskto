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

	"taskto.ai/taskto/internal/conversations"
)

func TestChildConversationsThroughTheServer(t *testing.T) {
	if os.Getenv("TASKTO_AGENT_IT") != "1" {
		t.Skip("set TASKTO_AGENT_IT=1 to run the agent sidecar integration tests")
	}
	entry, err := filepath.Abs("../../agent/dist/test-entry.js")
	if err != nil {
		t.Fatal(err)
	}
	dir := shortDataDir(t)
	bin := filepath.Join(dir, "taskto")
	if out, err := exec.CommandContext(t.Context(), "go", "build", "-o", bin, ".").CombinedOutput(); err != nil {
		t.Fatalf("%v: %s", err, out)
	}
	t.Setenv("TASKTO_AGENT_SCRIPT_TOKENS_PER_SECOND", "0")
	server, addr := startServer(t, bin, "-addr", "127.0.0.1:0", "-data-dir", filepath.Join(dir, "data"), "-agent", "-agent-entry", entry, "-insecure-cookies")
	jar, err := cookiejar.New(nil)
	if err != nil {
		t.Fatal(err)
	}
	a := &api{t: t, base: "http://" + addr, http: &http.Client{Jar: jar}}
	token := setupTokenLine.FindStringSubmatch(server.output.String())
	if token == nil {
		t.Fatal("missing setup token")
	}
	a.expect(201, "POST", "/api/setup", map[string]string{"email": "owner@example.com", "name": "Owner", "password": "fake-password-for-tests", "workspace_name": "Home", "setup_token": token[1]})
	const base = "/api/workspaces/1/conversations"
	var parent conversations.Conversation
	if err := json.Unmarshal(a.expect(201, "POST", base, map[string]any{}), &parent); err != nil {
		t.Fatal(err)
	}
	path := fmt.Sprintf("%s/%d", base, parent.ID)
	jobs := []map[string]any{
		{"title": "Choice", "key": "choice", "prompt": `tool:ask_question {"text":"Which colour?","options":["Blue","Red"]}`},
		{"title": "Draft", "key": "draft", "folder": "Launch", "space_id": 1, "prompt": `tool:write_doc {"space_id":1,"path":"Launch/intro.md","content":"Good morning"}`},
		{"title": "Isolated", "key": "isolated", "prompt": `tool:list_spaces {}`},
	}
	body, err := json.Marshal(jobs)
	if err != nil {
		t.Fatal(err)
	}
	a.expect(202, "POST", path+"/messages", map[string]any{"content": "delegate-many:" + string(body), "delegate": true, "request_id": "children-it"})
	read := func() []conversations.ChildStatus {
		var f conversations.Family
		if err := json.Unmarshal(a.expect(200, "GET", path+"/children", nil), &f); err != nil {
			t.Fatal(err)
		}
		return f.Children
	}
	var choice conversations.ChildStatus
	waitFor(t, "three child conversations", func() bool {
		children := read()
		for _, c := range children {
			if c.State == "needs_you" {
				choice = c
			}
		}
		return len(children) == 3 && choice.Question != nil
	})
	if choice.Question.Text != "Which colour?" || len(choice.Question.Options) != 2 {
		t.Fatal(choice)
	}
	answer := conversations.ChildAction{ID: choice.ID, Round: choice.Round, Text: "Blue"}
	a.expect(204, "POST", path+"/children/answer", answer)
	a.expect(409, "POST", path+"/children/answer", answer)
	waitFor(t, "the joined result", func() bool { return read()[0].Joined })
	for _, c := range read() {
		if c.Delegation != choice.Delegation || !c.Joined || c.AnswerEntry <= 0 || c.State != "done" {
			t.Fatal(c)
		}
		switch c.Title {
		case "Choice":
			if c.Round != 2 || c.Reply != "echo: Blue" {
				t.Fatal(c)
			}
		case "Draft":
			if len(c.Files) != 1 || c.Files[0] != "Launch/intro.md" {
				t.Fatal(c)
			}
			a.expect(200, "GET", "/api/workspaces/1/spaces/1/docs/Launch/intro.md", nil)
		case "Isolated":
			if !strings.Contains(c.Reply, "error: not found") {
				t.Fatal(c)
			}
		default:
			t.Fatal(c)
		}
	}
}
