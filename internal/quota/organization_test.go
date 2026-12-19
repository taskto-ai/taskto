package quota

import (
	"context"
	"database/sql"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/access"
)

func spaceOf(id, workspace int64) access.Space { return access.Space{ID: id, WorkspaceID: workspace} }

func joinOrganization(t *testing.T, sqlDB *sql.DB, workspace, quotaWorkspace, quotaUser int64) {
	t.Helper()
	for _, q := range []struct {
		sql  string
		args []any
	}{
		{`INSERT OR IGNORE INTO organizations (id, name, created_at) VALUES (1, 'O', '2026-01-01T00:00:00.000Z')`, nil},
		{`INSERT OR IGNORE INTO organization_workspaces (workspace_id, organization_id, added_at) VALUES (?, 1, '2026-01-01T00:00:00.000Z')`, []any{workspace}},
		{`INSERT INTO organization_defaults (organization_id, storage_quota_workspace, storage_quota_user, updated_at)
			VALUES (1, ?, ?, '2026-01-01T00:00:00.000Z')
			ON CONFLICT (organization_id) DO UPDATE SET storage_quota_workspace = excluded.storage_quota_workspace,
				storage_quota_user = excluded.storage_quota_user`, []any{quotaWorkspace, quotaUser}},
	} {
		if _, err := sqlDB.Exec(q.sql, q.args...); err != nil {
			t.Fatal(err)
		}
	}
}

func TestTheEffectiveLimitIsTheStricterOfTheServersAndTheOrganizations(t *testing.T) {
	cases := map[string]struct {
		server, organization Limits
		want                 Limits
		wantSources          Sources
	}{
		"the organization is stricter": {
			Limits{Workspace: 1000, User: 100}, Limits{Workspace: 500, User: 50},
			Limits{Workspace: 500, User: 50}, Sources{Workspace: SourceOrganization, User: SourceOrganization},
		},
		"the server is stricter": {
			Limits{Workspace: 300, User: 30}, Limits{Workspace: 500, User: 50},
			Limits{Workspace: 300, User: 30}, Sources{Workspace: SourceServer, User: SourceServer},
		},
		"the server has none": {
			Limits{}, Limits{Workspace: 500, User: 50},
			Limits{Workspace: 500, User: 50}, Sources{Workspace: SourceOrganization, User: SourceOrganization},
		},
		"the organization has none": {
			Limits{Workspace: 500, User: 50}, Limits{},
			Limits{Workspace: 500, User: 50}, Sources{Workspace: SourceServer, User: SourceServer},
		},
		"neither has one": {
			Limits{}, Limits{},
			Limits{}, Sources{Workspace: SourceServer, User: SourceServer},
		},
		"equal values are the server's": {
			Limits{Workspace: 500, User: 50}, Limits{Workspace: 500, User: 50},
			Limits{Workspace: 500, User: 50}, Sources{Workspace: SourceServer, User: SourceServer},
		},
		"each limit is decided on its own": {
			Limits{Workspace: 1000, User: 10}, Limits{Workspace: 500, User: 50},
			Limits{Workspace: 500, User: 10}, Sources{Workspace: SourceOrganization, User: SourceServer},
		},
	}
	for name, c := range cases {
		t.Run(name, func(t *testing.T) {
			sqlDB := twoWorkspaces(t)
			joinOrganization(t, sqlDB, 1, c.organization.Workspace, c.organization.User)
			s := New(sqlDB, c.server, nil)
			got, err := s.Effective(context.Background(), sqlDB, 1)
			if err != nil {
				t.Fatal(err)
			}
			if got.Limits != c.want || got.Sources != c.wantSources {
				t.Errorf("effective = %+v %+v, want %+v %+v", got.Limits, got.Sources, c.want, c.wantSources)
			}
			outside, err := s.Effective(context.Background(), sqlDB, 2)
			if err != nil {
				t.Fatal(err)
			}
			if outside.Limits != c.server || outside.Sources != (Sources{Workspace: SourceServer, User: SourceServer}) {
				t.Errorf("a workspace outside the organization = %+v %+v, want the server's %+v", outside.Limits, outside.Sources, c.server)
			}
		})
	}
}

func TestAWorkspaceWithNoOrganizationOrNoDefaultsKeepsTheServersLimits(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	s := New(sqlDB, Limits{Workspace: 700, User: 70}, nil)
	for _, setup := range []string{
		``,
		`INSERT INTO organizations (id, name, created_at) VALUES (1, 'O', '2026-01-01T00:00:00.000Z')`,
		`INSERT INTO organization_workspaces (workspace_id, organization_id, added_at) VALUES (1, 1, '2026-01-01T00:00:00.000Z')`,
	} {
		if setup != "" {
			if _, err := sqlDB.Exec(setup); err != nil {
				t.Fatal(err)
			}
		}
		got, err := s.Effective(context.Background(), sqlDB, 1)
		if err != nil {
			t.Fatal(err)
		}
		if got.Limits != (Limits{Workspace: 700, User: 70}) {
			t.Errorf("after %q the effective limits are %+v", setup, got.Limits)
		}
	}
}

