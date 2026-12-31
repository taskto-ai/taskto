package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"github.com/modelcontextprotocol/go-sdk/mcp"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/routines"
)

type tokenTranscript struct {
	conversations.Runtime
	beforeReply func()
}

func (rt *tokenTranscript) Entries(ctx context.Context, agent, _ int64, _ int) (json.RawMessage, error) {
	messages, err := rt.Messages(ctx, agent)
	if err != nil {
		return nil, err
	}
	entries := make([]map[string]any, len(messages))
	for i, m := range messages {
		entries[i] = map[string]any{"id": i + 1, "kind": "pi.message", "model": []any{map[string]any{"role": m.Role, "content": m.Text}}}
	}
	return json.Marshal(map[string]any{"entries": entries})
}

func (rt *tokenTranscript) Messages(_ context.Context, agent int64) ([]agentrt.Message, error) {
	if rt.beforeReply != nil {
		rt.beforeReply()
	}
	if agent == 304 {
		return []agentrt.Message{{Role: "assistant", Text: strings.Repeat("🎵", 10000)}}, nil
	}
	return []agentrt.Message{
		{Role: "user", Text: fmt.Sprintf("résumé zanzibar %d", agent)},
		{Role: "tool", Text: "private tool result"},
		{Role: "assistant", Text: "reply"},
	}, nil
}

func TestConversationGrantIsPerTokenAndRevokedOnTheSameMCPConnection(t *testing.T) {
	ctx := t.Context()
	rt := &tokenTranscript{}
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		svc := conversations.New(db, func(context.Context) (conversations.Runtime, error) { return rt, nil })
		o.Routines = routines.New(db)
		o.Conversations = svc
		o.Search.SetConversations(svc)
		o.Tools.SetConversations(svc)
	})
	mine := s.conversation(s.one, s.alice.id, 301, "mine")
	shared := s.conversation(s.one, s.bob.id, 302, "shared")
	s.exec(`INSERT INTO conversation_members (conversation_id,user_id,role) VALUES (?,?,'viewer')`, shared, s.alice.id)
	other := s.conversation(s.two, s.alice.id, 303, "elsewhere")
	token, made := s.newToken(s.alice.cookie, s.one, "client")
	sibling, _ := s.newToken(s.alice.cookie, s.one, "client")
	connect := func(raw string) *mcp.ClientSession {
		client := mcp.NewClient(&mcp.Implementation{Name: "test", Version: "1"}, nil)
		session, err := client.Connect(ctx, &mcp.StreamableClientTransport{Endpoint: s.mcpURL, HTTPClient: &http.Client{Transport: bearerTransport{raw}}}, nil)
		if err != nil {
			t.Fatal(err)
		}
		t.Cleanup(func() { _ = session.Close() })
		return session
	}
	session, second := connect(token), connect(sibling)
	check := func(session *mcp.ClientSession, enabled bool) {
		t.Helper()
		list, err := session.ListTools(ctx, nil)
		if err != nil {
			t.Fatal(err)
		}
		tools := map[string]bool{}
		for _, tool := range list.Tools {
			tools[tool.Name] = true
		}
		for name, args := range map[string]map[string]any{
			"list_conversations":   {},
			"read_conversation":    {"conversation_id": mine},
			"search_conversations": {"query": "zanzibar"},
		} {
			if tools[name] != enabled {
				t.Fatalf("listed %s, want %v", name, enabled)
			}
			result, err := session.CallTool(ctx, &mcp.CallToolParams{Name: name, Arguments: args})
			if enabled != (err == nil && !result.IsError) {
				t.Fatalf("enabled %v, %s = %v, %v", enabled, name, result, err)
			}
		}
		if !tools["list_spaces"] || !tools["propose_routine"] || tools["routine_notify"] || tools["activate_routine"] || tools["browser_open"] {
			t.Fatal("unrelated tools changed")
		}
	}
	check(session, false)
	path := fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, id(made["id"]))
	patch := func(enabled bool, revision any) {
		t.Helper()
		if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"read_conversations": enabled, "scope_revision": revision, "password": fakePassword}); code != 204 {
			t.Fatalf("change scope = %d %v", code, body)
		}
	}
	patch(true, made["scope_revision"])
	check(session, true)
	check(second, false)
	for _, name := range []string{"list_conversations", "search_conversations"} {
		args := map[string]any{}
		if name == "search_conversations" {
			args["query"] = "zanzibar"
		}
		_, refused, body := s.tool(token, name, args)
		if refused || !strings.Contains(body, "mine") || strings.Contains(body, "elsewhere") || strings.Contains(body, "shared") {
			t.Fatalf("%s = %s", name, body)
		}
	}
	read := func(conv int64, offset int) (bool, string) {
		_, refused, text := s.tool(token, "read_conversation", map[string]any{"conversation_id": conv, "offset": offset})
		return refused, text
	}
	if refused, text := read(mine, 0); refused || !strings.Contains(text, "résumé zanzibar 301") || !strings.Contains(text, "reply") || strings.Contains(text, "private tool") {
		t.Fatalf("read = %s", text)
	}

	rt.beforeReply = func() {
		s.exec("UPDATE conversations SET trashed_at=round(unixepoch('subsec') * 1000) WHERE id=?", mine)
	}
	if refused, text := read(mine, 0); !refused || strings.Contains(text, "zanzibar") {
		t.Fatalf("trashed during read: %s", text)
	}
	rt.beforeReply = nil
	for _, restore := range []bool{false, true} {
		if restore {
			if status, _ := s.browser(s.alice.cookie, "POST", fmt.Sprintf("/api/workspaces/%d/conversations/%d/restore", s.one, mine), map[string]any{}); status != 204 {
				t.Fatal(status)
			}
		}
		for name, args := range map[string]map[string]any{"list_conversations": {}, "search_conversations": {"query": "zanzibar"}} {
			_, refused, text := s.tool(token, name, args)
			if refused || strings.Contains(text, "mine") != restore {
				t.Fatalf("restore %v %s: %s", restore, name, text)
			}
		}
		if refused, text := read(mine, 0); refused == restore || strings.Contains(text, "zanzibar") != restore {
			t.Fatalf("restore %v read: %s", restore, text)
		}
	}
	if refused, _ := read(mine, 2); !refused {
		t.Fatal("offset inside a character accepted")
	}
	for _, conv := range []int64{shared, other, 9999} {
		if refused, text := read(conv, 0); !refused || !strings.Contains(text, "not found") {
			t.Fatalf("read %d = %s", conv, text)
		}
	}
	archived := s.conversation(s.one, s.alice.id, 304, "archived")
	s.exec(`UPDATE conversations SET archived_at = updated_at WHERE id = ?`, archived)
	firstPage := s.toolOK(token, "read_conversation", map[string]any{"conversation_id": archived})
	offset := id(firstPage["next_offset"])
	secondPage := s.toolOK(token, "read_conversation", map[string]any{"conversation_id": archived, "offset": offset})
	if firstPage["content"].(string)+secondPage["content"].(string) != strings.Repeat("🎵", 10000)+"\n" || secondPage["next_offset"] != nil {
		t.Fatal("transcript pages lost or repeated text")
	}
	for _, suffix := range []string{"/conversations", "/search/conversations", "/routines"} {
		if code, _ := s.api(token, http.MethodGet, fmt.Sprintf("/api/workspaces/%d%s", s.one, suffix), nil); code != 403 {
			t.Fatalf("REST %s = %d", suffix, code)
		}
	}
	_, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), nil)
	first := body["tokens"].([]any)[0].(map[string]any)
	if first["read_conversations"] != true {
		t.Fatal("missing grant in Settings")
	}
	rt.beforeReply = func() { patch(false, first["scope_revision"]) }
	if refused, text := read(mine, 0); !refused || strings.Contains(text, "zanzibar") {
		t.Fatalf("revoked during read = %s", text)
	}
	rt.beforeReply = nil
	check(session, false)
}

