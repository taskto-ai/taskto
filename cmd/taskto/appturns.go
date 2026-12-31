package main

import (
	"context"
	"errors"
	"time"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/conversations"
)

type appTurns struct{ conversations *conversations.Service }

func (a appTurns) StartAppTurn(ctx context.Context, t apps.AgentTurn) (apps.AgentTurnStarted, error) {
	started, err := a.conversations.Start(ctx, conversations.Start{
		Workspace:   t.Workspace,
		User:        t.User,
		Origin:      conversations.Origin{Kind: "app", Key: t.OriginKey, SpaceID: t.SpaceID, AppID: t.AppID},
		Title:       t.Title,
		Model:       agentrt.ModelRef{Provider: t.Provider, ModelID: t.ModelID},
		Prompt:      t.Prompt,
		PromptSpace: t.PromptSpace,
		Tools:       false,
	})
	switch {
	case err == nil:
		return apps.AgentTurnStarted{Conversation: started.Conversation.ID, Submission: started.Submission}, nil
	case errors.Is(err, conversations.ErrRuntimeDown):
		return apps.AgentTurnStarted{}, apps.ErrAgentUnavailable
	case errors.Is(err, conversations.ErrModelUnknown):
		return apps.AgentTurnStarted{}, apps.ErrAgentModelUnknown
	case errors.Is(err, conversations.ErrNotMember):
		return apps.AgentTurnStarted{}, apps.ErrAgentNotMember
	}
	return apps.AgentTurnStarted{}, err
}

func (a appTurns) OutcomeAppTurn(ctx context.Context, t apps.AgentTurn, conversation, submission int64, wait time.Duration) (apps.AgentOutcome, error) {
	o, err := a.conversations.Outcome(ctx, conversations.Ref{Workspace: t.Workspace, User: t.User, Conversation: conversation, OriginKey: t.OriginKey}, submission, wait)
	if errors.Is(err, conversations.ErrRuntimeDown) {
		return apps.AgentOutcome{}, apps.ErrAgentUnavailable
	}
	return apps.AgentOutcome{Settled: o.Settled, Status: o.Status, Reply: o.Reply}, err
}
func (a appTurns) StopAppTurn(ctx context.Context, t apps.AgentTurn, conversation int64) error {
	err := a.conversations.Stop(ctx, conversations.Ref{Workspace: t.Workspace, User: t.User, Conversation: conversation, OriginKey: t.OriginKey})
	if errors.Is(err, conversations.ErrRuntimeDown) {
		return apps.ErrAgentUnavailable
	}
	return err
}
