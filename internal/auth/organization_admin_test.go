package auth

import (
	"context"
	"errors"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

func TestTheMembershipWritesAskTheOrgAdminsScopeAgainInTheirOwnTransaction(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	ownerID := e.userID(owner)
	if _, err := e.db.Exec(`INSERT INTO organizations (name, created_at) VALUES ('Acme', '2026-12-18T00:00:00.000Z')`); err != nil {
		t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO organization_admins (organization_id, user_id, granted_at) VALUES (1, ?, '2026-12-18T00:00:00.000Z')`, ownerID); err != nil {
		t.Fatal(err)
	}
	acting := context.WithValue(audit.WithActor(context.Background(), ownerID), orgActingKey{}, true)

	for name, call := range map[string]func() error{
		"role":   func() error { return e.svc.setRole(acting, ws, ownerID, RoleMember) },
		"remove": func() error { return e.svc.removeMember(acting, ws, ownerID) },
		"invite": func() error {
			_, _, err := e.svc.createInvite(acting, ws, ownerID, "new@example.com", RoleMember)
			return err
		},
		"withdraw": func() error { return e.svc.deleteInvite(acting, ws, 1) },
	} {
		if err := call(); !errors.Is(err, errNoWorkspace) {
			t.Errorf("%s in a workspace outside the organization: %v, want errNoWorkspace", name, err)
		}
	}
	if n := e.count(`SELECT count(*) FROM audit_events WHERE action IN ('member_role_changed', 'member_removed', 'invite_created', 'invite_revoked')`); n != 0 {
		t.Errorf("refused writes recorded %d events", n)
	}

	if _, err := e.db.Exec(`INSERT INTO organization_workspaces (workspace_id, organization_id, added_at) VALUES (?, 1, '2026-12-18T00:00:00.000Z')`, ws); err != nil {
		t.Fatal(err)
	}
	if err := e.svc.setRole(acting, ws, ownerID, RoleMember); !errors.Is(err, errLastAdmin) {
		t.Errorf("the last admin through the organization: %v, want errLastAdmin", err)
	}
}
