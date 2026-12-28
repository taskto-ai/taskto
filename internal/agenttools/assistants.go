package agenttools

import (
	"context"
	"database/sql"
	"encoding/json"
	"errors"
	"fmt"
	"math"
	"net/http"
	"strconv"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/loadstats"
	"taskto.ai/taskto/internal/ratelimit"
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
		return g.Open == "ask" || g.Routines || g.Open == "automatic" && g.AsksForCLI()
	case "activate_routine", "run_routine":
		return g.Routines && g.Open != "blocked"
	case "delete_routine":
		return g.Routines
	case "send_message", "stop_conversation", "rename_conversation", "conclude_conversation":
		return g.Change
	case "list_cli_accounts", "switch_cli_account":
		return g.ProposesAccounts()
	case "read_question":
		return g.Questions
	case "answer_question":
		return g.Questions && g.Change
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
	case "list_skills", "read_skill":
		return g.Skills
	case "list_waiting_prompts":
		return g.Waiting
	case "read_server_load":
		return g.Load
	case "list_routines", "propose_routine", "update_routine", "pause_routine":
		return g.Routines
	}
	d, ok := definitionOf(name)
	return ok && d.Grant.Held(g)
}

const (
	assistantSkillCalls   = 60
	assistantAnswers      = 30
	assistantAccountCalls = 12
	assistantWaitingCalls = 12
	assistantLoadCalls    = 6
)

func (s *Service) limitAssistant(a *Assistant, name string) error {
	switch name {
	case "list_skills", "read_skill":
		return assistantLimit(s.skillCalls, a)
	case "answer_question":
		return assistantLimit(s.answers, a)
	case "list_cli_accounts", "switch_cli_account":
		return assistantLimit(s.accountCalls, a)
	case "list_waiting_prompts":
		return assistantLimit(s.waitingCalls, a)
	case "read_server_load":
		return assistantLimit(s.loadCalls, a)
	}
	return nil
}

func assistantLimit(l *ratelimit.Limiter, a *Assistant) error {
	ok, wait := l.Take(strconv.FormatInt(a.Token.ID, 10))
	if ok {
		return nil
	}
	seconds := max(1, int(math.Ceil(wait.Seconds())))
	return &Refusal{Status: http.StatusTooManyRequests, Message: fmt.Sprintf("this assistant made too many calls just now: try again in %d s", seconds)}
}

func (s *Service) SetLoad(load *loadstats.Stats) { s.load.Store(load) }

func operatorOnly(ctx context.Context, a *Assistant) error {
	ok, err := a.Operates(ctx)
	if err == nil && !ok {
		return &Refusal{Status: http.StatusForbidden, Code: apierr.CodeOperatorOnly, Message: "only the server's operator can read its load"}
	}
	return err
}

func (s *Service) readServerLoad(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	if err := decode(args, &struct{}{}); err != nil {
		return nil, err
	}
	if err := operatorOnly(ctx, c.Assistant); err != nil {
		return nil, err
	}
	load := s.load.Load()
	if load == nil {
		return nil, &Refusal{Status: http.StatusServiceUnavailable, Message: "the server's load is unavailable"}
	}
	summary := load.Summary(ctx)
	if err := operatorOnly(ctx, c.Assistant); err != nil {
		return nil, err
	}
	return summary, nil
}

func (s *Service) listWaitingPrompts(ctx context.Context, c *call, args json.RawMessage) (any, error) {
	req := struct {
		Limit int `json:"limit"`
	}{Limit: conversations.DefaultWaitingPrompts}
	if err := decode(args, &req); err != nil {
		return nil, err
	}
	if req.Limit < 1 || req.Limit > conversations.MaxWaitingPrompts {
		return nil, invalidf("limit must be from 1 to %d", conversations.MaxWaitingPrompts)
	}
	svc := s.conversations.Load()
	if svc == nil {
		return nil, errInvalid("conversations unavailable")
	}
	return svc.AssistantWaitingPrompts(ctx, c.Assistant.AssistantClient, req.Limit)
}

func (s *Service) assistantAction(name string) tool {
	return func(ctx context.Context, c *call, args json.RawMessage) (any, error) {
		svc := s.conversations.Load()
		if svc == nil {
			return nil, errInvalid("conversations unavailable")
		}
		a := c.Assistant.AssistantClient
		var out any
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
		case "read_question":
			var req struct {
				ID int64 `json:"conversation_id"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantReadQuestion(ctx, a, req.ID)
		case "answer_question":
			var req struct {
				ID       int64  `json:"conversation_id"`
				Question int64  `json:"question_id"`
				Text     string `json:"text"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantAnswer(ctx, a, req.ID, req.Question, req.Text)
		case "list_cli_accounts":
			out, err = svc.AssistantAccounts(ctx, a)
		case "switch_cli_account":
			var req conversations.AssistantSwitch
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantSwitch(ctx, a, req)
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

				Attachments []conversations.AssistantFile `json:"attachments"`
			}
			if err := decode(args, &req); err != nil {
				return nil, err
			}
			out, err = svc.AssistantAction(ctx, a, name, req.ID, req.Prompt, req.Attachments, req.Seconds)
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
		var busy *apierr.Error
		if errors.As(err, &busy) && (busy.Code == apierr.CodeAssistantCLIBusy || busy.Code == apierr.CodeConversationBusy) {
			return nil, &Refusal{Status: busy.Status, Code: busy.Code, Message: busy.Msg}
		}
		if errors.Is(err, conversations.ErrAssistantCLIFiles) {
			return nil, errInvalid(err.Error())
		}
		if err != nil {
			return nil, errInvalid("conversation request unavailable or refused")
		}
		return out, nil
	}
}
