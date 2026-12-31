package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/routines"
)

func (s *stack) assistantSession(raw string) *mcp.ClientSession {
	s.t.Helper()
	client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
	session, err := client.Connect(s.t.Context(), &mcp.StreamableClientTransport{Endpoint: s.mcpURL, HTTPClient: &http.Client{Transport: bearerTransport{raw}}}, nil)
	if err != nil {
		s.t.Fatal(err)
	}
	s.t.Cleanup(func() { _ = session.Close() })
	return session
}

func checkAssistantTools(t *testing.T, session *mcp.ClientSession, want map[string]bool) {
	t.Helper()
	list, err := session.ListTools(t.Context(), nil)
	if err != nil {
		t.Fatal(err)
	}
	got := map[string]bool{}
	for _, d := range list.Tools {
		got[d.Name] = true
	}
	for name, ok := range want {
		if got[name] != ok {
			t.Fatalf("listed %s = %v, want %v", name, got[name], ok)
		}
		if !ok {
			res, err := session.CallTool(t.Context(), &mcp.CallToolParams{Name: name, Arguments: map[string]any{}})
			if err == nil && !res.IsError {
				t.Fatalf("unlisted %s succeeded", name)
			}
		}
	}
}

func TestAssistantScopeAndAdminDemotion(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	g := map[string]any{"open": "automatic", "host": "client.example", "files": true}
	req := map[string]any{"name": "writer", "assistant": g}
	if code, _ := s.browser(s.bob.cookie, "POST", base, req); code != 403 {
		t.Fatal(code)
	}
	g["host"] = "https://bad/path"
	if code, _ := s.browser(s.alice.cookie, "POST", base, req); code != 400 {
		t.Fatal(code)
	}
	g["host"] = "client.example"
	code, made := s.browser(s.alice.cookie, "POST", base, req)
	if code != 201 {
		t.Fatalf("%d %v", code, made)
	}
	raw := made["token"].(string)
	session := s.assistantSession(raw)
	checkAssistantTools(t, session, map[string]bool{"list_spaces": true, "read_doc": true, "write_doc": false, "list_conversations": false, "propose_routine": false})
	if code, _ := s.api(raw, "GET", fmt.Sprintf("/api/workspaces/%d/spaces", s.one), nil); code != 403 {
		t.Fatal(code)
	}
	path := fmt.Sprintf("%s/%d", base, id(made["id"]))
	patch := map[string]any{"read_conversations": true, "scope_revision": made["scope_revision"], "assistant": map[string]any{"open": "blocked", "routines": true}}
	if code, _ := s.api(raw, "PATCH", path, patch); code != 403 {
		t.Fatal(code)
	}
	if code, _ := s.browser(s.bob.cookie, "PATCH", path, patch); code != 404 {
		t.Fatal(code)
	}
	s.exec("UPDATE memberships SET role='member' WHERE workspace_id=? AND user_id=?", s.one, s.alice.id)
	if code, _ := s.browser(s.alice.cookie, "PATCH", path, patch); code != 404 {
		t.Fatal(code)
	}
	checkAssistantTools(t, session, map[string]bool{"open_conversation": false, "read_doc": true})
	_, list := s.browser(s.alice.cookie, "GET", base, nil)
	token := list["tokens"].([]any)[0].(map[string]any)
	if token["last_used_at"] == nil || token["assistant"].(map[string]any)["open"] != "blocked" {
		t.Fatal("demotion or last use missing")
	}
	patch["scope_revision"] = token["scope_revision"]
	patch["assistant"] = g
	if code, _ := s.browser(s.alice.cookie, "PATCH", path, patch); code != 403 {
		t.Fatal(code)
	}
	patch["assistant"] = map[string]any{"open": "blocked", "routines": true}
	patch["password"] = fakePassword
	if code, _ := s.browser(s.alice.cookie, "PATCH", path, patch); code != 204 {
		t.Fatal(code)
	}
	checkAssistantTools(t, session, map[string]bool{"list_conversations": true, "read_doc": false, "propose_routine": true, "open_conversation": false})
	if s.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_scope_changed'`) != 1 ||
		s.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_scope_changed' AND json_extract(details,'$.routines')=1 AND json_extract(details,'$.open')='blocked'`) != 1 {
		t.Fatal("expected only the approved change in the audit log")
	}
	if code, _ := s.browser(s.alice.cookie, "DELETE", path, nil); code != 204 {
		t.Fatal(code)
	}
	if _, err := session.ListTools(t.Context(), nil); err == nil {
		t.Fatal("revoked client listed tools")
	}
}

