package server

import (
	"bytes"
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/conversations"
)

func TestTheReportOpensTheChatThatAllowsEverythingAndNoAdminReadsWhichItIs(t *testing.T) {
	const chat = 987654321
	var accounts *auth.Service
	s := newStackDB(t, func(o *Options, db *sql.DB) {
		o.AccountsReady = func(a *auth.Service) { accounts = a }
		o.Conversations = conversations.New(db, func(context.Context) (conversations.Runtime, error) { return creatingRuntime{}, nil })
		o.Conversations.SetPolicy(agentpolicy.New(db))
	})
	var lines bytes.Buffer
	mirror, err := audit.StartMirror(t.Context(), s.db, &lines)
	if err != nil {
		t.Fatal(err)
	}
	defer mirror.Close()
	login := s.request(http.MethodPost, "/api/login", map[string]any{"email": "bob@example.com", "password": fakePassword}, sameOrigin(""))
	cookie := sessionCookie(login)
	hash := ""
	for _, c := range login.Result().Cookies() {
		if found, ok := browser.LoginOf(c.Name, c.Value); ok {
			hash = found
		}
	}
	s.exec(`UPDATE conversation_purge_floor SET last_id = ?`, chat-1)
	chats := fmt.Sprintf("/api/workspaces/%d/conversations", s.one)
	if code, made := s.browser(cookie, http.MethodPost, chats, map[string]any{"title": "Quiet plan"}); code != http.StatusCreated || id(made["id"]) != chat {
		t.Fatalf("create = %d %v", code, made)
	}
	if code, body := s.browser(cookie, http.MethodPatch, fmt.Sprintf("%s/%d", chats, chat), map[string]any{"cli_permissions": "allow_all"}); code != http.StatusOK {
		t.Fatalf("allow everything = %d %v", code, body)
	}
	if _, err := accounts.EndAgentBrowserLogins(t.Context(), s.bob.id, []string{hash}); err != nil {
		t.Fatal(err)
	}

	const reports = "/api/me/found-sign-ins"
	mine := s.request(http.MethodGet, reports, nil, sameOrigin(s.bob.cookie)).Body.String()
	for _, want := range []string{fmt.Sprintf(`"conversation":%d`, chat), `"allow_all":true`, `"name":"Quiet plan"`} {
		if !strings.Contains(mine, want) {
			t.Errorf("the report has no %s: %s", want, mine)
		}
	}
	mirror.Close()
	log := fmt.Sprintf("/api/workspaces/%d/audit", s.one)
	for what, body := range map[string]string{
		"the admin's log":           s.request(http.MethodGet, log, nil, sameOrigin(s.alice.cookie)).Body.String(),
		"the admin's export":        s.request(http.MethodGet, log+"/export", nil, sameOrigin(s.alice.cookie)).Body.String(),
		"the log's standard output": lines.String(),
	} {
		if !strings.Contains(body, audit.ConversationPermissionsChanged) {
			t.Errorf("%s has no such event: %s", what, body)
		}
		if strings.Contains(body, fmt.Sprint(chat)) || strings.Contains(body, "conversation_id") || strings.Contains(body, "Quiet plan") {
			t.Errorf("%s says which chat it was", what)
		}
	}
	if others := s.request(http.MethodGet, reports, nil, sameOrigin(s.alice.cookie)).Body.String(); strings.Contains(others, fmt.Sprint(chat)) {
		t.Errorf("another person reads %s", others)
	}
}
