package agenttools

import (
	"context"
	"database/sql"
	"encoding/json"
	"net/http"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/conversations"
)

type Assistant struct{ auth.AssistantClient }

func (a *Assistant) Recheck(ctx context.Context) error {
	if err := a.Check(ctx, nil); err != nil {
		return &Refusal{Status: http.StatusForbidden, Message: "assistant access changed"}
	}
	return nil
}

func (a *Assistant) RecheckTx(ctx context.Context, tx *sql.Tx) error {
	if err := a.Check(ctx, tx); err != nil {
		return &Refusal{Status: http.StatusForbidden, Message: "assistant access changed"}
	}
	return nil
}

func (a *Assistant) Allows(name string) bool {
	g := a.Token.Assistant
	switch name {
	case "open_conversation", "open_conversations":
		return g.Open == "automatic" || g.Open == "ask"
	case "conversation_request":
		return g.Open == "ask" || g.Routines
	case "activate_routine", "run_routine":
		return g.Routines && g.Open != "blocked"
	case "delete_routine":
		return g.Routines
	case "send_message", "stop_conversation", "rename_conversation", "conclude_conversation":
		return g.Change
	case "wait_conversation", "wait_conversations":
		return g.Change || a.Token.ReadConversations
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

func (s *Service) assistantAction(name string) tool {
	return func(ctx context.Context, c *call, args json.RawMessage) (any, error) {
		svc := s.conversations.Load()
		if svc == nil {
			return nil, errInvalid("conversations unavailable")
		}
		a := c.Assistant.AssistantClient
		var out conversations.AssistantResult
		var err error
		switch name {
		case "open_conversation":
			var p conversations.AssistantPrompt
			if err := decode(args, &p); err != nil {
				return nil, err
			}
			out, err = svc.AssistantOpen(ctx, a, p)
		case "open_conversations":
			var req struct {
				Conversations []conversations.BatchItem `json:"conversations"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantOpenBatch(ctx, a, req.Conversations)
		case "wait_conversations":
			var req struct {
				IDs     []int64 `json:"conversation_ids"`
				First   bool    `json:"first"`
				Seconds int     `json:"seconds"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantWaitMany(ctx, a, req.IDs, req.First, req.Seconds)
		case "rename_conversation", "conclude_conversation":
			var req struct {
				ID    int64  `json:"conversation_id"`
				Title string `json:"title"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantManage(ctx, a, name, req.ID, req.Title)
		case "conversation_request":
			var req struct {
				ID int64 `json:"request_id"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantStatus(ctx, a, req.ID)
		default:
			var req struct {
				ID      int64  `json:"conversation_id"`
				Prompt  string `json:"prompt"`
				Seconds int    `json:"seconds"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantAction(ctx, a, name, req.ID, req.Prompt, req.Seconds)
		}
		if denied, ok := agentpolicy.AsDenied(err); ok {
			return nil, policyRefusal(denied)
		}
		if exceeded, ok := budgets.AsExceeded(err); ok {
			return nil, budgetRefusal(exceeded)
		}
		if instanceFull(err) != nil {
			return nil, err
		}
		if err != nil {
			return nil, errInvalid("conversation request unavailable or refused")
		}
		return out, nil
	}
}
