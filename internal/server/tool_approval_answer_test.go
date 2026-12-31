package server

import (
	"context"
	"database/sql"
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/cliaccounts"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
)

type approvalStack struct {
	*stack
	store *toolapproval.Store
	tools *agenttools.Service
	now   time.Time
}

func newApprovalStack(t *testing.T) *approvalStack { return newApprovalStackWith(t, nil) }

func newApprovalStackWith(t *testing.T, mod func(*Options), wrap ...func(http.Handler) http.Handler) *approvalStack {
	t.Helper()
	a := &approvalStack{now: time.Now()}
	a.stack = newStackDB(t, func(o *Options, sqlDB *sql.DB) {
		a.store = toolapproval.NewStore(sqlDB, func() time.Time { return a.now })
		questions := cliaccounts.New(sqlDB, cliaccounts.Off, nil)
		questions.SetToolApprovals(a.store)
		svc := conversations.New(sqlDB, nil)
		svc.SetCLIQuestions(questions)
		o.Conversations = svc
		a.tools = o.Tools
		if mod != nil {
			mod(o)
		}
	}, wrap...)
	return a
}

func (a *approvalStack) ask(ws, owner, conversation int64, title string) string {
	a.t.Helper()
	q, err := a.store.Ask(context.Background(), toolapproval.Call{
		Workspace: ws, User: owner, Conversation: conversation, Tool: "write_doc", Class: "write",
		Args: json.RawMessage(fmt.Sprintf(`{"title":%q}`, title)),
	})
	if err != nil {
		a.t.Fatalf("ask: %v", err)
	}
	return q.ID
}

func (a *approvalStack) chat(ws, owner int64) int64 {
	a.t.Helper()
	return a.conversation(ws, owner, 9000+owner+ws*100, "chat")
}

func (a *approvalStack) path(ws, conversation int64, id string) string {
	p := fmt.Sprintf("/api/workspaces/%d/conversations/%d/cli-permissions", ws, conversation)
	if id != "" {
		p += "/" + id
	}
	return p
}

func (a *approvalStack) state(id string) string {
	a.t.Helper()
	var state string
	if err := a.db.QueryRow(`SELECT state FROM agent_tool_approvals WHERE id = ?`, id).Scan(&state); err != nil {
		return "none"
	}
	return state
}

func (a *approvalStack) answer(who person, ws, conversation int64, id string, allow bool) int {
	a.t.Helper()
	code, _ := a.browser(who.cookie, http.MethodPost, a.path(ws, conversation, id), map[string]any{"allow": allow})
	return code
}

func (a *approvalStack) listed(who person, ws, conversation int64) (int, []map[string]any) {
	a.t.Helper()
	code, body := a.browser(who.cookie, http.MethodGet, a.path(ws, conversation, ""), nil)
	var out []map[string]any
	if requests, ok := body["requests"].([]any); ok {
		for _, r := range requests {
			out = append(out, r.(map[string]any))
		}
	}
	return code, out
}

func TestOnlyTheOwnerAnswersAnApproval(t *testing.T) {
	a := newApprovalStack(t)
	conversation := a.chat(a.one, a.bob.id)
	row := a.ask(a.one, a.bob.id, conversation, "plan")
	token, _ := a.newToken(a.bob.cookie, a.one, "client")
	capability := a.tools.Capability(conversation, 9001)

	unchanged := func(who string, code int) {
		t.Helper()
		if code == http.StatusNoContent || code == http.StatusOK {
			t.Fatalf("%s answered the owner's question with %d", who, code)
		}
		if got := a.state(row); got != "pending" {
			t.Fatalf("after %s the row is %s, want pending", who, got)
		}
	}
	unchanged("another member", a.answer(a.carol, a.one, conversation, row, true))
	unchanged("an admin of the workspace", a.answer(a.alice, a.one, conversation, row, true))
	for name, secret := range map[string]string{"an access token": token, "the sidecar's capability": capability} {
		rec := a.request(http.MethodPost, a.path(a.one, conversation, row), map[string]any{"allow": true}, bearer(secret), sameOrigin(""))
		unchanged(name, rec.Code)
	}
	if code, _ := a.browser(a.bob.cookie, http.MethodPost, a.path(a.two, conversation, row), map[string]any{"allow": true}); code != http.StatusNotFound {
		t.Fatalf("answering through another workspace = %d, want 404", code)
	}
	unchanged("another workspace's path", http.StatusNotFound)
	if n := a.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_tool_approval_answered'`); n != 0 {
		t.Fatalf("%d audit events for refused answers", n)
	}

	if code := a.answer(a.bob, a.one, conversation, row, true); code != http.StatusNoContent {
		t.Fatalf("the owner's answer = %d", code)
	}
	if got := a.state(row); got != "allowed" {
		t.Fatalf("after the owner's answer the row is %s", got)
	}
}

func TestADisabledOwnerCannotAnswerAnApproval(t *testing.T) {
	a := newApprovalStack(t)
	conversation := a.chat(a.one, a.bob.id)
	row := a.ask(a.one, a.bob.id, conversation, "plan")
	a.exec(`UPDATE users SET disabled_at = ? WHERE id = ?`, a.now.UnixMilli(), a.bob.id)
	if code := a.answer(a.bob, a.one, conversation, row, true); code == http.StatusNoContent {
		t.Fatalf("a disabled owner answered with %d", code)
	}
	if got := a.state(row); got == "allowed" {
		t.Fatalf("the row is %s", got)
	}
}

