package cliaccounts

import (
	"context"

	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
)

func (s *Service) SetBudgets(g budgets.Gate) { s.budget = g }

func (s *Service) reserveTurn(ctx context.Context, p conversations.Principal, c choice, cli cliworker.CLI, model string) (*budgets.Reservation, error) {
	if s.budget == nil {
		return nil, nil
	}
	if c.cli() != cli {
		model = "default"
	}
	return s.budget.Reserve(ctx, budgets.Turn{Workspace: p.Workspace, User: p.User, Engine: string(c.cli()), Model: model, Funding: fundingOfChoice(c)})
}
