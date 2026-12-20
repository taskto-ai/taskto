package agenttools

import (
	"context"
	"crypto/hmac"
	"encoding/base64"
	"encoding/json"
	"fmt"
	"strconv"
	"strings"

	"taskto.ai/taskto/internal/conversations"
)

const childPrefix = "ttchild1."

func (s *Service) ChildCapability(id, agent, round int64) string {
	sum := s.o.Key.MAC("taskto delegated conversation", fmt.Appendf(nil, "%d/%d/%d", id, agent, round))
	return childPrefix + strconv.FormatInt(id, 10) + "." + base64.RawURLEncoding.EncodeToString(sum)
}

type childCheck struct {
	svc   *conversations.Service
	scope conversations.ChildScope
}

func (v childCheck) Recheck(ctx context.Context) error {
	now, err := v.svc.ChildScope(ctx, v.scope.Principal.Conversation)
	if err != nil || now != v.scope {
		return errNotFound
	}
	return nil
}

func (s *Service) scopedTool(ctx context.Context, token, name string, args json.RawMessage) (Content, error) {
	svc := s.conversations.Load()
	raw, _, ok := strings.Cut(strings.TrimPrefix(token, childPrefix), ".")
	id, err := strconv.ParseInt(raw, 10, 64)
	if !ok || err != nil || id <= 0 || svc == nil {
		return Content{}, errNotFound
	}
	release, err := s.o.Gate.Use(ctx, id)
	if err != nil {
		return Content{}, err
	}
	defer release()
	v, err := svc.ChildScope(ctx, id)
	if err != nil || !hmac.Equal([]byte(token), []byte(s.ChildCapability(id, v.Principal.AgentConversation, v.Round))) {
		return Content{}, errNotFound
	}
	if name == "ask_question" {
		if _, _, err := s.admitTool(ctx, Caller{Workspace: v.Principal.Workspace, User: v.Principal.User}, name); err != nil {
			return Content{}, err
		}
		var q conversations.ChildQuestion
		if err := decode(args, &q); err != nil {
			return Content{}, err
		}
		if err := svc.AskParent(ctx, v.Principal, q); err != nil {
			return Content{}, errInvalid("cannot ask this question")
		}
		return Content{JSON: json.RawMessage(`{"waiting":true,"instruction":"End this turn now. The answer will arrive as a new message."}`)}, nil
	}
	if name != "read_doc" && name != "write_doc" {
		return Content{}, errNotFound
	}
	var a struct {
		Space int64  `json:"space_id"`
		Path  string `json:"path"`
		At    string `json:"at"`
	}
	if json.Unmarshal(args, &a) != nil || a.At != "" || !v.Allows(a.Space, a.Path) {
		return Content{}, errNotFound
	}
	check := childCheck{svc, v}
	out, err := s.CallContent(ctx, Caller{Workspace: v.Principal.Workspace, User: v.Principal.User, Conversation: id, Last: check}, name, args)
	if err != nil {
		return Content{}, err
	}
	if name == "write_doc" {
		if err := svc.RecordChildFile(context.WithoutCancel(ctx), v, a.Path); err != nil {
			return Content{}, err
		}
	}
	return out, check.Recheck(ctx)
}