func TestTheSkillsSwitchIsStoredOnlyWhenOnAndAudited(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	off := map[string]any{"open": "blocked", "skills": false}
	code, made := s.browser(s.alice.cookie, "POST", base, map[string]any{"name": "reader", "assistant": off})
	if code != 201 {
		t.Fatalf("%d %v", code, made)
	}
	stored := func(want int) {
		t.Helper()
		if s.scalar(`SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.skills') IS NOT NULL`) != int64(want) {
			t.Fatalf("the grant's skills switch is stored %d times, want %d", 1-want, want)
		}
	}
	stored(0)
	session := s.assistantSession(made["token"].(string))
	checkAssistantTools(t, session, map[string]bool{"list_skills": false, "read_skill": false})
	path := fmt.Sprintf("%s/%d", base, id(made["id"]))
	patch := map[string]any{"read_conversations": false, "scope_revision": made["scope_revision"], "assistant": map[string]any{"open": "blocked", "skills": true}, "password": fakePassword}
	if code, _ := s.browser(s.bob.cookie, "PATCH", path, patch); code != 404 {
		t.Fatalf("another member turned the switch on: %d", code)
	}
	stored(0)
	if code, _ := s.browser(s.alice.cookie, "PATCH", path, patch); code != 204 {
		t.Fatal(code)
	}
	stored(1)
	checkAssistantTools(t, session, map[string]bool{"list_skills": true, "read_skill": true, "read_doc": false})
	for action, on := range map[string]int{"access_token_created": 0, "access_token_scope_changed": 1} {
		if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action=? AND json_extract(details,'$.skills')=?`, action, on); got != 1 {
			t.Fatalf("%s with skills %d recorded %d times", action, on, got)
		}
	}
}

func TestTheQuestionsSwitchIsStoredOnlyWhenOnAndAudited(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	off := map[string]any{"open": "blocked", "questions": false}
	code, made := s.browser(s.alice.cookie, "POST", base, map[string]any{"name": "reader", "assistant": off})
	if code != 201 {
		t.Fatalf("%d %v", code, made)
	}
	stored := func(want int) {
		t.Helper()
		if s.scalar(`SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.questions') IS NOT NULL`) != int64(want) {
			t.Fatalf("the grant's questions switch is stored %d times, want %d", 1-want, want)
		}
	}
	stored(0)
	session := s.assistantSession(made["token"].(string))
	checkAssistantTools(t, session, map[string]bool{"read_question": false, "answer_question": false})
	path := fmt.Sprintf("%s/%d", base, id(made["id"]))
	patch := map[string]any{"read_conversations": false, "scope_revision": made["scope_revision"], "assistant": map[string]any{"open": "blocked", "questions": true}, "password": fakePassword}
	if code, _ := s.browser(s.bob.cookie, "PATCH", path, patch); code != 404 {
		t.Fatalf("another member turned the switch on: %d", code)
	}
	stored(0)
	if code, _ := s.browser(s.alice.cookie, "PATCH", path, patch); code != 204 {
		t.Fatal(code)
	}
	stored(1)
	checkAssistantTools(t, session, map[string]bool{"read_question": true, "answer_question": false, "list_skills": false})
	for action, on := range map[string]int{"access_token_created": 0, "access_token_scope_changed": 1} {
		if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action=? AND json_extract(details,'$.questions')=?`, action, on); got != 1 {
			t.Fatalf("%s with questions %d recorded %d times", action, on, got)
		}
	}
}

func TestTheTurnFilesSwitchIsStoredOnlyWhenOnAndAudited(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	off := map[string]any{"open": "blocked", "files": true, "turn_files": false}
	code, made := s.browser(s.alice.cookie, "POST", base, map[string]any{"name": "reader", "assistant": off})
	if code != 201 {
		t.Fatalf("%d %v", code, made)
	}
	stored := func(want int) {
		t.Helper()
		if s.scalar(`SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.turn_files') IS NOT NULL`) != int64(want) {
			t.Fatalf("the grant's turn_files switch is stored %d times, want %d", 1-want, want)
		}
	}
	stored(0)
	session := s.assistantSession(made["token"].(string))
	checkAssistantTools(t, session, map[string]bool{"read_question": false, "answer_question": false})
	path := fmt.Sprintf("%s/%d", base, id(made["id"]))
	patch := map[string]any{"read_conversations": false, "scope_revision": made["scope_revision"], "assistant": map[string]any{"open": "blocked", "files": true, "turn_files": true}, "password": fakePassword}
	if code, _ := s.browser(s.bob.cookie, "PATCH", path, patch); code != 404 {
		t.Fatalf("another member turned the switch on: %d", code)
	}
	stored(0)
	if code, _ := s.browser(s.alice.cookie, "PATCH", path, patch); code != 204 {
		t.Fatal(code)
	}
	stored(1)
	checkAssistantTools(t, session, map[string]bool{"read_question": false, "read_doc": true, "list_skills": false})
	for action, on := range map[string]int{"access_token_created": 0, "access_token_scope_changed": 1} {
		if got := s.scalar(`SELECT count(*) FROM audit_events WHERE action=? AND json_extract(details,'$.turn_files')=?`, action, on); got != 1 {
			t.Fatalf("%s with turn_files %d recorded %d times", action, on, got)
		}
	}
}

