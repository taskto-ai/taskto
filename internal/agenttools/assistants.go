package agenttools

import (
	"context"
	"net/http"

	"taskto.ai/taskto/internal/auth"
)

type Assistant struct{ auth.AssistantClient }

func (a *Assistant) Recheck(ctx context.Context) error {
	if err := a.Check(ctx, nil); err != nil {
		return &Refusal{Status: http.StatusForbidden, Message: "assistant access changed"}
	}
	return nil
}

func (a *Assistant) Allows(name string) bool {
	g := a.Token.Assistant
	switch name {
	case "list_spaces":
		return true
	case "list_conversations", "search_conversations", "read_conversation":
		return a.Token.ReadConversations
	case "list_shared_conversations", "read_shared_conversation":
		return g.Shared
	case "list_docs", "read_doc", "doc_history", "search_docs":
		return g.Files
	case "list_routines", "propose_routine", "update_routine", "pause_routine":
		return g.Routines
	}
	return false
}