func TestATokenCannotReadAChatWithMailOrCalendarResults(t *testing.T) {
	rt := &tokenTranscript{}
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		svc := conversations.New(db, func(context.Context) (conversations.Runtime, error) { return rt, nil })
		o.Routines = routines.New(db)
		o.Conversations = svc
		o.Search.SetConversations(svc)
		o.Tools.SetConversations(svc)
	})
	conv := s.conversation(s.one, s.alice.id, 301, "mine")
	code, made := s.browser(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "client", "read_conversations": true})
	if code != http.StatusCreated {
		t.Fatalf("token = %d %v", code, made)
	}
	token := made["token"].(string)
	reads := map[string]map[string]any{
		"read_conversation":    {"conversation_id": conv},
		"search_conversations": {"query": "zanzibar"},
	}
	for name, args := range reads {
		if _, refused, text := s.tool(token, name, args); refused || !strings.Contains(text, "zanzibar") {
			t.Fatalf("%s before: %s", name, text)
		}
	}
	if _, refused, text := s.tool(token, "list_conversations", map[string]any{}); refused || !strings.Contains(text, "mine") {
		t.Fatalf("list before = %s", text)
	}
	s.exec(`UPDATE conversations SET account_tools = 'on' WHERE id = ?`, conv)
	marked, err := conversations.MarkAccountContent(t.Context(), s.db, conversations.Principal{Conversation: conv, Workspace: s.one, User: s.alice.id}, func(context.Context, *sql.Tx) error { return nil })
	if err != nil || !marked {
		t.Fatalf("marked %v, %v", marked, err)
	}
	for name, args := range reads {
		if _, _, text := s.tool(token, name, args); strings.Contains(text, "zanzibar") {
			t.Fatalf("%s after: %s", name, text)
		}
	}
	if _, refused, text := s.tool(token, "read_conversation", reads["read_conversation"]); !refused || !strings.Contains(text, "not found") {
		t.Fatalf("read after = %s", text)
	}
	if _, refused, text := s.tool(token, "list_conversations", map[string]any{}); refused || strings.Contains(text, "mine") {
		t.Fatalf("list after = %s", text)
	}
	if code, _ := s.api(token, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/conversations/%d/entries", s.one, conv), nil); code != http.StatusForbidden {
		t.Fatalf("the conversation's own route = %d", code)
	}
}