func TestAssistantSharedReadsRecheckViewer(t *testing.T) {
	rt := &tokenTranscript{}
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		svc := conversations.New(db, func(context.Context) (conversations.Runtime, error) { return rt, nil })
		o.Conversations = svc
		o.Tools.SetConversations(svc)
	})
	idMine := s.conversation(s.one, s.alice.id, 301, "mine")
	shared := s.conversation(s.one, s.bob.id, 302, "visible")
	s.exec("INSERT INTO conversation_members(conversation_id,user_id,role) VALUES(?,?,'viewer')", shared, s.alice.id)
	code, made := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "reader", "assistant": map[string]any{"open": "blocked", "shared": true}})
	if code != 201 {
		t.Fatal(code)
	}
	raw := made["token"].(string)
	session := s.assistantSession(raw)
	checkAssistantTools(t, session, map[string]bool{"list_shared_conversations": true, "read_shared_conversation": true, "read_conversation": false, "search_conversations": false, "send_message": false})
	got := s.toolOK(raw, "list_shared_conversations", map[string]any{})
	if rows := got["conversations"].([]any); len(rows) != 1 || rows[0].(map[string]any)["title"] != "visible" {
		t.Fatal(got)
	}
	read := func(id int64) (bool, string) {
		_, refused, body := s.tool(raw, "read_shared_conversation", map[string]any{"conversation_id": id})
		return refused, body
	}
	if refused, _ := read(idMine); !refused {
		t.Fatal("read private")
	}
	if refused, text := read(shared); refused || !strings.Contains(text, "zanzibar") {
		t.Fatal(text)
	}
	rt.beforeReply = func() { s.exec("DELETE FROM conversation_members WHERE conversation_id=?", shared) }
	if refused, text := read(shared); !refused || strings.Contains(text, "zanzibar") {
		t.Fatal(text)
	}
}

func TestAssistantRoutineWriteIsRefusedWhenRevokedBeforeItsTransaction(t *testing.T) {
	var beforeWrite func()
	s := newStackDB(t, func(o *Options, d *sql.DB) {
		clock := func() time.Time {
			if beforeWrite != nil {
				beforeWrite()
			}
			return time.Now()
		}
		svc := routines.New(d).WithClock(clock)
		o.Routines = svc
		o.Tools = agenttools.New(agenttools.Options{DB: d, Access: access.New(d, nil), Routines: svc, Policy: agentpolicy.New(d)})
	})
	code, made := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "planner", "assistant": map[string]any{"open": "blocked", "routines": true}})
	if code != 201 {
		t.Fatal(code)
	}
	raw := made["token"].(string)
	args := map[string]any{"title": "Overdue", "prompt": "Summarize my overdue cards.", "notify": "agent",
		"calendar": map[string]any{"days": []string{"mon"}, "at": "08:00"}}
	if _, refused, text := s.tool(raw, "propose_routine", args); refused {
		t.Fatal(text)
	}
	if s.scalar(`SELECT count(*) FROM routines`) != 1 {
		t.Fatal("a live grant made no routine")
	}
	beforeWrite = func() {
		beforeWrite = nil
		s.exec("DELETE FROM access_tokens WHERE id=?", id(made["id"]))
	}
	_, refused, text := s.tool(raw, "propose_routine", args)
	if !refused || !strings.Contains(text, "assistant access changed") {
		t.Fatalf("revoked write = %v %s", refused, text)
	}
	if n := s.scalar(`SELECT count(*) FROM routines`); n != 1 {
		t.Fatalf("%d routines after a revoked write, want 1", n)
	}
}

