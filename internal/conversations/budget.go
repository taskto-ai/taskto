package conversations

import (
	"context"
	"log/slog"

	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/budgets"
)

func (s *Service) SetBudgets(g budgets.Gate) { s.budget = g }

func (s *Service) reserveTurn(ctx context.Context, p Principal, model agentrt.ModelRef) (*budgets.Reservation, error) {
	return s.reserve(ctx, p, model, false)
}

func (s *Service) reserve(ctx context.Context, p Principal, model agentrt.ModelRef, continuation bool) (*budgets.Reservation, error) {
	if s.budget == nil || isCLIProvider(model.Provider) {
		return nil, nil
	}
	funding, err := agentFunding(ctx, s.db, model.Provider)
	if err != nil {
		return nil, err
	}
	return s.budget.Reserve(ctx, budgets.Turn{Workspace: p.Workspace, User: p.User, Engine: model.Provider, Model: model.ModelID, Funding: funding, Continuation: continuation})
}

func (s *Service) reserveAdmitted(ctx context.Context, p Principal, model agentrt.ModelRef) (held *budgets.Reservation, keepRunning bool) {
	held, err := s.reserve(ctx, p, model, true)
	if err != nil {
		if !isBudgetExceeded(err) {
			slog.WarnContext(ctx, "conversations: reserving for the model a continue was admitted on", "conversation", p.Conversation, "err", err)
		}
		return nil, true
	}
	return held, false
}

func isBudgetExceeded(err error) bool {
	_, exceeded := budgets.AsExceeded(err)
	return exceeded
}
