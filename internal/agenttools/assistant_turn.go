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
	if g == nil {
		return names
	}
	if g.Questions {
		names = append(names, "ask_question")
	}
	if g.TurnFiles && g.Files {
		names = append(names, "list_spaces", "list_docs", "read_doc", "doc_history", "search_docs")
		if g.Skills {
			names = append(names, "list_skills", "read_skill")
		}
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

type assistantTurnCheck struct {
	tools       *Service
	svc         *conversations.Service
	id          int64
	token, name string
}

func (v assistantTurnCheck) Recheck(ctx context.Context) error {
	_, err := v.tools.checkAssistantTurn(ctx, v.svc, v.id, v.token, v.name)
	return err
}

func (c Caller) skillsConversation() int64 {
	if _, ok := c.Last.(assistantTurnCheck); ok {
		return 0
	}
	return c.Conversation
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
	check := assistantTurnCheck{tools: s, svc: svc, id: id, token: token, name: name}
	caller := Caller{Workspace: v.Principal.Workspace, User: v.Principal.User, Conversation: id, Last: check}
	var out Content
	if name == "ask_question" {
		out, err = s.askAssistant(ctx, svc, v, caller, args)
	} else {
		out, err = s.CallContent(ctx, caller, name, args)
	}
	if err != nil {
		return Content{}, err
	}
	return out, check.Recheck(ctx)
}

func (s *Service) askAssistant(ctx context.Context, svc *conversations.Service, v conversations.AssistantTurn, caller Caller, args json.RawMessage) (Content, error) {
	const name = "ask_question"
	class, needsApproval, err := s.admitTool(ctx, caller, name)
	if err != nil {
		return Content{}, err
	}
	if needsApproval {
		return Content{}, approvalUnavailable(class)
	}
	s.countCall(ctx, caller, name)
	var q conversations.ChildQuestion
	if err := decode(args, &q); err != nil {
		return Content{}, err
	}
	if err := svc.AskAssistant(ctx, v, q); err != nil {
		return Content{}, errInvalid("cannot ask this question")
	}
	return questionAsked, nil
}
