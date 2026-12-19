package conversations

import (
	"context"
	"errors"
	"net/http"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
)

func (s *Service) SetPolicy(a agentpolicy.Admitter) { s.policy = a }

func (s *Service) usableModel(ctx context.Context, user, workspace int64, provider, modelID string) error {
	err := agentpolicy.UsableModel(ctx, s.policy, user, workspace, provider, modelID)
	if errors.Is(err, agentpolicy.ErrModelUnusable) {
		return ErrModelUnknown
	}
	return err
}

func (s *Service) admitModel(ctx context.Context, workspace int64, model agentrt.ModelRef) error {
	return agentpolicy.AdmitModel(ctx, s.policy, workspace, agentpolicy.ProviderSource(model.Provider), model.Provider, model.ModelID)
}

func writeModelRefusal(w http.ResponseWriter, r *http.Request, err error) {
	if denied, ok := agentpolicy.AsDenied(err); ok {
		apierr.WriteError(w, denied.API())
		return
	}
	if errors.Is(err, ErrModelUnknown) {
		apierr.Write(w, http.StatusBadRequest, apierr.CodeModelUnknown, "unknown model")
		return
	}
	serverError(w, r, err)
}

func (s *Service) assistantModel(ctx context.Context, user, workspace int64, provider, modelID string) error {
	if provider == "" {
		return nil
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
