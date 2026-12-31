package cliaccounts

import (
	"context"

	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/conversations"
	"taskto.ai/taskto/internal/instancelimits"
)

func (s *Service) SetBudgets(g budgets.Gate) { s.budget = g }

func (s *Service) reserveTurn(ctx context.Context, p conversations.Principal, turn string, c choice, cli cliworker.CLI, model string) (*budgets.Reservation, error) {
	t := s.budgetTurn(p, turn, c, cli, model)
	reserved, err := s.reserve(ctx, t)
	if _, full := instancelimits.AsFull(err); !full || !s.countsTurn(turn) {
		return reserved, err
	}
	t.Continuation = true
	return s.reserve(ctx, t)
}

func (s *Service) reserveContinuation(ctx context.Context, p conversations.Principal, turn string, c choice, cli cliworker.CLI, model string) (*budgets.Reservation, error) {
	t := s.budgetTurn(p, turn, c, cli, model)
	t.Continuation = true
	return s.reserve(ctx, t)
}

func (s *Service) reserveRunning(ctx context.Context, p conversations.Principal, turn string) (*budgets.Reservation, error) {
	return s.reserve(ctx, budgets.Turn{Workspace: p.Workspace, User: p.User, ID: turn, Continuation: true, AlreadyRuns: true})
}

func (s *Service) reserveSlot(ctx context.Context, p conversations.Principal) (*budgets.Reservation, error) {
	return s.reserve(ctx, budgets.Turn{Workspace: p.Workspace, User: p.User, Continuation: true, AlreadyRuns: true})
}

func (s *Service) budgetTurn(p conversations.Principal, turn string, c choice, cli cliworker.CLI, model string) budgets.Turn {
	return budgets.Turn{Workspace: p.Workspace, User: p.User, ID: turn, Engine: string(c.cli()), Model: c.modelFor(cli, model), Funding: fundingOfChoice(c)}
}

func (s *Service) reserve(ctx context.Context, t budgets.Turn) (*budgets.Reservation, error) {
	if s.budget == nil {
		return nil, nil
	}
	return s.budget.Reserve(ctx, t)
}

func budgetNotice() cliworker.Event {
	return cliworker.Event{Type: cliworker.EventNotice, Code: cliworker.NoticeBudgetExceeded, Text: "it did not continue on this workspace's account: your monthly spending limit is reached"}
}
