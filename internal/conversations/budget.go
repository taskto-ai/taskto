package conversations

import (
	"context"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/budgets"
)

func (s *Service) SetBudgets(g budgets.Gate) { s.budget = g }

func (s *Service) reserveTurn(ctx context.Context, p Principal, model agentrt.ModelRef) (*budgets.Reservation, error) {
	if s.budget == nil || isCLIProvider(model.Provider) {
		return nil, nil
	}
	funding, err := agentFunding(ctx, s.db, model.Provider)
	if err != nil {
		return nil, err
	}
	return s.budget.Reserve(ctx, budgets.Turn{Workspace: p.Workspace, User: p.User, Engine: model.Provider, Model: model.ModelID, Funding: funding})
}

func isBudgetExceeded(err error) bool {
	_, exceeded := budgets.AsExceeded(err)
	return exceeded
}
