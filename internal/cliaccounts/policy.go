package cliaccounts

import (
	"context"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliworker"
)

func (s *Service) SetPolicy(g agentpolicy.Gate) { s.policy = g }

func (c choice) source() agentpolicy.Source {
	switch {
	case c.shared != nil:
		return agentpolicy.SourceWorkspace
	case c.free:
		return agentpolicy.SourceServer
	}
	return agentpolicy.SourcePersonalCLI
}

func (s *Service) admitChoice(ctx context.Context, user, workspace int64, c choice, cli cliworker.CLI, model string) error {
	if c.cli() != cli {
		model = "default"
	}
	return agentpolicy.AdmitModel(ctx, s.policy, user, workspace, c.source(), cliProviderPrefix+string(c.cli()), model)
}

func (s *Service) checkChoice(ctx context.Context, user, workspace int64, c choice, cli cliworker.CLI, model string) error {
	if c.cli() != cli {
		model = "default"
	}
	return agentpolicy.CheckModel(ctx, s.policy, user, workspace, c.source(), cliProviderPrefix+string(c.cli()), model)
}

func (s *Service) permits(ctx context.Context, user, workspace int64, c choice, cli cliworker.CLI, model string) bool {
	return s.checkChoice(ctx, user, workspace, c, cli, model) == nil
}
