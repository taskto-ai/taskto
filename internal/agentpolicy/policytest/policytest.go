package policytest

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/agentactivity"
	"taskto.ai/taskto/internal/agentpolicy"
)

func Recording(db *sql.DB) *agentpolicy.Service {
	return agentpolicy.New(db).WithRecorder(agentactivity.New(db))
}

func Denials(t testing.TB, db *sql.DB, user int64, rule agentpolicy.Reason) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRowContext(context.Background(), `SELECT COALESCE(SUM(count), 0) FROM agent_activity_daily WHERE kind = 'denial' AND user_id = ? AND name = ?`, user, string(rule)).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func AllDenials(t testing.TB, db *sql.DB) int64 {
	t.Helper()
	var n int64
	if err := db.QueryRowContext(context.Background(), `SELECT COALESCE(SUM(count), 0) FROM agent_activity_daily WHERE kind = 'denial'`).Scan(&n); err != nil {
		t.Fatal(err)
	}
	return n
}

func Put(t testing.TB, svc *agentpolicy.Service, workspace, admin int64, deniedClasses []string, allowAll string) {
	t.Helper()
	PutApprovals(t, svc, workspace, admin, deniedClasses, nil, allowAll)
}

func PutApprovals(t testing.TB, svc *agentpolicy.Service, workspace, admin int64, deniedClasses, approvalClasses []string, allowAll string) {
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
	if approvalClasses == nil {
		approvalClasses = []string{}
	}
	if _, _, err := svc.Save(ctx, workspace, admin, agentpolicy.Update{
		Version: &current.Version, DeniedClasses: &deniedClasses, ApprovalClasses: &approvalClasses, AllowedModels: &models, DenyPersonalProviders: &providers,
		DenyPersonalCLILogins: &logins, AllowAll: &allowAll, DeniedSpaces: &spaces,
	}); err != nil {
		t.Fatal(err)
	}
}

func PutDeniedSpaces(t testing.TB, db *sql.DB, svc *agentpolicy.Service, workspace, admin int64, spaces ...int64) {
	t.Helper()
	ctx := context.Background()
	current, err := svc.Get(ctx, workspace)
	if err != nil {
		t.Fatal(err)
	}
	refs := []agentpolicy.SpaceRef{}
	for _, id := range spaces {
		var generation int64
		if err := db.QueryRowContext(ctx, `SELECT generation FROM spaces WHERE id = ?`, id).Scan(&generation); err != nil {
			t.Fatal(err)
		}
		refs = append(refs, agentpolicy.SpaceRef{ID: id, Generation: generation})
	}
	if _, _, err := svc.Save(ctx, workspace, admin, agentpolicy.Update{
		Version: &current.Version, DeniedClasses: &current.DeniedClasses, ApprovalClasses: &current.ApprovalClasses, AllowedModels: &current.AllowedModels,
		DenyPersonalProviders: &current.DenyPersonalProviders, DenyPersonalCLILogins: &current.DenyPersonalCLILogins,
		AllowAll: &current.AllowAll, DeniedSpaces: &refs,
	}); err != nil {
		t.Fatal(err)
	}
}

type Failing struct{}

func (Failing) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{}, errUnreadable
}

func (Failing) DeniedToolClasses(context.Context, int64) ([]string, error) { return nil, errUnreadable }

func (Failing) DeniedSpaces(context.Context, int64) ([]int64, error) { return nil, errUnreadable }

func (Failing) CapPermissions(context.Context, int64, string) (string, error) {
	return agentpolicy.PermissionsAsk, errUnreadable
}

var errUnreadable = errors.New("the agent policy can't be read")

type Allowing struct{}

func (Allowing) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{Allowed: true}, nil
}

func (Allowing) DeniedToolClasses(context.Context, int64) ([]string, error) { return nil, nil }

func (Allowing) DeniedSpaces(context.Context, int64) ([]int64, error) { return nil, nil }

func (Allowing) CapPermissions(_ context.Context, _ int64, chosen string) (string, error) {
	return chosen, nil
}

func Group(t testing.TB, db *sql.DB, workspace int64, name string, members ...int64) int64 {
	t.Helper()
	var id int64
	if err := db.QueryRowContext(context.Background(), `INSERT INTO scim_groups (workspace_id, display_name) VALUES (?, ?) RETURNING id`, workspace, name).Scan(&id); err != nil {
		t.Fatal(err)
	}
	for _, m := range members {
		if _, err := db.ExecContext(context.Background(), `INSERT INTO scim_group_members (group_id, user_id) VALUES (?, ?)`, id, m); err != nil {
			t.Fatal(err)
		}
	}
	return id
}

func GroupModels(t testing.TB, svc *agentpolicy.Service, workspace, admin, group int64, models ...string) {
	t.Helper()
	if models == nil {
		models = []string{}
	}
	if _, _, err := svc.SetGroupModels(context.Background(), workspace, admin, group, agentpolicy.GroupUpdate{Models: &models}); err != nil {
		t.Fatal(err)
	}
}

func Leave(t testing.TB, db *sql.DB, group, user int64) {
	t.Helper()
	if _, err := db.ExecContext(context.Background(), `DELETE FROM scim_group_members WHERE group_id = ? AND user_id = ?`, group, user); err != nil {
		t.Fatal(err)
	}
}
