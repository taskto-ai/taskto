package agentpolicy

import (
	"context"
	"errors"

	"taskto.ai/taskto/internal/providers"
)

func PermitChoices(ctx context.Context, a Admitter, workspace int64, choices []providers.Choice) ([]providers.Choice, error) {
	out := make([]providers.Choice, 0, len(choices))
	for _, c := range choices {
		models, err := permitModels(ctx, a, workspace, c.Provider, c.Models)
		if err != nil {
			return nil, err
		}
		listed, err := permitModels(ctx, a, workspace, c.Provider, c.Listed)
		if err != nil {
			return nil, err
		}
		if len(models)+len(listed) == 0 && len(c.Models)+len(c.Listed) > 0 {
			continue
		}
		c.Models, c.Listed = models, listed
		out = append(out, c)
	}
	return out, nil
}

func permitModels(ctx context.Context, a Admitter, workspace int64, provider string, models []providers.ModelChoice) ([]providers.ModelChoice, error) {
	if models == nil {
		return nil, nil
	}
	kept := make([]providers.ModelChoice, 0, len(models))
	for _, m := range models {
		err := AdmitModel(ctx, a, 0, workspace, ProviderSource(provider), provider, m.ID)
		var denied *DeniedError
		switch {
		case err == nil:
			kept = append(kept, m)
		case errors.As(err, &denied), errors.Is(err, ErrInvalidRequest):
		default:
			return nil, err
		}
	}
	return kept, nil
}
