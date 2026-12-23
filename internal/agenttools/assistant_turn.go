package agenttools

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"slices"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/conversations"
)

const (
	assistantTurnPrefix  = "ttassist1."
	assistantTurnPurpose = "taskto assistant's conversation"
)

var questionAsked = Content{JSON: json.RawMessage(`{"waiting":true,"instruction":"End this turn now. The answer will arrive as a new message."}`)}

func assistantTurnNames(g *auth.AssistantGrant) []string {
	var names []string
	if g != nil && g.Questions {
		names = append(names, "ask_question")
	}
	return names
}

func (s *Service) assistantTurnCapability(v conversations.AssistantTurn) string {
	p, t := v.Principal, v.Client.Token
	sum := s.o.Key.MAC(assistantTurnPurpose, fmt.Appendf(nil, "%d/%d/%d/%s", p.Conversation, p.AgentConversation, t.ID, t.ScopeRevision))
	return assistantTurnPrefix + strconv.FormatInt(p.Conversation, 10) + "." + base64.RawURLEncoding.EncodeToString(sum)
}

func (s *Service) AssistantTurn(ctx context.Context, v conversations.AssistantTurn) (conversations.AssistantTurnTools, error) {
	denied, err := s.DeniedClasses(ctx, v.Principal.Workspace)
	if err != nil {
		return conversations.AssistantTurnTools{}, err
	}
	names := slices.DeleteFunc(assistantTurnNames(v.Client.Token.Assistant), func(name string) bool {
		class, ok := ClassOf(SurfaceAgent, name)
		return !ok || slices.Contains(denied, class)
	})
	return conversations.AssistantTurnTools{Capability: s.assistantTurnCapability(v), Names: names}, nil
}

func (s *Service) checkAssistantTurn(ctx context.Context, svc *conversations.Service, id int64, token, name string) (conversations.AssistantTurn, error) {
	v, err := svc.AssistantTurn(ctx, id)
	if err != nil || !hmac.Equal([]byte(token), []byte(s.assistantTurnCapability(v))) || !slices.Contains(assistantTurnNames(v.Client.Token.Assistant), name) {
		return conversations.AssistantTurn{}, errNotFound
	}
	return v, nil
}

func (s *Service) assistantTurnTool(ctx context.Context, token, name string, args json.RawMessage) (Content, error) {
	svc := s.conversations.Load()
	raw, _, ok := strings.Cut(strings.TrimPrefix(token, assistantTurnPrefix), ".")
	id, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || id <= 0 || svc == nil {
		return Content{}, errNotFound
	}
	release, err := s.o.Gate.Use(ctx, id)
	if err != nil {
		return Content{}, err
	}
	defer release()
	v, err := s.checkAssistantTurn(ctx, svc, id, token, name)
	if err != nil {
		return Content{}, err
	}
	caller := Caller{Workspace: v.Principal.Workspace, User: v.Principal.User, Conversation: id}
	class, needsApproval, err := s.admitTool(ctx, caller, name)
	if err != nil {
		return Content{}, err
	}
	if needsApproval {
		return Content{}, approvalUnavailable(class)
	}
	s.countCall(ctx, caller, name)
	out, err := s.runAssistantTurnTool(ctx, svc, v, name, args)
	if err != nil {
		return Content{}, err
	}
	if _, err := s.checkAssistantTurn(ctx, svc, id, token, name); err != nil {
		return Content{}, err
	}
	return out, nil
}

func (s *Service) runAssistantTurnTool(ctx context.Context, svc *conversations.Service, v conversations.AssistantTurn, name string, args json.RawMessage) (Content, error) {
	if name != "ask_question" {
		return Content{}, errNotFound
	}
	var q conversations.ChildQuestion
	if err := decode(args, &q); err != nil {
		return Content{}, err
	}
	if err := svc.AskAssistant(ctx, v, q); err != nil {
		return Content{}, errInvalid("cannot ask this question")
	}
	return questionAsked, nil
}
