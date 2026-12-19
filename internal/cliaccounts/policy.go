package cliaccounts

import (
	"context"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/cliworker"
)

func (s *Service) SetPolicy(a agentpolicy.Admitter) { s.policy = a }

func (c choice) source() agentpolicy.Source {
	switch {
	case c.shared != nil:
		return agentpolicy.SourceWorkspace
	case c.free:
		return agentpolicy.SourceServer
	}
	return agentpolicy.SourcePersonalCLI
}

func (s *Service) admitChoice(ctx context.Context, workspace int64, c choice, cli cliworker.CLI, model string) error {
	if c.cli() != cli {
		model = "default"
	}
	return agentpolicy.AdmitModel(ctx, s.policy, workspace, c.source(), cliProviderPrefix+string(c.cli()), model)
}

func (s *Service) permits(ctx context.Context, workspace int64, c choice, cli cliworker.CLI, model string) bool {
	return s.admitChoice(ctx, workspace, c, cli, model) == nil
}
