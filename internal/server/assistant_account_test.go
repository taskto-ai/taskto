package server

import (
	"fmt"
	"net/http"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
)

func accountAssistant() map[string]any {
	g := cliAssistant("ask")
	g["cli_accounts"], g["routines"] = true, true
	return g
}

func accountPrompt(account string) map[string]any {
	p := cliPrompt()
	p["account"] = account
	return p
}

func switchArgs(conversation any, account string) map[string]any {
	return map[string]any{"conversation_id": conversation, "provider": "cli-claude", "model": "default", "account": account}
}

func (s *stack) labelledAccount(user int64, slot int, label string) string {
	s.t.Helper()
	if _, err := s.db.Exec(`INSERT INTO cli_accounts (user_id, cli, slot, state, label) VALUES (?, 'claude', ?, 'connected', ?)`, user, slot, label); err != nil {
		s.t.Fatal(err)
	}
	return fmt.Sprintf("claude-%d.%d", slot, s.scalar(`SELECT generation FROM cli_accounts WHERE user_id = ? AND slot = ?`, user, slot))
}

func (s *stack) firstInInbox(cookie string) map[string]any {
	s.t.Helper()
	code, inbox := s.browser(cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/notifications", s.one), nil)
	if code != http.StatusOK || len(inbox["notifications"].([]any)) == 0 {
		s.t.Fatalf("inbox = %d %v", code, inbox)
	}
	params, _ := inbox["notifications"].([]any)[0].(map[string]any)["params"].(map[string]any)
	return params
}

func (s *stack) openedCLI(raw string, rt *assistantRuntime) int64 {
	s.t.Helper()
	rt.model = &agentrt.ModelRef{Provider: "cli-claude", ModelID: "default"}
	request := id(s.toolOK(raw, "open_conversation", cliPrompt())["request_id"])
	if code, body := s.decideAssistant(s.alice.cookie, request, true); code != http.StatusNoContent {
		s.t.Fatalf("accept = %d %v", code, body)
	}
	return id(s.toolOK(raw, "conversation_request", map[string]any{"request_id": request})["conversation_id"])
}

func TestTheAccountsSwitchIsStoredOnlyWhenOnAndOffersTheTools(t *testing.T) {
	s, rt := assistantStack(t)
	offered := func(raw string, want bool) {
		t.Helper()
		session := s.assistantSession(raw)
		checkAssistantTools(t, session, map[string]bool{"open_conversation": true, "list_cli_accounts": want, "switch_cli_account": want})
		list, err := session.ListTools(t.Context(), nil)
		if err != nil {
			t.Fatal(err)
		}
		for _, d := range list.Tools {
			if d.Name == "open_conversation" && strings.Contains(fmt.Sprint(d.InputSchema), "account") != want {
				t.Fatalf("open_conversation takes an account = %v, want %v", !want, want)
			}
		}
	}
	off := s.grantedAssistant(cliAssistant("ask"))
	offered(off, false)
	if _, refused, text := s.tool(off, "open_conversation", accountPrompt("claude.1")); !refused {
		t.Fatalf("an account without the switch = %s", text)
	}
	if n := s.scalar(`SELECT count(*) FROM access_tokens WHERE json_type(assistant,'$.cli_accounts') IS NOT NULL`); n != 0 {
		t.Fatalf("%d grants store a switch that is off", n)
	}
	rt.accounts = []conversations.AssistantAccount{{Account: "claude.1", CLI: "claude", Available: true}}
	on := s.grantedAssistant(accountAssistant())
	offered(on, true)
	if got := s.toolOK(on, "list_cli_accounts", map[string]any{}); fmt.Sprint(got) != `map[accounts:[map[account:claude.1 available:true cli:claude]]]` {
		t.Fatalf("listed %v", got)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action='access_token_created' AND json_extract(details,'$.propose_accounts')=1`); n != 1 {
		t.Fatalf("%d token events say the switch is on", n)
	}
	for name, grant := range map[string]map[string]any{
		"cli off":  {"open": "ask", "host": "client.example", "cli": "off", "cli_accounts": true},
		"no cli":   {"open": "ask", "host": "client.example", "cli_accounts": true},
		"a string": {"open": "ask", "host": "client.example", "cli": "ask", "cli_accounts": "yes"},
	} {
		if code, reply := s.browser(s.alice.cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), map[string]any{"name": "x", "assistant": grant}); code != http.StatusBadRequest {
			t.Errorf("%s = %d %v", name, code, reply)
		}
	}
	blocked := accountAssistant()
	blocked["open"] = "blocked"
	checkAssistantTools(t, s.assistantSession(s.grantedAssistant(blocked)), map[string]bool{"list_cli_accounts": false, "switch_cli_account": false})
}

func TestTheOwnerSeesTheAccountAndTheAssistantNeverItsLabel(t *testing.T) {
	s, rt := assistantStack(t)
	raw := s.grantedAssistant(accountAssistant())
	mine := s.labelledAccount(s.alice.id, 2, "secret-label")
	theirs := s.labelledAccount(s.bob.id, 3, "bobs-label")
	conversation := s.openedCLI(raw, rt)
	opened := s.toolOK(raw, "open_conversation", accountPrompt(mine))
	if p := s.firstInInbox(s.alice.cookie); p["account_label"] != "secret-label" || p["account_number"] != "2" || p["action"] != nil {
		t.Fatalf("the request to open shows %v", p)
	}
	s.toolOK(raw, "open_conversation", accountPrompt(theirs))
	if p := s.firstInInbox(s.alice.cookie); p["account"] != theirs || p["account_label"] != nil || p["account_number"] != nil {
		t.Fatalf("another member's account shows %v", p)
	}
	asked := s.toolOK(raw, "switch_cli_account", switchArgs(conversation, mine))
	p := s.firstInInbox(s.alice.cookie)
	if p["action"] != "switch_cli_account" || p["title"] != "A job" || p["account_label"] != "secret-label" || p["provider"] != "cli-claude" {
		t.Fatalf("the switch shows %v", p)
	}
	for _, out := range []map[string]any{opened, asked, s.toolOK(raw, "conversation_request", map[string]any{"request_id": id(asked["request_id"])})} {
		if strings.Contains(fmt.Sprint(out), "label") || out["state"] != "pending" {
			t.Fatalf("the assistant is told %v", out)
		}
	}
	if p["from_provider"] != "cli-claude" || p["from_model"] != "default" {
		t.Fatalf("the switch doesn't say what it replaces: %v", p)
	}
	for _, concluded := range []int{1, 0} {
		if _, err := s.db.Exec(`UPDATE assistant_starts SET concluded = ? WHERE conversation_id = ?`, concluded, conversation); err != nil {
			t.Fatal(err)
		}
		if shown := s.firstInInbox(s.alice.cookie)["action"] != nil; shown != (concluded == 0) {
			t.Fatalf("concluded %d: the switch is shown = %v", concluded, shown)
		}
	}
	if len(rt.switched) != 0 {
		t.Fatal("a switch was applied before its owner accepted")
	}
	if code, body := s.decideAssistant(s.alice.cookie, id(asked["request_id"]), true); code != http.StatusNoContent {
		t.Fatalf("accept = %d %v", code, body)
	}
	if want := []agentrt.ModelRef{{Provider: "cli-claude", ModelID: "default", Account: mine}}; !slices.Equal(rt.switched, want) {
		t.Fatalf("switched to %+v", rt.switched)
	}
}

func TestOnlyTheOwnerDecidesASwitchAndOnlyWhereItIsAsked(t *testing.T) {
	s, rt := assistantStack(t)
	raw := s.grantedAssistant(accountAssistant())
	conversation := s.openedCLI(raw, rt)
	request := id(s.toolOK(raw, "switch_cli_account", switchArgs(conversation, "claude-2.9"))["request_id"])
	const missing = 987654
	other := s.grantedAssistant(accountAssistant())
	for name, args := range map[string][2]map[string]any{
		"switch_cli_account":   {switchArgs(conversation, "claude-2.9"), switchArgs(missing, "claude-2.9")},
		"conversation_request": {{"request_id": request}, {"request_id": missing}},
	} {
		code, refused, text := s.tool(other, name, args[0])
		wantCode, wantRefused, want := s.tool(other, name, args[1])
		if !refused || !wantRefused || code != wantCode || text != want {
			t.Errorf("%s: another token's = %d %q, a missing one = %d %q", name, code, text, wantCode, want)
		}
	}
	code, theirs := s.decideAssistant(s.bob.cookie, request, true)
	wantCode, none := s.decideAssistant(s.bob.cookie, missing, true)
	if code != http.StatusNotFound || code != wantCode || fmt.Sprint(theirs) != fmt.Sprint(none) {
		t.Fatalf("another person's decision = %d %v, a missing one = %d %v", code, theirs, wantCode, none)
	}
	path := fmt.Sprintf("/api/workspaces/%d/assistant-routines/%d", s.one, request)
	for _, accept := range []bool{true, false} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPost, path, map[string]any{"accept": accept}); code != http.StatusNotFound {
			t.Fatalf("the routines' route decided a switch (%v): %d", accept, code)
		}
	}
	if code, _ := s.api(raw, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/assistant-requests/%d", s.one, request), map[string]any{"accept": true}); code != http.StatusForbidden {
		t.Fatalf("the assistant's own decision = %d", code)
	}
	if len(rt.switched) != 0 || s.scalar(`SELECT count(*) FROM assistant_starts WHERE id = ? AND state = 'pending'`, request) != 1 {
		t.Fatal("the switch was decided by someone else")
	}
	rt.cliRefusal = apierr.New(http.StatusConflict, apierr.CodeAssistantCLIUnavailable, "gone")
	if code, body := s.decideAssistant(s.alice.cookie, request, true); code != http.StatusConflict || body["code"] != string(apierr.CodeAssistantCLIUnavailable) {
		t.Fatalf("an account that is gone = %d %v", code, body)
	}
	rt.cliRefusal = nil
	if code, body := s.decideAssistant(s.alice.cookie, request, true); code != http.StatusNoContent || len(rt.switched) != 1 {
		t.Fatalf("accept = %d %v", code, body)
	}
}

func TestABatchTakesNoAccountAndTheAccountToolsAreLimited(t *testing.T) {
	s, _ := assistantStack(t)
	raw := s.grantedAssistant(accountAssistant())
	if _, refused, text := s.tool(raw, "open_conversations", map[string]any{"conversations": []any{map[string]any{"key": "a", "title": "A", "prompt": "x", "account": "claude.1"}}}); !refused {
		t.Fatalf("a batch with an account = %s", text)
	}
	if n := s.scalar(`SELECT count(*) FROM assistant_starts`); n != 0 {
		t.Fatalf("%d requests", n)
	}
	for i := range 12 {
		name, args := "list_cli_accounts", map[string]any{}
		if i%2 == 1 {
			name, args = "switch_cli_account", switchArgs(987654, "claude.1")
		}
		if _, _, text := s.tool(raw, name, args); strings.Contains(text, "too many calls") {
			t.Fatalf("call %d is limited: %s", i+1, text)
		}
	}
	for _, name := range []string{"list_cli_accounts", "switch_cli_account"} {
		args := map[string]any{}
		if name == "switch_cli_account" {
			args = switchArgs(987654, "claude.1")
		}
		if _, refused, text := s.tool(raw, name, args); !refused || !strings.Contains(text, "too many calls") {
			t.Errorf("the 13th call, %s = %s", name, text)
		}
	}
	if s.toolOK(s.grantedAssistant(accountAssistant()), "list_cli_accounts", map[string]any{}) == nil {
		t.Error("another token shares the limit")
	}
}
