package conversations

import (
	"context"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/memory"
)

const memoryTool = "propose_memory"

func memoryChat(p Principal) memory.Chat {
	return memory.Chat{Person: memory.Person{Workspace: p.Workspace, User: p.User}, Conversation: p.Conversation}
}

func (s *Service) memoryToolHidden(ctx context.Context, p Principal, provider string) ([]string, error) {
	if !onOwnersLogin(provider) {
		may, err := memory.MayPropose(ctx, s.db, memoryChat(p))
		if err != nil || may {
			return nil, err
		}
	}
	return []string{memoryTool}, nil
}

func (s *Service) continueTools(ctx context.Context, p Principal, provider string) (agentrt.ContinueOption, error) {
	held, err := s.toolsHeld(ctx, p.Conversation)
	if err != nil {
		return nil, err
	}
	if held {
		return func(*agentrt.ContinueBody) {}, nil
	}
	denied, err := s.deniedToolClasses(ctx, p.Workspace)
	if err != nil {
		return nil, err
	}
	hidden, err := s.memoryToolHidden(ctx, p, provider)
	if err != nil {
		return nil, err
	}
	notes, err := s.memoryGiven(ctx, p, provider)
	return func(b *agentrt.ContinueBody) { b.DeniedClasses, b.HiddenTools, b.Memory = denied, hidden, &notes }, err
}

func (s *Service) memoryGiven(ctx context.Context, p Principal, provider string) (bool, error) {
	if onOwnersLogin(provider) {
		return false, nil
	}
	text, err := memory.New(s.db).ForTurn(ctx, memoryChat(p))
	return text != "", err
}

func (s *Service) takeMemory(ctx context.Context, p Principal, provider string) (bool, error) {
	chat := memoryChat(p)
	untaken, notes, err := memory.Untaken(ctx, s.db, chat)
	if err != nil {
		return false, err
	}
	if untaken {
		give := false
		if notes && !onOwnersLogin(provider) {
			if give, err = MarkOwnerOnly(ctx, s.db, p); err != nil {
				return false, err
			}
		}
		if err := memory.New(s.db).Take(ctx, chat, give); err != nil {
			return false, err
		}
	}
	return s.memoryGiven(ctx, p, provider)
}
