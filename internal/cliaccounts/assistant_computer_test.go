//go:build unix

package cliaccounts

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

type onAComputer struct {
	*scriptedRuntime
	model agentrt.ModelRef
}

func (rt onAComputer) Model(context.Context, int64) (agentrt.ModelState, error) {
	return agentrt.ModelState{ModelRef: rt.model, Revision: startRevision}, nil
}

func TestAnAssistantsTurnIsNeverSentToAComputersModel(t *testing.T) {
	a := newAssistantEnv(t, Container)
	a.useRuntime(onAComputer{a.rt, agentrt.ModelRef{Provider: providers.ComputerProvider(a.owner.id, 9), ModelID: "qwen:8b"}})
	_, err := a.convs.AssistantOpen(t.Context(), a.grant(a.owner, "automatic", "ask"), conversations.AssistantPrompt{Prompt: "text"})
	if !errors.Is(err, conversations.ErrModelUnknown) {
		t.Errorf("the assistant's turn ended with %v", err)
	}
	if sent := a.rt.inputs(); len(sent) != 0 {
		t.Errorf("sent %+v", sent)
	}
}
