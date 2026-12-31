package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

func TestATokensFileToolsAreOnByDefaultAndOnlyAPlainTokenHasThem(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	create := func(req map[string]any) (int, map[string]any) {
		t.Helper()
		return s.browser(s.alice.cookie, http.MethodPost, base, req)
	}
	for name, want := range map[string]map[string]any{
		"default": {"name": "default"},
		"off":     {"name": "off", "file_tools": false},
		"on":      {"name": "on", "file_tools": true},
	} {
		code, made := create(want)
		on := want["file_tools"] != false
		if code != http.StatusCreated || made["file_tools"] != on {
			t.Fatalf("%s: create = %d %v", name, code, made)
		}
		if s.scalar(`SELECT file_tools FROM access_tokens WHERE id = ?`, id(made["id"])) != map[bool]int64{true: 1, false: 0}[on] {
			t.Fatalf("%s: the stored file_tools differs from the reply", name)
		}
		rows, err := audit.List(t.Context(), s.db, audit.Filter{Action: audit.AccessTokenCreated, Workspace: s.one})
		if err != nil || len(rows) == 0 || rows[0].Details["file_tools"] != on || *rows[0].TargetID != id(made["id"]) {
			t.Fatalf("%s: audit = %+v %v", name, rows, err)
		}
	}

	before := s.scalar(`SELECT count(*) FROM access_tokens`)
	for name, req := range map[string]map[string]any{
		"audit:read":   {"name": "siem", "audit_read": true, "file_tools": true},
		"an assistant": {"name": "chat", "assistant": map[string]any{"open": "ask"}, "file_tools": true},
	} {
		if code, body := create(req); code != http.StatusBadRequest {
			t.Fatalf("%s with the file tools: %d %v", name, code, body)
		}
	}
	if s.scalar(`SELECT count(*) FROM access_tokens`) != before {
		t.Fatal("a refused token was made")
	}
	for name, req := range map[string]map[string]any{
		"audit:read":   {"name": "siem", "audit_read": true},
		"an assistant": {"name": "chat", "assistant": map[string]any{"open": "ask"}},
	} {
		if code, made := create(req); code != http.StatusCreated || made["file_tools"] != false {
			t.Fatalf("%s: create = %d %v, want no file tools", name, code, made)
		}
	}
}

func TestOnlyTheOwnerTurnsATokensFileToolsOffAndEachChangeIsAudited(t *testing.T) {
	s := newStack(t)
	raw, made := s.newToken(s.alice.cookie, s.one, "client")
	tokenID := id(made["id"])
	path := fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, tokenID)
	off := map[string]any{"scope_revision": made["scope_revision"], "read_conversations": false, "file_tools": false}
	changes := func() int64 {
		return s.scalar(`SELECT count(*) FROM audit_events WHERE action = ?`, audit.AccessTokenScopeChanged)
	}
	fileTools := func() int64 { return s.scalar(`SELECT file_tools FROM access_tokens WHERE id = ?`, tokenID) }
	refusedOff := func() bool {
		_, refused, text := s.tool(raw, "list_file_sources", map[string]any{})
		return refused && strings.Contains(text, "token_file_tools_off")
	}
	if refusedOff() {
		t.Fatal("a new token's file tools are off")
	}

	if code, _ := s.api(raw, http.MethodPatch, path, off); code != http.StatusForbidden {
		t.Fatalf("the token turning its own file tools off = %d", code)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, path, off); code != http.StatusNotFound {
		t.Fatalf("another member's change = %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.two, tokenID), off); code != http.StatusNotFound {
		t.Fatalf("a change through another workspace = %d", code)
	}
	withAssistant := map[string]any{"scope_revision": made["scope_revision"], "read_conversations": false, "file_tools": true, "assistant": map[string]any{"open": "ask"}}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, withAssistant); code != http.StatusBadRequest {
		t.Fatalf("an assistant with the file tools = %d", code)
	}
	if changes() != 0 || fileTools() != 1 {
		t.Fatal("a refused change was recorded or applied")
	}

	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, off); code != http.StatusNoContent {
		t.Fatalf("turning the file tools off = %d %v", code, body)
	}
	if fileTools() != 0 || !refusedOff() {
		t.Fatal("the token still has the file tools")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, off); code != http.StatusNotFound {
		t.Fatalf("a change with a stale revision = %d", code)
	}
	rows, err := audit.List(t.Context(), s.db, audit.Filter{Action: audit.AccessTokenScopeChanged, Workspace: s.one})
	if err != nil || len(rows) != 1 || rows[0].Details["file_tools"] != false || *rows[0].ActorID != s.alice.id || *rows[0].TargetID != tokenID {
		t.Fatalf("audit = %+v %v", rows, err)
	}

	code, chat := s.browser(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "chat", "assistant": map[string]any{"open": "ask"}})
	if code != http.StatusCreated {
		t.Fatalf("assistant token = %d %v", code, chat)
	}
	chatPath := fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, id(chat["id"]))
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, chatPath, map[string]any{
		"scope_revision": chat["scope_revision"], "read_conversations": false, "file_tools": true,
	}); code != http.StatusBadRequest || body["code"] != "bad_request" {
		t.Fatalf("the file tools on an assistant's token = %d %v", code, body)
	}
	if changes() != 1 || s.scalar(`SELECT file_tools FROM access_tokens WHERE id = ?`, id(chat["id"])) != 0 ||
		s.scalar(`SELECT count(*) FROM access_tokens WHERE id = ? AND scope_revision = ?`, id(chat["id"]), chat["scope_revision"]) != 1 {
		t.Fatal("a refused change on an assistant's token was recorded or applied")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, chatPath, nil); code != http.StatusNoContent {
		t.Fatalf("revoke = %d", code)
	}

	_, list := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), nil)
	tokens, _ := list["tokens"].([]any)
	if len(tokens) != 1 || tokens[0].(map[string]any)["file_tools"] != false {
		t.Fatalf("token list = %v", list)
	}
	revision := tokens[0].(map[string]any)["scope_revision"]
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, map[string]any{"scope_revision": revision, "read_conversations": true, "password": fakePassword}); code != http.StatusNoContent {
		t.Fatalf("a change without file_tools = %d", code)
	}
	if fileTools() != 0 {
		t.Fatal("a change that left file_tools out turned the file tools back on")
	}
}
