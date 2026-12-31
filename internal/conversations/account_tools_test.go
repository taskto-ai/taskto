package conversations

import (
	"context"
	"database/sql"
	"errors"
	"fmt"
	"net/http"
	"slices"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/audit/audittest"
)

func (e *env) accountTools(id int64) string {
	e.t.Helper()
	var state string
	if err := e.db.QueryRow(`SELECT account_tools FROM conversations WHERE id = ?`, id).Scan(&state); err != nil {
		e.t.Fatal(err)
	}
	return state
}

func allowRelease(context.Context, *sql.Tx) error { return nil }

func (e *env) markAccountContent(c Conversation, owner int64) bool {
	e.t.Helper()
	marked, err := MarkAccountContent(e.t.Context(), e.db, Principal{Conversation: c.ID, Workspace: c.WorkspaceID, User: owner}, allowRelease)
	if err != nil {
		e.t.Fatal(err)
	}
	return marked
}

func TestOnlyTheOwnerTurnsMailAndCalendarOnAndItIsAudited(t *testing.T) {
	e := newEnv(t, false)
	admin, ws := e.setup()
	owner := e.invite(admin, ws, "member@example.com")
	other := e.invite(admin, ws, "other@example.com")
	conv := owner.create(ws, map[string]any{"title": privateTitle})
	one := path(ws, fmt.Sprintf("/%d/account-tools", conv.ID))
	on, off := map[string]any{"enabled": true}, map[string]any{"enabled": false}

	for _, stranger := range []*client{admin, other} {
		stranger.expectCode(http.StatusNotFound, "conversation_not_found", http.MethodPut, one, on)
	}
	owner.expect(http.StatusBadRequest, http.MethodPut, one, map[string]any{})
	owner.expect(http.StatusOK, http.MethodPut, one, off)
	if got := e.auditRows(audit.ConversationAccountToolsChanged); len(got) != 0 || e.accountTools(conv.ID) != "off" {
		t.Fatalf("refused or unchanged requests recorded %v", got)
	}
	if got := decode[Conversation](t, owner.expect(http.StatusOK, http.MethodPut, one, on)); got.AccountTools != "on" {
		t.Fatalf("the reply says %q", got.AccountTools)
	}
	owner.expect(http.StatusOK, http.MethodPut, one, on)
	owner.expect(http.StatusOK, http.MethodPut, one, off)
	want := []string{
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"enabled":true}`, owner.id, ws, owner.id),
		fmt.Sprintf(`actor=%d workspace=%d user=%d {"enabled":false}`, owner.id, ws, owner.id),
	}
	if got := e.auditRows(audit.ConversationAccountToolsChanged); !slices.Equal(got, want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
	audittest.NoSecrets(t, e.db, map[string]string{"the conversation's title": privateTitle})
}

func TestMailAndCalendarStayOffInAChatItsOwnerDidNotStart(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	for i, columns := range []string{"origin, origin_kind", "tools_held, title"} {
		values := map[int]string{0: `'app-effect:50', 'app'`, 1: `1, 'Opened'`}[i]
		var id int64
		if err := e.db.QueryRow(`INSERT INTO conversations (workspace_id, owner_id, agent_id, `+columns+`) VALUES (?, ?, ?, `+values+`) RETURNING id`, ws, owner.id, 900+i).Scan(&id); err != nil {
			t.Fatal(err)
		}
		if e.accountTools(id) != "never" {
			t.Fatalf("%s: %s", columns, e.accountTools(id))
		}
		if _, err := e.db.Exec(`UPDATE conversations SET tools_held = 0 WHERE id = ?`, id); err != nil {
			t.Fatal(err)
		}
		owner.expectCode(http.StatusForbidden, "conversation_account_tools_refused", http.MethodPut, path(ws, fmt.Sprintf("/%d/account-tools", id)), map[string]any{"enabled": true})
	}
	if got := e.auditRows(audit.ConversationAccountToolsChanged); len(got) != 0 {
		t.Fatalf("a refused request recorded %v", got)
	}
}

func TestAChatWithMailOrCalendarNeverAllowsEverything(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	all := map[string]any{"cli_permissions": "allow_all"}

	owner.expect(http.StatusOK, http.MethodPatch, one, all)
	owner.expectCode(http.StatusConflict, "conversation_account_tools_ask", http.MethodPut, one+"/account-tools", map[string]any{"enabled": true})
	owner.expect(http.StatusOK, http.MethodPatch, one, map[string]any{"cli_permissions": "ask"})
	owner.expect(http.StatusOK, http.MethodPut, one+"/account-tools", map[string]any{"enabled": true})
	owner.expectCode(http.StatusConflict, "conversation_account_tools_ask", http.MethodPatch, one, all)
	if !e.markAccountContent(conv, owner.id) {
		t.Fatal("the chat wasn't marked")
	}
	owner.expect(http.StatusOK, http.MethodPut, one+"/account-tools", map[string]any{"enabled": false})
	owner.expectCode(http.StatusConflict, "conversation_account_tools_ask", http.MethodPatch, one, all)
	if p := e.storedPermissions(conv.ID); p != "ask" {
		t.Fatalf("permissions = %q", p)
	}
}

func TestASharedChatOffersNoMailAndCalendar(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	var integration int64
	if err := e.db.QueryRow(`INSERT INTO integrations (workspace_id, provider, name, display_name, public_id, mode, max_amount_minor, currencies) VALUES (?, 'google_gmail', 'mail', 'Mail', lower(hex(randomblob(16))), 'live', 1, '["USD"]') RETURNING id`, ws).Scan(&integration); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO integration_connections (integration_id, user_id, subject) VALUES (?, ?, 'subject')`, integration, owner.id); err != nil {
		t.Fatal(err)
	}
	conv := owner.create(ws, nil)
	one := path(ws, fmt.Sprintf("/%d", conv.ID))
	member := one + fmt.Sprintf("/members/%d", reader.id)
	shown := func() string {
		return decode[Conversation](t, owner.expect(http.StatusOK, http.MethodGet, one, nil)).AccountTools
	}
	if got := shown(); got != "off" {
		t.Fatalf("a private chat of someone with an account says %q", got)
	}
	owner.expect(http.StatusOK, http.MethodPut, member, map[string]any{"role": "viewer"})
	if got := shown(); got != "" {
		t.Fatalf("a shared chat offers a switch: %q", got)
	}
	owner.expect(http.StatusNoContent, http.MethodDelete, member, nil)
	if got := shown(); got != "off" {
		t.Fatalf("after the last reader left: %q", got)
	}
}

