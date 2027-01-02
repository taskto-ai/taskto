package conversations

import (
	"context"
	"errors"
	"fmt"
	"net/http"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/instancelimits"
	"taskto.ai/taskto/internal/providers"
)

func (s *Service) SetPolicy(g agentpolicy.Gate) { s.policy = g }

func (s *Service) deniedToolClasses(ctx context.Context, workspace int64) ([]string, error) {
	if s.policy == nil {
		return nil, fmt.Errorf("reading the agent policy: %w", agentpolicy.ErrNoPolicy)
	}
	denied, err := s.policy.DeniedToolClasses(ctx, workspace)
	if err != nil {
		return nil, fmt.Errorf("reading the agent policy: %w", err)
	}
	if denied == nil {
		denied = []string{}
	}
	return denied, nil
}

func (s *Service) usableModel(ctx context.Context, user, workspace int64, provider, modelID string) error {
	err := agentpolicy.UsableModel(ctx, s.policy, user, workspace, provider, modelID)
	if errors.Is(err, agentpolicy.ErrModelUnusable) {
		return ErrModelUnknown
	}
	return err
}

func (s *Service) probeModel(ctx context.Context, user, workspace int64, provider, modelID string) error {
	err := agentpolicy.ProbeUsableModel(ctx, s.policy, user, workspace, provider, modelID)
	if errors.Is(err, agentpolicy.ErrModelUnusable) {
		return ErrModelUnknown
	}
	return err
}

func (s *Service) admitModel(ctx context.Context, user, workspace int64, model agentrt.ModelRef) error {
	return agentpolicy.AdmitModel(ctx, s.policy, user, workspace, agentpolicy.ProviderSource(model.Provider), model.Provider, model.ModelID)
}

func (s *Service) checkModel(ctx context.Context, user, workspace int64, model agentrt.ModelRef) error {
	return agentpolicy.CheckModel(ctx, s.policy, user, workspace, agentpolicy.ProviderSource(model.Provider), model.Provider, model.ModelID)
}

func (s *Service) admitTurnModel(ctx context.Context, p Principal, model agentrt.ModelRef) error {
	if err := s.admitModel(ctx, p.User, p.Workspace, model); err != nil {
		return err
	}
	if s.accounts == nil {
		return nil
	}
	return s.accounts.AdmitTurn(ctx, p, model.Provider, model.ModelID, model.Account)
}

func (s *Service) checkTurnModel(ctx context.Context, user, workspace int64, model agentrt.ModelRef) error {
	if err := s.checkModel(ctx, user, workspace, model); err != nil || s.accounts == nil {
		return err
	}
	return s.accounts.CheckTurn(ctx, Principal{Workspace: workspace, User: user}, model.Provider, model.ModelID, model.Account)
}

func (s *Service) permittedChoices(ctx context.Context, user, workspace int64, choices []providers.Choice) ([]providers.Choice, error) {
	out := make([]providers.Choice, 0, len(choices))
	var denial error
	offered := false
	for _, c := range choices {
		kept := make([]providers.ModelChoice, 0, len(c.Models))
		for _, m := range c.Models {
			offered = true
			err := s.checkTurnModel(ctx, user, workspace, agentrt.ModelRef{Provider: c.Provider, ModelID: m.ID})
			switch {
			case err == nil:
				kept = append(kept, m)
			case isPolicyDenied(err):
				denial = err
			default:
				return nil, err
			}
		}
		c.Models = kept
		out = append(out, c)
	}
	if offered && denial != nil && !anyModel(out) {
		return nil, denial
	}
	return out, nil
}

func anyModel(choices []providers.Choice) bool {
	for _, c := range choices {
		if len(c.Models) > 0 {
			return true
		}
	}
	return false
}

func writeModelRefusal(w http.ResponseWriter, r *http.Request, err error) {
	if !answerDefiniteRefusal(w, err) {
		serverError(w, r, err)
	}
}

func answerDefiniteRefusal(w http.ResponseWriter, err error) bool {
	refusal := definiteRefusal(err)
	if refusal != nil {
		apierr.WriteError(w, refusal)
	}
	return refusal != nil
}

func definiteRefusal(err error) *apierr.Error {
	if denied, ok := agentpolicy.AsDenied(err); ok {
		return denied.API()
	}
	if exceeded, ok := budgets.AsExceeded(err); ok {
		return exceeded.API()
	}
	if full, ok := instancelimits.AsFull(err); ok {
		return full.API()
	}
	if errors.Is(err, ErrModelUnknown) {
		return apierr.New(http.StatusBadRequest, apierr.CodeModelUnknown, "unknown model")
	}
	return nil
}

func (s *Service) assistantModel(ctx context.Context, user, workspace int64, provider, modelID string) error {
	if provider == "" {
		return nil
	}
	if providers.IsComputer(provider) {
		return ErrAssistantRequest
	}
	err := s.usableModel(ctx, user, workspace, provider, modelID)
	if errors.Is(err, ErrModelUnknown) {
		return ErrAssistantRequest
	}
	return err
}

func isPolicyDenied(err error) bool {
	_, denied := agentpolicy.AsDenied(err)
	return denied
}
