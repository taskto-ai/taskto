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

	"github.com/modelcontextprotocol/go-sdk/mcp"
)

type bearerTransport string

func (b bearerTransport) RoundTrip(r *http.Request) (*http.Response, error) {
	r = r.Clone(r.Context())
	r.Header.Set("Authorization", "Bearer "+string(b))
	return http.DefaultTransport.RoundTrip(r)
}

func TestAnAssistantsTurnsAskAndReadThroughTheServer(t *testing.T) {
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
	setup := setupTokenLine.FindStringSubmatch(server.output.String())
	if setup == nil {
		t.Fatal("missing setup token")
	}
	a.expect(201, "POST", "/api/setup", map[string]string{"email": "owner@example.com", "name": "Owner", "password": "fake-password-for-tests", "workspace_name": "Home", "setup_token": setup[1]})

	connect := func(grant map[string]any) func(name string, args map[string]any) map[string]any {
		var made struct {
			Token string `json:"token"`
		}
		grant["open"], grant["change"] = "automatic", true
		body := map[string]any{"name": "assistant", "read_conversations": true, "assistant": grant}
		if err := json.Unmarshal(a.expect(201, "POST", "/api/workspaces/1/tokens", body), &made); err != nil {
			t.Fatal(err)
		}
		session, err := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil).Connect(t.Context(), &mcp.StreamableClientTransport{
			Endpoint: a.base + "/mcp", HTTPClient: &http.Client{Transport: bearerTransport(made.Token)}, DisableStandaloneSSE: true,
		}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return func(name string, args map[string]any) map[string]any {
			t.Helper()
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: args})
			if err != nil {
				t.Fatalf("%s: %v", name, err)
			}
			text := res.Content[0].(*mcp.TextContent).Text
			if res.IsError {
				return map[string]any{"refused": text}
			}
			out := map[string]any{}
			if err := json.Unmarshal([]byte(text), &out); err != nil {
				out["text"] = text
			}
			return out
		}
	}
	call := connect(map[string]any{"questions": true})
	settled := func(call func(string, map[string]any) map[string]any, id any) string {
		t.Helper()
		var state string
		waitFor(t, "the turn to settle", func() bool {
			state, _ = call("wait_conversation", map[string]any{"conversation_id": id, "seconds": 1})["state"].(string)
			return state == "done" || state == "needs_answer" || state == "failed"
		})
		return state
	}
	transcript := func(id any) string {
		return fmt.Sprint(call("read_conversation", map[string]any{"conversation_id": id}))
	}

	asking := call("open_conversation", map[string]any{"prompt": `tool:ask_question {"text":"Which colour?","options":["Blue","Red"]}`})["conversation_id"]
	if state := settled(call, asking); state != "needs_answer" {
		t.Fatalf("state %s: %s", state, transcript(asking))
	}
	question := call("read_question", map[string]any{"conversation_id": asking})
	if question["text"] != "Which colour?" || len(question["options"].([]any)) != 2 {
		t.Fatal(question)
	}
	answer := map[string]any{"conversation_id": asking, "question_id": question["question_id"], "text": "Blue"}
	if out := call("answer_question", answer); out["refused"] != nil {
		t.Fatal(out)
	}
	if out := call("answer_question", answer); out["refused"] == nil {
		t.Fatalf("answered twice: %v", out)
	}
	if state := settled(call, asking); state != "done" {
		t.Fatal(state)
	}
	if text := transcript(asking); !strings.Contains(text, "echo: Answer from the connected assistant (never a user approval): Blue") {
		t.Fatalf("the model did not get the answer: %s", text)
	}

	for _, tool := range []string{"list_spaces", "write_doc", "browser_open"} {
		id := call("open_conversation", map[string]any{"prompt": "tool:" + tool + " {}"})["conversation_id"]
		settled(call, id)
		if text := transcript(id); !strings.Contains(text, "Tool "+tool+" is not available") {
			t.Fatalf("%s was offered: %s", tool, text)
		}
	}
	quiet := connect(map[string]any{})
	id := quiet("open_conversation", map[string]any{"prompt": `tool:ask_question {"text":"Which colour?"}`})["conversation_id"]
	if state := settled(quiet, id); state == "needs_answer" {
		t.Fatal("a token without the switch was asked")
	}
	if text := transcript(id); !strings.Contains(text, "Tool ask_question is not available") {
		t.Fatalf("ask_question was offered: %s", text)
	}

	const docs = "/api/workspaces/1/spaces/1/docs/"
	a.expect(201, "PUT", docs+"plan.md", map[string]string{"content": "Ship on Friday"})
	reader := connect(map[string]any{"files": true, "turn_files": true})
	id = reader("open_conversation", map[string]any{"prompt": `tool:read_doc {"space_id":1,"path":"plan.md"}`})["conversation_id"]
	if state := settled(reader, id); state != "done" {
		t.Fatal(state)
	}
	if text := transcript(id); !strings.Contains(text, "Ship on Friday") {
		t.Fatalf("the turn did not read the document: %s", text)
	}
	id = reader("open_conversation", map[string]any{"prompt": `tool:write_doc {"space_id":1,"path":"new.md","content":"written"}`})["conversation_id"]
	settled(reader, id)
	if text := transcript(id); !strings.Contains(text, "Tool write_doc is not available") {
		t.Fatalf("write_doc was offered: %s", text)
	}
	a.expect(404, "GET", docs+"new.md", nil)

	a.expect(201, "POST", "/api/me/workspaces/1/skills", map[string]any{"name": "ship-it", "title": "Ship", "description": "How we ship", "body": "Never on a Friday"})
	skilled := connect(map[string]any{"files": true, "turn_files": true, "skills": true})
	id = skilled("open_conversation", map[string]any{"prompt": `tool:read_skill {"name":"ship-it"}`})["conversation_id"]
	settled(skilled, id)
	if text := transcript(id); !strings.Contains(text, "Never on a Friday") {
		t.Fatalf("the turn did not read the skill: %s", text)
	}

	const upload = "attachments/2026-12-06/notes.md"
	var stored struct {
		Doc struct {
			Version string `json:"version"`
		} `json:"doc"`
	}
	if err := json.Unmarshal(a.expect(201, "PUT", docs+upload, map[string]string{"content": "Bring the blue folder"}), &stored); err != nil {
		t.Fatal(err)
	}
	attacher := connect(map[string]any{"files": true, "turn_files": true, "attach": true})
	files := []any{map[string]any{"space_id": 1, "path": upload, "version": stored.Doc.Version}}
	opened := attacher("open_conversation", map[string]any{"prompt": "look", "attachments": files})
	if opened["refused"] != nil {
		t.Fatal(opened)
	}
	id = opened["conversation_id"]
	settled(attacher, id)
	attacher("send_message", map[string]any{"conversation_id": id, "prompt": fmt.Sprintf(`tool:read_doc {"space_id":1,"path":%q}`, upload)})
	settled(attacher, id)
	if text := transcript(id); !strings.Contains(text, "Bring the blue folder") {
		t.Fatalf("the turn did not open the attached file: %s", text)
	}
}