func TestSharingTurnsMailAndCalendarOffAndTheirTextIsNeverShared(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	reader := e.invite(owner, ws, "reader@example.com")
	viewer := map[string]any{"role": "viewer"}
	member := func(c Conversation) string { return path(ws, fmt.Sprintf("/%d/members/%d", c.ID, reader.id)) }
	turnOn := func(c Conversation, status int) {
		owner.expect(status, http.MethodPut, path(ws, fmt.Sprintf("/%d/account-tools", c.ID)), map[string]any{"enabled": true})
	}

	shared := owner.create(ws, nil)
	turnOn(shared, http.StatusOK)
	owner.expect(http.StatusOK, http.MethodPut, member(shared), viewer)
	if e.accountTools(shared.ID) != "off" || e.markAccountContent(shared, owner.id) {
		t.Fatal("a shared chat kept mail and calendar")
	}
	turnOn(shared, http.StatusForbidden)
	if got := decode[Conversation](t, reader.expect(http.StatusOK, http.MethodGet, path(ws, fmt.Sprintf("/%d", shared.ID)), nil)); got.AccountTools != "" {
		t.Fatalf("a reader is told %q", got.AccountTools)
	}

	kept := owner.create(ws, nil)
	turnOn(kept, http.StatusOK)
	if !e.markAccountContent(kept, owner.id) {
		t.Fatal("the chat wasn't marked")
	}
	if rec := owner.do(http.MethodPut, member(kept), viewer); rec.Code != http.StatusConflict && rec.Code != http.StatusForbidden {
		t.Fatalf("sharing a chat with mail in it = %d %s", rec.Code, rec.Body)
	}
}

func TestOwnTranscriptLeavesOutAChatWithAccountContent(t *testing.T) {
	c := newCitationEnv(t)
	conv := c.owner.create(c.ws, nil)
	agent := c.agentID(conv.ID)
	c.rt.mu.Lock()
	c.rt.replies[agent] = []agentrt.Message{{Role: "assistant", Text: "a private answer"}}
	c.rt.mu.Unlock()
	if text, err := c.svc.OwnTranscript(t.Context(), c.ws, c.owner.id, conv.ID); err != nil || text == "" {
		t.Fatalf("before: %q, %v", text, err)
	}
	c.owner.expect(http.StatusOK, http.MethodPut, path(c.ws, fmt.Sprintf("/%d/account-tools", conv.ID)), map[string]any{"enabled": true})
	if !c.markAccountContent(conv, c.owner.id) {
		t.Fatal("the chat wasn't marked")
	}
	if text, err := c.svc.OwnTranscript(t.Context(), c.ws, c.owner.id, conv.ID); !errors.Is(err, ErrGone) || text != "" {
		t.Fatalf("after: %q, %v", text, err)
	}
}

func TestAccountResultsAreWithheldFromReadersAndCopies(t *testing.T) {
	for _, name := range []string{"search_mail", "read_mail", "list_calendar_events"} {
		if !privateToolResult("toolResult", name, false) || !IsOwnerOnlyTool(name) || !slotHidesOutput(map[string]any{"name": name}) || stepRules[name] != stepWithheld {
			t.Errorf("a reader may see what %s returned or was asked", name)
		}
		if _, err := copyMessage([]byte(`{"kind":"pi.tool-result","model":[{"role":"toolResult","toolName":"` + name + `","content":[]}]}`)); !errors.Is(err, errCopyPrivate) {
			t.Errorf("copy %s: %v", name, err)
		}
	}
}
