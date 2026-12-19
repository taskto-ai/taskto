package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

func (s *stack) allowOnlyModels(cookie string, workspace int64, version int, models ...string) {
	s.t.Helper()
	body := agentPolicyBody(version, func(b map[string]any) { b["allowed_models"] = models })
	if code, reply := s.browser(cookie, http.MethodPut, s.agentPolicyPath(workspace), body); code != http.StatusOK {
		s.t.Fatalf("policy = %d %v", code, reply)
	}
}

func (s *stack) wantModelDenied(token, name string, args map[string]any) {
	s.t.Helper()
	code, refused, text := s.tool(token, name, args)
	if code != http.StatusOK || !refused || !strings.Contains(text, string(apierr.CodeAgentPolicyModelDenied)) {
		s.t.Fatalf("%s = %d refused=%v %s, want %s", name, code, refused, text, apierr.CodeAgentPolicyModelDenied)
	}
}

func TestAnAssistantCannotOpenOrContinueAConversationOnADeniedModel(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")

	started := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "first"})
	conversation := id(started["conversation_id"])
	made, sent := rt.made, len(rt.inputs)

	s.allowOnlyModels(s.alice.cookie, s.one, 0, "other/model")
	s.wantModelDenied(raw, "open_conversation", map[string]any{"prompt": "second", "provider": "test", "model": "small"})
	s.wantModelDenied(raw, "open_conversations", map[string]any{"conversations": []map[string]any{{"key": "a", "prompt": "batch", "provider": "test", "model": "small"}}})
	s.wantModelDenied(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "follow up"})
	if rt.made != made || len(rt.inputs) != sent {
		t.Fatalf("the runtime made %d conversations and got %d inputs after a refusal", rt.made-made, len(rt.inputs)-sent)
	}
	const denials = `SELECT COALESCE(SUM(count), 0) FROM agent_activity_daily WHERE kind = 'denial' AND name = 'model_not_allowed' AND user_id = %d`
	if got := s.scalar(fmt.Sprintf(denials, s.alice.id)); got != 3 {
		t.Fatalf("three refusals recorded %d denials", got)
	}

	s.allowOnlyModels(s.alice.cookie, s.one, 1, "test/small")
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "follow up"})
	if got := s.scalar(fmt.Sprintf(denials, s.alice.id)); got != 3 {
		t.Fatalf("an allowed call recorded a denial: %d in all", got)
	}
}

func TestAnAssistantIsNotBoundByAnotherWorkspacesPolicy(t *testing.T) {
	s, _ := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.two, s.bob.id)
	s.allowOnlyModels(s.bob.cookie, s.two, 0, "other/model")
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "unaffected", "provider": "test", "model": "small"})
	if s.scalar(fmt.Sprintf("SELECT count(*) FROM conversations WHERE workspace_id = %d", s.one)) == 0 {
		t.Fatal("no conversation was made")
	}
}
