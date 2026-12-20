package skills

import (
	"context"
	"fmt"

	"taskto.ai/taskto/internal/agentpolicy"
)

func (s *Store) WithPolicy(a agentpolicy.Admitter) *Store {
	s.policy = a
	return s
}

func (s *Store) ForAgent(ctx context.Context, workspace, user, conversation int64) ([]Skill, error) {
	all, err := s.ForConversation(ctx, workspace, user, conversation)
	if err != nil {
		return nil, err
	}
	if s.policy == nil {
		return nil, fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	allowed := map[int64]bool{}
	kept := make([]Skill, 0, len(all))
	for _, sk := range all {
		if sk.SpaceID == nil || sk.Scope != ScopeSpace && sk.Scope != ScopeFolder {
			kept = append(kept, sk)
			continue
		}
		ok, known := allowed[*sk.SpaceID]
		if !known {
			d, err := s.policy.Admit(ctx, agentpolicy.Request{Workspace: workspace, Kind: agentpolicy.KindSpaceAccess, Space: *sk.SpaceID})
			if err != nil {
				return nil, fmt.Errorf("reading the agent policy: %w", err)
			}
			ok = d.Allowed
			allowed[*sk.SpaceID] = ok
		}
		if ok {
			kept = append(kept, sk)
		}
	}
	return kept, nil
}