func TestAssistantRefusedRESTRequestRecordsNoUse(t *testing.T) {
	s := newStack(t)
	code, made := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "client", "assistant": map[string]any{"open": "blocked", "files": true}})
	if code != 201 {
		t.Fatal(code)
	}
	raw := made["token"].(string)
	if code, _ := s.api(raw, "GET", fmt.Sprintf("/api/workspaces/%d/spaces", s.one), nil); code != 403 {
		t.Fatal(code)
	}
	if s.scalar(`SELECT count(*) FROM access_tokens WHERE last_used_at IS NOT NULL`) != 0 ||
		s.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_used'`) != 0 {
		t.Fatal("a refused request recorded a use")
	}
	checkAssistantTools(t, s.assistantSession(raw), map[string]bool{"list_spaces": true})
	if s.scalar(`SELECT count(*) FROM access_tokens WHERE last_used_at IS NOT NULL`) != 1 ||
		s.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_used'`) != 1 {
		t.Fatal("an MCP request recorded no use")
	}
}

func (s *stack) mcpCall(raw, method, body string) int {
	s.t.Helper()
	req, err := http.NewRequestWithContext(s.t.Context(), method, s.mcpURL, strings.NewReader(body))
	if err != nil {
		s.t.Fatal(err)
	}
	req.Header.Set("Authorization", "Bearer "+raw)
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Accept", "application/json, text/event-stream")
	res, err := http.DefaultClient.Do(req)
	if err != nil {
		s.t.Fatal(err)
	}
	_ = res.Body.Close()
	return res.StatusCode
}

func TestAssistantTokenUseIsRecordedOnlyForAcceptedCalls(t *testing.T) {
	s, _ := assistantStack(t)
	raw, made := s.makeAssistant("automatic")
	token := id(made["id"])
	used := func() (lastUsed int64, events int64) {
		return s.scalar("SELECT last_used_at IS NOT NULL FROM access_tokens WHERE id=?", token),
			s.scalar("SELECT count(*) FROM audit_events WHERE action='access_token_used'")
	}
	if code := s.mcpCall(raw, "GET", ""); code == 200 || code == 401 {
		t.Fatalf("GET /mcp answered %d", code)
	}
	if last, events := used(); last != 0 || events != 0 {
		t.Fatalf("a GET recorded a use: last_used_at set %d, %d events", last, events)
	}
	s.exec("UPDATE memberships SET role='member' WHERE user_id=? AND workspace_id=?", s.alice.id, s.one)
	s.exec("UPDATE access_tokens SET assistant=json_set(assistant,'$.open','automatic') WHERE id=?", token)
	ping := `{"jsonrpc":"2.0","id":1,"method":"ping"}`
	if code := s.mcpCall(raw, "POST", ping); code != 401 {
		t.Fatalf("a call the assistant check refuses answered %d, want 401", code)
	}
	if last, events := used(); last != 0 || events != 0 {
		t.Fatalf("a refused call recorded a use: last_used_at set %d, %d events", last, events)
	}
	s.exec("UPDATE memberships SET role='admin' WHERE user_id=? AND workspace_id=?", s.alice.id, s.one)
	s.exec("UPDATE access_tokens SET assistant=json_set(assistant,'$.open','automatic') WHERE id=?", token)
	if code := s.mcpCall(raw, "POST", ping); code != 200 {
		t.Fatalf("an accepted call answered %d", code)
	}
	if last, events := used(); last != 1 || events != 1 {
		t.Fatalf("an accepted call recorded last_used_at set %d, %d events, want one of each", last, events)
	}
}
