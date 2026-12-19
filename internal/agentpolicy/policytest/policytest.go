package policytest

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
)

func Put(t testing.TB, svc *agentpolicy.Service, workspace, admin int64, deniedClasses []string, allowAll string) {
	t.Helper()
	ctx := context.Background()
	current, err := svc.Get(ctx, workspace)
	if err != nil {
		t.Fatal(err)
	}
	models, providers, logins, spaces := []string{}, false, false, []agentpolicy.SpaceRef{}
	if deniedClasses == nil {
		deniedClasses = []string{}
	}
	if _, _, err := svc.Save(ctx, workspace, admin, agentpolicy.Update{
		Version: &current.Version, DeniedClasses: &deniedClasses, AllowedModels: &models, DenyPersonalProviders: &providers,
		DenyPersonalCLILogins: &logins, AllowAll: &allowAll, DeniedSpaces: &spaces,
	}); err != nil {
		t.Fatal(err)
	}
}

type Failing struct{}

func (Failing) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{}, errUnreadable
}

func (Failing) DeniedToolClasses(context.Context, int64) ([]string, error) { return nil, errUnreadable }

func (Failing) CapPermissions(context.Context, int64, string) (string, error) {
	return agentpolicy.PermissionsAsk, errUnreadable
}

var errUnreadable = errors.New("the agent policy can't be read")

type Allowing struct{}

func (Allowing) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{Allowed: true}, nil
}

func (Allowing) DeniedToolClasses(context.Context, int64) ([]string, error) { return nil, nil }

func (Allowing) CapPermissions(_ context.Context, _ int64, chosen string) (string, error) {
	return chosen, nil
}
