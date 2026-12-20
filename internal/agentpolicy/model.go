package agentpolicy

import (
	"context"
	"errors"
	"net/http"
	"regexp"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

type Admitter interface {
	Admit(ctx context.Context, req Request) (Decision, error)
}

var ErrNoPolicy = errors.New("agentpolicy: no policy is set")

var ErrModelUnusable = errors.New("agentpolicy: the model's provider is not the caller's to use")

type DeniedError struct{ Reason Reason }

func (e *DeniedError) Error() string { return "agent policy: " + string(e.Reason) }

func (e *DeniedError) API() *apierr.Error {
	return apierr.New(http.StatusForbidden, apierr.CodeAgentPolicyModelDenied, "the workspace's agent policy doesn't allow that model", apierr.Params{"reason": string(e.Reason)})
}

func AsDenied(err error) (*DeniedError, bool) {
	var d *DeniedError
	return d, errors.As(err, &d)
}

func ModelName(provider, modelID string) string { return provider + "/" + modelID }

var (
	personalProvider  = regexp.MustCompile(`^u[0-9]+-`)
	workspaceProvider = regexp.MustCompile(`^ws[0-9]+-`)
)

func ProviderSource(provider string) Source {
	switch {
	case personalProvider.MatchString(provider):
		return SourcePersonalProvider
	case workspaceProvider.MatchString(provider):
		return SourceWorkspace
	}
	return SourceServer
}

func AdmitModel(ctx context.Context, a Admitter, user, workspace int64, source Source, provider, modelID string) error {
	return admitModel(ctx, a, user, true, workspace, source, provider, modelID)
}

func CheckModel(ctx context.Context, a Admitter, user, workspace int64, source Source, provider, modelID string) error {
	return admitModel(ctx, a, user, false, workspace, source, provider, modelID)
}

func admitModel(ctx context.Context, a Admitter, user int64, record bool, workspace int64, source Source, provider, modelID string) error {
	if a == nil {
		return ErrNoPolicy
	}
	d, err := a.Admit(ctx, Request{Workspace: workspace, Kind: KindModelUse, Model: ModelName(provider, modelID), Source: source, User: user})
	if err != nil {
		return err
	}
	if !d.Allowed {
		if record {
			Refused(ctx, a, workspace, user, d.Reason)
		}
		return &DeniedError{Reason: d.Reason}
	}
	return nil
}

func UsableModel(ctx context.Context, a Admitter, user, workspace int64, provider, modelID string) error {
	if !providers.Usable(provider, user, workspace) {
		return ErrModelUnusable
	}
	return AdmitModel(ctx, a, user, workspace, ProviderSource(provider), provider, modelID)
}

func ProbeUsableModel(ctx context.Context, a Admitter, user, workspace int64, provider, modelID string) error {
	if !providers.Usable(provider, user, workspace) {
		return ErrModelUnusable
	}
	return CheckModel(ctx, a, user, workspace, ProviderSource(provider), provider, modelID)
}
