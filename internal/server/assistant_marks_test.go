package server

import (
	"context"
	"fmt"
	"testing"

	"taskto.ai/taskto/internal/conversations"
)

func TestWhatAnAssistantSendsAboutAPersonalFileMarksTheConversation(t *testing.T) {
	s, rt := assistantStackWith(t, nil, func(svc *conversations.Service) {
		svc.SetPrivateSpaceCheck(func(context.Context, int64, int64, int64) (bool, error) { return false, nil })
	})
	rt.keepEntries = true
	file := s.upload(s.alice.cookie, s.alice.private, uploadedNote, []byte("needle"))
	raw, _ := s.assistantToken(s.alice.cookie, attachGrant(nil))
	link := fmt.Sprintf("[plan](/w/%d/files/plan)", s.one)
	marked := func(conversation any) bool {
		return s.scalar(`SELECT owner_only_content FROM conversations WHERE id = ?`, id(conversation)) == 1
	}
	for name, tc := range map[string]struct {
		first map[string]any
		then  func(conversation any)
		want  bool
	}{
		"ordinary":     {map[string]any{"prompt": "look"}, nil, false},
		"a file":       {map[string]any{"prompt": "look", "attachments": []any{file}}, nil, true},
		"a cited file": {map[string]any{"prompt": "see " + link}, nil, true},
		"a title":      {map[string]any{"prompt": "look", "title": link}, nil, true},
		"a later message": {map[string]any{"prompt": "look"}, func(c any) {
			s.toolOK(raw, "send_message", map[string]any{"conversation_id": c, "prompt": "see " + link})
		}, true},
		"a new title": {map[string]any{"prompt": "look"}, func(c any) { s.toolOK(raw, "rename_conversation", map[string]any{"conversation_id": c, "title": link}) }, true},
		"a plain title": {map[string]any{"prompt": "look"}, func(c any) {
			s.toolOK(raw, "rename_conversation", map[string]any{"conversation_id": c, "title": "Plan"})
		}, false},
	} {
		t.Run(name, func(t *testing.T) {
			conversation := s.toolOK(raw, "open_conversation", tc.first)["conversation_id"]
			if tc.then != nil {
				if marked(conversation) {
					t.Fatal("the conversation was marked before it named a file")
				}
				tc.then(conversation)
			}
			if marked(conversation) != tc.want {
				t.Fatalf("marked %v, want %v", !tc.want, tc.want)
			}
		})
	}
}
