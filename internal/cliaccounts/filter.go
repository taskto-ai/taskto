package cliaccounts

import (
	"context"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/providers"
)

func (s *Service) PermitChoices(ctx context.Context, workspace, user int64, all []providers.Choice) ([]providers.Choice, error) {
	out := make([]providers.Choice, 0, len(all))
	for _, c := range all {
		if c.Scope != providers.ScopeCLI {
			out = append(out, c)
			continue
		}
		kept, err := s.permitCLI(ctx, conversations.Principal{Workspace: workspace, User: user}, c)
		if err != nil {
			return nil, err
		}
		if len(kept.Models)+len(kept.Listed) == 0 && len(c.Models)+len(c.Listed) > 0 {
			continue
		}
		out = append(out, kept)
	}
	return out, nil
}

func (s *Service) permitCLI(ctx context.Context, p conversations.Principal, c providers.Choice) (providers.Choice, error) {
	cli := cliOf(c)
	plan, err := s.planStart(ctx, p, cli)
	if err != nil {
		return providers.Choice{}, err
	}
	if c.Models, err = s.permitModels(ctx, p.Workspace, plan, cli, c.Models); err != nil {
		return providers.Choice{}, err
	}
	if c.Listed, err = s.permitModels(ctx, p.Workspace, plan, cli, c.Listed); err != nil {
		return providers.Choice{}, err
	}
	return c, nil
}

func (s *Service) permitModels(ctx context.Context, workspace int64, plan startPlan, cli cliworker.CLI, list []providers.ModelChoice) ([]providers.ModelChoice, error) {
	if list == nil {
		return nil, nil
	}
	kept := make([]providers.ModelChoice, 0, len(list))
	for _, m := range list {
		d := plan.forModel(m.ID)
		if d.refusal != "" || d.login {
			kept = append(kept, m)
			continue
		}
		err := s.admitChoice(ctx, 0, workspace, d.c, cli, m.ID)
		if _, denied := agentpolicy.AsDenied(err); err != nil && !denied {
			return nil, err
		}
		if err == nil {
			kept = append(kept, m)
		}
	}
	return kept, nil
}
