package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

func (s *stack) overCap(workspace, user int64) string {
	s.t.Helper()
	provider := fmt.Sprintf("ws%d-main", workspace)
	s.exec(`INSERT INTO provider_accounts(workspace_id,name,display_name,kind,base_url,api_key,models) VALUES(?,'main','Main','openai-compatible','https://models.example.com/v1',x'0102030405060708','[]')`, workspace)
	s.exec(`INSERT INTO usage_price_versions (workspace_id, version, currency, effective_from) VALUES (?, 1, 'USD', '2000-01-01')`, workspace)
	s.exec(`INSERT INTO usage_prices (workspace_id, version, engine, model, input_micro, output_micro) VALUES (?, 1, ?, 'm1', 1000000, 1000000)`, workspace, provider)
	s.exec(`INSERT INTO agent_usage_daily
		(user_id, workspace_id, day, source, engine, model, funding, input_tokens, output_tokens, cache_read_tokens, cache_write_tokens,
		 input_partial, output_partial, cache_read_partial, cache_write_partial, turns)
		VALUES (?, ?, strftime('%Y-%m-%d', 'now'), 'agent', ?, 'm1', 'workspace_key', 1000000, 0, 0, 0, 0, 0, 0, 0, 1)`, user, workspace, provider)
	s.exec(`INSERT INTO usage_budgets (workspace_id, user_id, cap_micro) VALUES (?, ?, 1000000)`, workspace, user)
	return provider
}

func (s *stack) wantBudgetRefusal(token, name string, args map[string]any) {
	s.t.Helper()
	code, refused, text := s.tool(token, name, args)
	if code != http.StatusOK || !refused || !strings.Contains(text, string(apierr.CodeBudgetExceeded)) {
		s.t.Fatalf("%s = %d refused=%v %s, want %s", name, code, refused, text, apierr.CodeBudgetExceeded)
	}
}

func TestAnAssistantOverTheCapIsRefusedOnOpenAndOnSend(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	started := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "first"})
	conversation := id(started["conversation_id"])
	provider := s.overCap(s.one, s.alice.id)
	sent := len(rt.inputs)
	rt.model = &agentrt.ModelRef{Provider: provider, ModelID: "m1"}

	s.wantBudgetRefusal(raw, "open_conversation", map[string]any{"prompt": "second", "provider": provider, "model": "m1"})
	s.wantBudgetRefusal(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "follow up"})
	if len(rt.inputs) != sent {
		t.Fatalf("%d inputs reached the runtime over the cap", len(rt.inputs)-sent)
	}
	if n := s.scalar(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations held by refused turns", n)
	}

	s.exec(`UPDATE usage_budgets SET cap_micro = 100000000`)
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "follow up"})
	for i := 0; i < 200 && s.scalar(`SELECT count(*) FROM usage_budget_reservations`) != 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	if n := s.scalar(`SELECT count(*) FROM usage_budget_reservations`); n != 0 {
		t.Fatalf("%d reservations still held after the turn settled", n)
	}
}

func TestAnAssistantIsNotBoundByAnotherWorkspacesCap(t *testing.T) {
	s, rt := assistantStack(t)
	raw, _ := s.makeAssistant("automatic")
	s.overCap(s.two, s.alice.id)
	rt.model = &agentrt.ModelRef{Provider: "test", ModelID: "small"}
	s.toolOK(raw, "open_conversation", map[string]any{"prompt": "unaffected"})
}
