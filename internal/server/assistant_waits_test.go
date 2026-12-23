package server

import (
	"fmt"
	"slices"
	"testing"
	"time"
)

func (s *stack) waits(raw string) []map[string]any {
	s.t.Helper()
	out := []map[string]any{}
	for _, p := range s.toolOK(raw, "list_waiting_prompts", map[string]any{})["prompts"].([]any) {
		out = append(out, p.(map[string]any))
	}
	return out
}

func (s *stack) onlyWaits(raw, kind, ref string, want int64, fields ...string) {
	s.t.Helper()
	got := s.waits(raw)
	if len(got) != 1 || got[0]["kind"] != kind || id(got[0][ref]) != want {
		s.t.Fatalf("waiting = %v, want only the %s with %s %d", got, kind, ref, want)
	}
	names := []string{}
	for name := range got[0] {
		names = append(names, name)
	}
	slices.Sort(names)
	if !slices.Equal(names, fields) {
		s.t.Fatalf("fields %v, want only %v", names, fields)
	}
	asked, err := time.Parse(time.RFC3339, got[0]["asked_at"].(string))
	if err != nil || time.Since(asked).Abs() > time.Minute {
		s.t.Fatalf("asked_at = %v (%v)", got[0]["asked_at"], err)
	}
}

func TestAWaitingQuestionIsListedOnlyToTheAssistantItAsks(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.assistantToken(s.alice.cookie, map[string]any{"waiting": true})
	other, _ := s.assistantToken(s.alice.cookie, map[string]any{"waiting": true})
	conv, _ := s.openAsking(raw, rt)
	s.onlyWaits(raw, "question", "conversation_id", conv, "asked_at", "conversation_id", "kind")
	if got := s.waits(other); len(got) != 0 {
		t.Fatalf("another assistant is told %v", got)
	}
	if got := s.toolOK(raw, "read_question", map[string]any{"conversation_id": conv}); got["text"] != "Which quarter?" {
		t.Fatalf("listing changed the question: %v", got)
	}
	s.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, conv, s.bob.id)
	if got := s.waits(raw); len(got) != 0 {
		t.Fatalf("a shared conversation's question is listed: %v", got)
	}
	s.exec(`DELETE FROM conversation_members`)
	s.toolOK(raw, "answer_question", answerArgs(conv, 1, "Q2"))
	if got := s.waits(raw); len(got) != 0 {
		t.Fatalf("an answered question still waits: %v", got)
	}
}

func TestAQuestionIsNotListedToATokenThatMayNoLongerAnswerQuestions(t *testing.T) {
	s, rt := assistantStack(t)
	raw, made := s.assistantToken(s.alice.cookie, map[string]any{"waiting": true})
	s.openAsking(raw, rt)
	grant := map[string]any{"open": "automatic", "change": true, "host": "client.example", "waiting": true}
	if code, body := s.browser(s.alice.cookie, "PATCH", fmt.Sprintf("/api/workspaces/%d/tokens/%d", s.one, id(made["id"])), map[string]any{"assistant": grant, "read_conversations": false, "scope_revision": made["scope_revision"]}); code != 204 {
		t.Fatal(code, body)
	}
	if got := s.waits(raw); len(got) != 0 {
		t.Fatalf("listed %v", got)
	}
}

func TestAWaitingAcceptanceIsListedOnlyToTheAssistantThatAsked(t *testing.T) {
	s, rt := assistantStack(t)
	grant := accountAssistant()
	grant["waiting"], grant["routines"] = true, true
	raw, _ := s.assistantToken(s.alice.cookie, grant)
	other, _ := s.assistantToken(s.alice.cookie, grant)
	fields := []string{"asked_at", "expires_at", "kind", "request_id"}

	asked := id(s.toolOK(raw, "open_conversation", cliPrompt())["request_id"])
	s.onlyWaits(raw, "request", "request_id", asked, fields...)
	if got := s.waits(other); len(got) != 0 {
		t.Fatalf("another assistant is told %v", got)
	}
	if n := s.scalar(`SELECT count(*) FROM assistant_starts WHERE state='pending' AND request IS NOT NULL`); n != 1 {
		t.Fatalf("listing left %d requests pending", n)
	}
	s.exec(`UPDATE assistant_starts SET expires_at='2000-01-01T00:00:00.000Z'`)
	if got := s.waits(raw); len(got) != 0 {
		t.Fatalf("an expired request is listed: %v", got)
	}

	conv := s.openedCLI(raw, rt)
	if got := s.waits(raw); len(got) != 0 {
		t.Fatalf("an accepted request still waits: %v", got)
	}
	account := s.labelledAccount(s.alice.id, 2, "Private label")
	change := id(s.toolOK(raw, "switch_cli_account", switchArgs(conv, account))["request_id"])
	s.onlyWaits(raw, "request", "request_id", change, fields...)
	s.exec(`INSERT INTO conversation_members (conversation_id, user_id, role) VALUES (?, ?, 'viewer')`, conv, s.bob.id)
	if got := s.waits(raw); len(got) != 0 {
		t.Fatalf("a switch the owner can no longer accept is listed: %v", got)
	}
}