func TestOtherPeopleAndConversationsDoNotSeeTheOwnersQuestions(t *testing.T) {
	a := newApprovalStack(t)
	conversation := a.chat(a.one, a.bob.id)
	again := a.conversation(a.one, a.bob.id, 9500, "second chat")
	row := a.ask(a.one, a.bob.id, conversation, "plan")

	code, mine := a.listed(a.bob, a.one, conversation)
	if code != http.StatusOK || len(mine) != 1 || mine[0]["id"] != row || mine[0]["class"] != "write" || mine[0]["tool"] != "write_doc" {
		t.Fatalf("the owner's list = %d %v", code, mine)
	}
	if !strings.Contains(fmt.Sprint(mine[0]["input"]), "plan") || mine[0]["expires_at"] == nil {
		t.Fatalf("the question lacks its summary or its time: %v", mine[0])
	}
	for name, who := range map[string]person{"a member": a.carol, "an admin": a.alice} {
		rec := a.request(http.MethodGet, a.path(a.one, conversation, ""), nil, sameOrigin(who.cookie))
		if strings.Contains(rec.Body.String(), row) {
			t.Fatalf("%s sees the owner's question: %s", name, rec.Body)
		}
	}
	if code, list := a.listed(a.bob, a.one, again); code != http.StatusOK || len(list) != 0 {
		t.Fatalf("another conversation of the owner lists %v", list)
	}
}

func TestAnApprovalOfAnEndedConversationCannotBeAnswered(t *testing.T) {
	cases := map[string]func(a *approvalStack, conversation int64){
		"expired": func(a *approvalStack, _ int64) { a.now = a.now.Add(toolapproval.Life + time.Minute) },
		"shared": func(a *approvalStack, c int64) {
			a.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'participant')`, c, a.carol.id)
		},
		"archived": func(a *approvalStack, c int64) { a.exec(`UPDATE conversations SET archived_at = 1 WHERE id = ?`, c) },
		"trashed":  func(a *approvalStack, c int64) { a.exec(`UPDATE conversations SET trashed_at = 1 WHERE id = ?`, c) },
		"left": func(a *approvalStack, _ int64) {
			a.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, a.one, a.bob.id)
		},
	}
	for name, end := range cases {
		t.Run(name, func(t *testing.T) {
			a := newApprovalStack(t)
			conversation := a.chat(a.one, a.bob.id)
			row := a.ask(a.one, a.bob.id, conversation, name)
			end(a, conversation)
			if code := a.answer(a.bob, a.one, conversation, row, true); code == http.StatusNoContent {
				t.Fatalf("answered after the conversation was %s", name)
			}
			if got := a.state(row); got == "allowed" {
				t.Fatalf("the row is %s after the conversation was %s", got, name)
			}
			if n := a.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_tool_approval_answered'`); n != 0 {
				t.Fatalf("%d audit events", n)
			}
		})
	}
}

func TestAnApprovalIsAnsweredOnce(t *testing.T) {
	a := newApprovalStack(t)
	conversation := a.chat(a.one, a.bob.id)
	row := a.ask(a.one, a.bob.id, conversation, "plan")
	if code := a.answer(a.bob, a.one, conversation, row, true); code != http.StatusNoContent {
		t.Fatalf("first answer = %d", code)
	}
	if code := a.answer(a.bob, a.one, conversation, row, false); code != http.StatusNotFound {
		t.Fatalf("second answer = %d, want 404", code)
	}
	if got := a.state(row); got != "allowed" {
		t.Fatalf("the second answer changed the row to %s", got)
	}
	if _, list := a.listed(a.bob, a.one, conversation); len(list) != 0 {
		t.Fatalf("an answered question is still listed: %v", list)
	}
}

func TestAnAnswerIsOneAuditEventWithClosedDetails(t *testing.T) {
	a := newApprovalStack(t)
	conversation := a.chat(a.one, a.bob.id)
	row := a.ask(a.one, a.bob.id, conversation, "secret plan")
	events := func() int64 {
		return a.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_tool_approval_answered'`)
	}
	if code := a.answer(a.carol, a.one, conversation, row, true); code == http.StatusNoContent || events() != 0 {
		t.Fatalf("a refused answer = %d with %d events", code, events())
	}
	if code := a.answer(a.bob, a.one, conversation, row, false); code != http.StatusNoContent {
		t.Fatalf("answer = %d", code)
	}
	if code := a.answer(a.bob, a.one, conversation, row, true); code != http.StatusNotFound {
		t.Fatalf("second answer = %d", code)
	}
	if n := events(); n != 1 {
		t.Fatalf("%d events for one answer", n)
	}
	var actor, workspace, target int64
	var kind, details string
	if err := a.db.QueryRow(`SELECT actor_id, workspace_id, target_type, target_id, details FROM audit_events WHERE action = 'agent_tool_approval_answered'`).
		Scan(&actor, &workspace, &kind, &target, &details); err != nil {
		t.Fatal(err)
	}
	if actor != a.bob.id || workspace != a.one || kind != "conversation" || target != conversation {
		t.Fatalf("event of %d in %d on %s %d", actor, workspace, kind, target)
	}
	if details != `{"class":"write","decision":"deny","tool":"write_doc"}` {
		t.Fatalf("details = %s", details)
	}
	if strings.Contains(details, "secret") || strings.Contains(details, row) {
		t.Fatalf("details name the call: %s", details)
	}
}