func TestOnlyTheOwnersSessionCanChangeConversationAccessAndEachChangeIsAudited(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	code, made := s.browser(s.alice.cookie, http.MethodPost, base, map[string]any{"name": "client", "read_conversations": true})
	if code != 201 || made["read_conversations"] != true {
		t.Fatalf("create = %d %v", code, made)
	}
	tokenID := id(made["id"])
	path := fmt.Sprintf("%s/%d", base, tokenID)
	change := map[string]any{"scope_revision": made["scope_revision"], "read_conversations": false}
	for _, headers := range [][]func(*http.Request){
		{bearer(made["token"].(string))},
		{bearer(made["token"].(string)), sameOrigin(s.alice.cookie)},
	} {
		if rec := s.request(http.MethodPatch, path, change, headers...); rec.Code != 403 {
			t.Fatalf("bearer PATCH = %d", rec.Code)
		}
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, path, change); code != 404 {
		t.Fatalf("cross-user PATCH = %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.two, tokenID), change); code != 404 {
		t.Fatalf("cross-workspace PATCH = %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"scope_revision": made["scope_revision"]}); code != 400 {
		t.Fatalf("missing permission = %d", code)
	}
	for _, want := range []int{204, 404} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, change); code != want {
			t.Fatalf("PATCH = %d, want %d", code, want)
		}
	}
	for event, want := range map[string]bool{audit.AccessTokenCreated: true, audit.AccessTokenScopeChanged: false} {
		rows, err := audit.List(t.Context(), s.db, audit.Filter{Action: event, Workspace: s.one})
		if err != nil || len(rows) != 1 || rows[0].Details["read_conversations"] != want || *rows[0].ActorID != s.alice.id || *rows[0].TargetID != tokenID {
			t.Fatalf("audit %s = %+v %v", event, rows, err)
		}
	}
}

func TestStaleSettingsCannotEnableReadsOnAReplacementToken(t *testing.T) {
	s := newStack(t)
	_, old := s.newToken(s.alice.cookie, s.one, "client")
	path := fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, id(old["id"]))
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, path, nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d", code)
	}
	_, replacement := s.newToken(s.alice.cookie, s.one, "client")
	if old["id"] != replacement["id"] {
		t.Fatal("expected SQLite to reuse the id")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{
		"read_conversations": true, "scope_revision": old["scope_revision"],
	}); code != http.StatusNotFound {
		t.Fatalf("stale grant = %d", code)
	}
	if s.scalar(`SELECT read_conversations FROM access_tokens WHERE id = ?`, id(old["id"])) != 0 {
		t.Fatal("replacement token gained access")
	}
}

func TestTokenCannotGrantItselfConversationReadsAndAnAuditFailureRollsBack(t *testing.T) {
	s := newStack(t)
	raw, made := s.newToken(s.alice.cookie, s.one, "client")
	tokenID := id(made["id"])
	path := fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, tokenID)
	grant := map[string]any{"scope_revision": made["scope_revision"], "read_conversations": true}
	if code, _ := s.api(raw, http.MethodPatch, path, grant); code != http.StatusForbidden {
		t.Fatalf("self-authorization = %d", code)
	}
	if s.scalar(`SELECT count(*) FROM audit_events WHERE action = ?`, audit.AccessTokenScopeChanged) != 0 {
		t.Fatal("refused grant was audited as a change")
	}
	s.exec(`CREATE TRIGGER refuse_scope_audit BEFORE INSERT ON audit_events
		WHEN NEW.action = 'access_token_scope_changed' BEGIN SELECT RAISE(ABORT, 'no audit'); END`)
	grant["password"] = fakePassword
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, grant); code != http.StatusInternalServerError {
		t.Fatalf("grant with audit unavailable = %d", code)
	}
	if s.scalar(`SELECT count(*) FROM access_tokens WHERE id = ? AND scope_revision = ? AND read_conversations = 0`, tokenID, made["scope_revision"]) != 1 {
		t.Fatal("grant or revision survived rollback")
	}
}
