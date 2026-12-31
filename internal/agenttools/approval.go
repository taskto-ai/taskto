package agenttools

import (
	"context"
	"encoding/json"
	"errors"
	"log/slog"
	"net/http"
	"sync/atomic"
	"time"

	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/toolapproval"
)

type approvalStore interface {
	Retire(ctx context.Context, conversation int64) ([]string, error)
	Use(ctx context.Context, c toolapproval.Call) (string, error)
	Ask(ctx context.Context, c toolapproval.Call) (toolapproval.Question, error)
	Holds(ctx context.Context, id string, c toolapproval.Call, sameTargets bool) error
	State(ctx context.Context, workspace, user, conversation int64, id string) (toolapproval.State, error)
}

type approvalEvent func(*agentactivity.Service, context.Context, int64, int64, string) error

func toolApprovalRequired(class Class, id string) *Refusal {
	return &Refusal{
		Status:  http.StatusConflict,
		Code:    apierr.CodeAgentToolApproval,
		Message: "the owner's approval is required for " + string(class) + " tools here: the question is waiting for them, and nothing was done: once they have answered, call again with the same arguments",
		Params:  apierr.Params{"id": id, "class": string(class)},
	}
}

func toolApprovalRefused(class Class, until time.Time) *Refusal {
	return &Refusal{
		Status:  http.StatusForbidden,
		Code:    apierr.CodeAgentToolApprovalRefused,
		Message: "the owner did not approve this " + string(class) + " tool call, and nothing was done: the same call is refused until " + until.Format(time.RFC3339),
		Params:  apierr.Params{"class": string(class), "until": until.Format(time.RFC3339)},
	}
}

func approvalBusy(class Class) *Refusal {
	return &Refusal{
		Status:  http.StatusTooManyRequests,
		Code:    apierr.CodeAgentApprovalBusy,
		Message: "too many " + string(class) + " tool calls are waiting for the owner's approval, and nothing was done",
		Params:  apierr.Params{"class": string(class)},
	}
}

func approvalEnded() *Refusal {
	return &Refusal{Status: http.StatusForbidden, Message: "the owner's approval of this call no longer holds"}
}

type granted struct {
	store   approvalStore
	id      string
	call    toolapproval.Call
	checked atomic.Bool
}

func (g *granted) Recheck(ctx context.Context) error {
	err := g.store.Holds(ctx, g.id, g.call, !g.checked.Swap(true))
	if errors.Is(err, toolapproval.ErrNotValid) {
		return approvalEnded()
	}
	return err
}

func (s *Service) countApproval(ctx context.Context, c Caller, class Class, event approvalEvent) {
	if s.activity == nil || c.User < 1 || c.Workspace < 1 {
		return
	}
	if err := event(s.activity, context.WithoutCancel(ctx), c.Workspace, c.User, string(class)); err != nil {
		slog.WarnContext(ctx, "agent tools: counting an approval failed", "class", class, "err", err)
	}
}

