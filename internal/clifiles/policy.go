package clifiles

import (
	"context"
	"fmt"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/spacedeletion"
)

func (s *Service) denied(ctx context.Context, workspace int64, sp access.Space) (bool, error) {
	if s.o.Policy == nil {
		return false, fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	if sp.Kind != access.Shared {
		return false, nil
	}
	d, err := s.o.Policy.Admit(ctx, agentpolicy.Request{Workspace: workspace, Kind: agentpolicy.KindSpaceAccess, Space: sp.ID})
	if err != nil {
		return false, fmt.Errorf("reading the agent policy: %w", err)
	}
	return !d.Allowed, nil
}

func (s *Service) permitted(ctx context.Context, workspace int64, spaces []access.Space) ([]access.Space, error) {
	if s.o.Policy == nil {
		return nil, fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	out := make([]access.Space, 0, len(spaces))
	for _, sp := range spaces {
		denied, err := s.denied(ctx, workspace, sp)
		if err != nil {
			return nil, err
		}
		if !denied {
			out = append(out, sp)
		}
	}
	return out, nil
}

func (s *Service) staying(ctx context.Context, spaces []access.Space) ([]access.Space, error) {
	out := make([]access.Space, 0, len(spaces))
	for _, sp := range spaces {
		purging, err := spacedeletion.Purging(ctx, s.o.DB, sp.ID, sp.Generation)
		if err != nil {
			return nil, err
		}
		if !purging {
			out = append(out, sp)
		}
	}
	return out, nil
}
