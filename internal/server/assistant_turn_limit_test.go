package server

import (
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/instancelimits"
)

func (s *stack) wantTurnsBusy(token, name string, args map[string]any) {
	s.t.Helper()
	code, refused, text := s.tool(token, name, args)
	if code != http.StatusOK || !refused || !strings.Contains(text, string(apierr.CodeInstanceTurnsBusy)) {
		s.t.Fatalf("%s = %d refused=%v %s, want %s", name, code, refused, text, apierr.CodeInstanceTurnsBusy)
	}
}

func TestAnAssistantOnAFullInstanceIsToldInstanceTurnsBusyOnOpenAndOnSend(t *testing.T) {
	turns := instancelimits.NewCounter(instancelimits.Turns)
	s, rt := assistantStackLimited(t, turns)
	raw, _ := s.makeAssistant("automatic")
	started := s.toolOK(raw, "open_conversation", map[string]any{"prompt": "first"})
	conversation := id(started["conversation_id"])
	turns.SetLimit(1)
	free := turns.Force()
	sent := len(rt.inputs)

	s.wantTurnsBusy(raw, "open_conversation", map[string]any{"prompt": "second"})
	s.wantTurnsBusy(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "follow up"})
	if len(rt.inputs) != sent {
		t.Fatalf("%d inputs reached the runtime on a full instance", len(rt.inputs)-sent)
	}

	free()
	for i := 0; i < 200 && turns.Held() != 0; i++ {
		time.Sleep(10 * time.Millisecond)
	}
	s.toolOK(raw, "send_message", map[string]any{"conversation_id": conversation, "prompt": "follow up"})
}