func (s *Service) interactiveChat(ctx context.Context, c Caller) (bool, error) {
	if (!c.Chat && !c.CLITurn) || c.Conversation < 1 || c.Token != "" || c.OnComputer || c.CLI || c.Assistant != nil || c.Last != nil || s.approvals == nil || s.o.DB == nil {
		return false, nil
	}
	var chat bool
	err := s.o.DB.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations
		WHERE id = ? AND workspace_id = ? AND owner_id = ? AND origin_kind IS NULL)`, c.Conversation, c.Workspace, c.User).Scan(&chat)
	return chat, err
}

func (s *Service) beforeAsking(ctx context.Context, c Caller, name string, args json.RawMessage) error {
	if _, err := conversations.PrincipalOf(ctx, s.o.DB, c.Conversation); errors.Is(err, conversations.ErrShared) {
		return &Refusal{Status: http.StatusForbidden, Code: apierr.CodeConversationSharedTools, Message: err.Error()}
	} else if errors.Is(err, conversations.ErrInactive) {
		return &Refusal{Status: http.StatusForbidden, Message: err.Error()}
	} else if err != nil {
		return err
	}
	if err := s.admitAccountCall(ctx, c, name); err != nil {
		return err
	}
	if _, shaped := toolapproval.ArgumentObject(args); !shaped {
		return nil
	}
	k := &call{Caller: c}
	for _, id := range toolapproval.TargetSpaces(args) {
		sp, err := s.reach(ctx, k, id)
		if err != nil {
			return err
		}
		if err := s.admitSpace(ctx, c, sp.ID); err != nil {
			return err
		}
	}
	if policy := ownerOnlyPolicyOf(name, args); policy != nil && c.Conversation != 0 && c.Assistant == nil {
		return s.stillPrivate(ctx, k, policy.refusal)
	}
	return nil
}

func (s *Service) askOwner(ctx context.Context, c *Caller, name string, class Class, args json.RawMessage) (*granted, error) {
	chat, err := s.interactiveChat(ctx, *c)
	if err != nil {
		return nil, err
	}
	if !chat {
		s.countApproval(ctx, *c, class, (*agentactivity.Service).ApprovalUnavailable)
		s.noteRoutineRefusal(ctx, *c, class)
		return nil, approvalUnavailable(class)
	}
	if err := s.beforeAsking(ctx, *c, name, args); err != nil {
		return nil, err
	}
	call := toolapproval.Call{Workspace: c.Workspace, User: c.User, Conversation: c.Conversation, Tool: name, Class: string(class), Args: args}
	retired, err := s.approvals.Retire(ctx, c.Conversation)
	if err != nil {
		return nil, err
	}
	for _, expired := range retired {
		s.countApproval(ctx, *c, Class(expired), (*agentactivity.Service).ApprovalExpired)
	}
	for attempt := 0; ; attempt++ {
		id, err := s.approvals.Use(ctx, call)
		if err == nil {
			s.countApproval(ctx, *c, class, (*agentactivity.Service).ApprovalAllowed)
			g := &granted{store: s.approvals, id: id, call: call}
			c.Last = g
			return g, nil
		}
		if !errors.Is(err, toolapproval.ErrNotValid) {
			return nil, err
		}
		q, err := s.approvals.Ask(ctx, call)
		var held *toolapproval.RefusedError
		switch {
		case errors.As(err, &held):
			if held.First {
				s.countApproval(ctx, *c, class, (*agentactivity.Service).ApprovalDenied)
			}
			return nil, toolApprovalRefused(class, held.Until)
		case errors.Is(err, toolapproval.ErrBusy):
			s.countApproval(ctx, *c, class, (*agentactivity.Service).ApprovalBusy)
			return nil, approvalBusy(class)
		case errors.Is(err, toolapproval.ErrShape), errors.Is(err, toolapproval.ErrClass):
			s.countApproval(ctx, *c, class, (*agentactivity.Service).ApprovalUnavailable)
			return nil, approvalUnavailable(class)
		case errors.Is(err, toolapproval.ErrInactive):
			return nil, &Refusal{Status: http.StatusForbidden, Message: conversations.ErrInactive.Error()}
		case err != nil:
			return nil, err
		}
		if q.State == toolapproval.Allowed && attempt == 0 {
			continue
		}
		if q.New {
			s.countApproval(ctx, *c, class, (*agentactivity.Service).ApprovalAsked)
		}
		return nil, toolApprovalRequired(class, q.ID)
	}
}

func (s *Service) noteRoutineRefusal(ctx context.Context, c Caller, class Class) {
	if s.o.Routines == nil || c.Conversation < 1 || c.Token != "" || c.Assistant != nil {
		return
	}
	if err := s.o.Routines.NoteApprovalRefused(context.WithoutCancel(ctx), c.Workspace, c.User, c.Conversation, string(class)); err != nil {
		slog.WarnContext(ctx, "agent tools: recording a routine run's refused approval failed", "class", class, "err", err)
	}
}