func TestAWriteIsRefusedAtTheOrganizationsLimitInTheOrganizationsWorkspacesOnly(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	joinOrganization(t, sqlDB, 1, 500, 0)
	files := &countedFiles{versioned: map[int64]int64{1: 400, 4: 400}, unversioned: map[int64]int64{}}
	s := New(sqlDB, Limits{Workspace: 10000}, files)
	ctx := context.Background()
	var over *Error
	if err := s.CheckDB(ctx, spaceOf(1, 1), 101); !errors.As(err, &over) || over.Scope != ScopeWorkspace || over.Limit != 500 {
		t.Fatalf("101 bytes past the organization's 500: %v", err)
	}
	if err := s.CheckDB(ctx, spaceOf(1, 1), 100); err != nil {
		t.Fatalf("100 bytes up to the organization's 500: %v", err)
	}
	if err := s.CheckDB(ctx, spaceOf(4, 2), 5000); err != nil {
		t.Fatalf("a workspace outside the organization was held to its limit: %v", err)
	}
}

func TestAWriteIsRefusedAtTheServersLimitWhenItIsTheStricter(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	joinOrganization(t, sqlDB, 1, 5000, 0)
	files := &countedFiles{versioned: map[int64]int64{1: 400}, unversioned: map[int64]int64{}}
	s := New(sqlDB, Limits{Workspace: 500}, files)
	var over *Error
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 101); !errors.As(err, &over) || over.Limit != 500 {
		t.Fatalf("101 bytes past the server's 500 with a looser organization: %v", err)
	}
}

func TestAnOrganizationLimitHoldsWhenTheServerHasNone(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	joinOrganization(t, sqlDB, 1, 500, 0)
	files := &countedFiles{versioned: map[int64]int64{1: 400}, unversioned: map[int64]int64{}}
	s := New(sqlDB, Limits{}, files)
	var over *Error
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 101); !errors.As(err, &over) || over.Limit != 500 {
		t.Fatalf("an unlimited server let an organization workspace past 500: %v", err)
	}
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 100); err != nil {
		t.Fatal(err)
	}
}

func TestAnUnlimitedOrganizationAddsNoLimit(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	joinOrganization(t, sqlDB, 1, 0, 0)
	files := &countedFiles{versioned: map[int64]int64{1: 400}, unversioned: map[int64]int64{}}
	s := New(sqlDB, Limits{Workspace: 500}, files)
	var over *Error
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 101); !errors.As(err, &over) || over.Limit != 500 {
		t.Fatalf("the server's own limit with an unlimited organization: %v", err)
	}
	s.SetLimits(Limits{})
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 1<<30); err != nil {
		t.Fatalf("nothing limits the workspace: %v", err)
	}
}

func TestAPrivateSpaceIsHeldToTheOrganizationsPerMemberLimit(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	joinOrganization(t, sqlDB, 1, 0, 50)
	files := &countedFiles{versioned: map[int64]int64{2: 40}, unversioned: map[int64]int64{}}
	s := New(sqlDB, Limits{User: 1000}, files)
	var over *Error
	if err := s.CheckDB(context.Background(), spaceOf(2, 1), 11); !errors.As(err, &over) || over.Scope != ScopeUser || over.Limit != 50 {
		t.Fatalf("11 bytes past the organization's 50 for a private space: %v", err)
	}
	if err := s.CheckDB(context.Background(), spaceOf(2, 1), 10); err != nil {
		t.Fatal(err)
	}
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 100); err != nil {
		t.Fatalf("a shared space is not a member's private space: %v", err)
	}
}

func TestALowerOrganizationDefaultAppliesToTheNextWriteWithoutARestart(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	joinOrganization(t, sqlDB, 1, 1000, 0)
	files := &countedFiles{versioned: map[int64]int64{1: 400}, unversioned: map[int64]int64{}}
	s := New(sqlDB, Limits{}, files)
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 200); err != nil {
		t.Fatal(err)
	}
	joinOrganization(t, sqlDB, 1, 450, 0)
	var over *Error
	if err := s.CheckDB(context.Background(), spaceOf(1, 1), 200); !errors.As(err, &over) || over.Limit != 450 {
		t.Fatalf("after lowering the default to 450: %v", err)
	}
}

func TestTheUsageViewsShowTheEffectiveLimitAndWhereItComes(t *testing.T) {
	sqlDB := twoWorkspaces(t)
	joinOrganization(t, sqlDB, 1, 500, 80)
	files := &countedFiles{versioned: map[int64]int64{1: 1, 2: 1, 3: 1, 4: 1}, unversioned: map[int64]int64{}}
	s := New(sqlDB, Limits{Workspace: 1000, User: 50}, files)
	ctx := context.Background()
	rep, err := s.Usage(ctx, 1)
	if err != nil {
		t.Fatal(err)
	}
	if rep.Quota != (Limits{Workspace: 500, User: 50}) || rep.Sources != (Sources{Workspace: SourceOrganization, User: SourceServer}) {
		t.Errorf("report %+v %+v", rep.Quota, rep.Sources)
	}
	for _, sp := range rep.Spaces {
		if sp.Owner != nil && sp.Limit != 50 {
			t.Errorf("space %d shows the limit %d, want 50", sp.ID, sp.Limit)
		}
	}
	mine, ok, err := s.Mine(ctx, 1, 1)
	if err != nil || !ok || mine.Limit != 50 {
		t.Fatalf("mine = %+v %v %v", mine, ok, err)
	}
	outside, err := s.Usage(ctx, 2)
	if err != nil {
		t.Fatal(err)
	}
	if outside.Quota != (Limits{Workspace: 1000, User: 50}) || outside.Sources != (Sources{Workspace: SourceServer, User: SourceServer}) {
		t.Errorf("a workspace outside the organization: %+v %+v", outside.Quota, outside.Sources)
	}
}
