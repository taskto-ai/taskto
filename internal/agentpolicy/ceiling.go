package agentpolicy

import (
	"context"
	"slices"
)

type Gate interface {
	Admit(ctx context.Context, req Request) (Decision, error)
	DeniedToolClasses(ctx context.Context, workspace int64) ([]string, error)
	CapPermissions(ctx context.Context, workspace int64, chosen string) (string, error)
}

const (
	PermissionsAsk      = "ask"
	PermissionsAllowAll = "allow_all"
)

func (s *Service) DeniedToolClasses(ctx context.Context, workspace int64) ([]string, error) {
	p, err := load(ctx, s.db, workspace, false)
	if err != nil {
		return nil, err
	}
	return slices.Clone(p.DeniedClasses), nil
}

func (s *Service) CapPermissions(ctx context.Context, workspace int64, chosen string) (string, error) {
	if chosen != PermissionsAllowAll {
		return PermissionsAsk, nil
	}
	d, err := s.Admit(ctx, Request{Workspace: workspace, Kind: KindAllowAll})
	if err != nil || !d.Allowed {
		return PermissionsAsk, err
	}
	return PermissionsAllowAll, nil
}
