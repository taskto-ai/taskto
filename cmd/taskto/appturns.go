package main

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apps"
	"taskto.ai/taskto/internal/conversations"
)

type appTurns struct{ conversations *conversations.Service }

func (a appTurns) StartAppTurn(ctx context.Context, t apps.AgentTurn) (apps.AgentTurnStarted, error) {
	started, err := a.conversations.Start(ctx, conversations.Start{
		Workspace: t.Workspace,
		User:      t.User,
		Origin:    conversations.Origin{Kind: "app", Key: t.OriginKey, SpaceID: t.SpaceID, AppID: t.AppID},
		Title:     t.Title,
		Model:     agentrt.ModelRef{Provider: t.Provider, ModelID: t.ModelID},
		Prompt:    t.Prompt,
		Tools:     false,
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
