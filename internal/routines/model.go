package routines

import (
	"context"
	"database/sql"
	"strings"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/providers"
)

func (s *Service) SetPolicy(a agentpolicy.Admitter) { s.policy = a }

func isBudgetExceeded(err error) bool {
	_, exceeded := budgets.AsExceeded(err)
	return exceeded
}

func isInstanceFull(err error) bool {
	_, full := instancelimits.AsFull(err)
	return full
}

func isDenied(err error) bool {
	_, denied := agentpolicy.AsDenied(err)
	return denied
}

func (s *Service) admitModel(ctx context.Context, tx *sql.Tx, user, workspace int64, provider, modelID string) error {
	if provider == "" {
		return nil
	}
	return agentpolicy.CheckModel(ctx, agentpolicy.On(s.policy, tx), user, workspace, agentpolicy.ProviderSource(provider), provider, modelID)
}

type Models func(ctx context.Context, workspace, user int64) ([]providers.Choice, error)

func (s *Service) SetModels(models Models) { s.models = models }

func (s *Service) runModel(ctx context.Context, owner int64, r Routine, run runRow) (agentrt.ModelRef, string, error) {
	if r.Model.Provider != "" {
		return agentrt.ModelRef{Provider: r.Model.Provider, ModelID: r.Model.ModelID, Account: r.Model.Account}, "", nil
	}
	found, err := s.defaultModel(ctx, r.WorkspaceID, owner)
	if err != nil || found != (agentrt.ModelRef{}) {
		return found, "", err
	}
	started, err := s.hasConversation(ctx, originKey(run.ID))
	if err != nil || started {
		return agentrt.ModelRef{}, "", err
	}
	if off, ok := s.starter.(runtimeSwitch); ok && off.RuntimeOff() {
		return agentrt.ModelRef{}, string(apierr.CodeRoutineAgentUnavailable), nil
	}
	return agentrt.ModelRef{}, string(apierr.CodeRoutineNoModel), nil
}

type runtimeSwitch interface{ RuntimeOff() bool }

func (s *Service) defaultModel(ctx context.Context, workspace, owner int64) (agentrt.ModelRef, error) {
	if s.models == nil {
		return agentrt.ModelRef{}, nil
	}
	choices, err := s.models(ctx, workspace, owner)
	if err != nil {
		return agentrt.ModelRef{}, err
	}
	for _, c := range choices {
		if c.Scope == providers.ScopeCLI || c.Scope == providers.ScopeComputer || strings.HasPrefix(c.Provider, providers.CLIProviderPrefix) || c.Provider == "" {
			continue
		}
		for _, m := range c.Models {
			if m.ID == "" {
				continue
			}
			switch err := s.admitModel(ctx, nil, owner, workspace, c.Provider, m.ID); {
			case err == nil:
				return agentrt.ModelRef{Provider: c.Provider, ModelID: m.ID}, nil
			case !isDenied(err):
				return agentrt.ModelRef{}, err
			}
		}
	}
	return agentrt.ModelRef{}, nil
}

func (s *Service) hasConversation(ctx context.Context, origin string) (bool, error) {
	var found bool
	err := s.db.QueryRowContext(ctx, `SELECT EXISTS (SELECT 1 FROM conversations WHERE origin = ?)`, origin).Scan(&found)
	return found, err
}
