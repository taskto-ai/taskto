package conversations

import (
	"context"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/guidance"
)

func (s *Service) TurnGuidance(ctx context.Context, p Principal, tools bool) (guidance.Sections, bool, error) {
	agent, private, err := s.AgentForTurn(ctx, p.Workspace, p.User, p.Conversation)
	if err != nil || !private {
		return guidance.Sections{}, false, err
	}
	var sections guidance.Sections
	if agent != nil {
		sections.Agent, err = guidance.AgentSection(agent.Title, agent.Instructions)
		if err != nil {
			return guidance.Sections{}, false, err
		}
	}
	if tools && s.skillIndex != nil {
		sections.Skills = s.skillIndex(ctx, p.Workspace, p.User, p.Conversation)
	}
	return sections, true, nil
}

func (s *Service) guideInput(ctx context.Context, p Principal, tools bool, in *agentrt.Input) error {
	sections, _, err := s.TurnGuidance(ctx, p, tools)
	in.Agent, in.Skills = sections.Agent, sections.Skills
	return err
}
