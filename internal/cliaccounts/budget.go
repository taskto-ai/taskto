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
	return s.budget.Reserve(ctx, budgets.Turn{Workspace: p.Workspace, User: p.User, Engine: string(c.cli()), Model: c.modelFor(cli, model), Funding: fundingOfChoice(c)})
}

func budgetNotice() cliworker.Event {
	return cliworker.Event{Type: cliworker.EventNotice, Code: cliworker.NoticeBudgetExceeded, Text: "it did not continue on this workspace's account: your monthly spending limit is reached"}
}
