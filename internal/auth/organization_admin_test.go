package auth

import (
	"context"
	"database/sql"
	"errors"
	"net/http"
	"net/http/httptest"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

const stampForTests = "2026-12-18T00:00:00.000Z"

type orgEnv struct {
	*env
	owner    *client
	ownerID  int64
	setup    int64
	acme     int64
	actorID  int64
	operator context.Context
	acting   context.Context
}

func newOrgEnv(t *testing.T) *orgEnv {
	t.Helper()
	e := newEnv(t, Options{})
	owner, setup := e.setup()
	o := &orgEnv{env: e, owner: owner, ownerID: e.userID(owner), setup: setup}
	o.acme = e.addWorkspace(o.ownerID, "Acme")
	other := e.addWorkspace(o.ownerID, "Other")
	o.actorID = e.addMember("actor@example.com", other)
	e.exec(t, `INSERT INTO organizations (name, created_at) VALUES ('Acme', ?)`, stampForTests)
	e.exec(t, `INSERT INTO organization_workspaces (workspace_id, organization_id, added_at) VALUES (?, 1, ?)`, o.acme, stampForTests)
	e.exec(t, `INSERT INTO organization_admins (organization_id, user_id, granted_at) VALUES (1, ?, ?)`, o.actorID, stampForTests)
	o.operator = audit.WithActor(context.Background(), o.ownerID)
	o.acting = context.WithValue(audit.WithActor(context.Background(), o.actorID), orgActingKey{}, true)
	return o
}

func (o *orgEnv) role(workspace, user int64) Role {
	o.t.Helper()
	var role Role
	if err := o.db.QueryRow(`SELECT role FROM memberships WHERE workspace_id = ? AND user_id = ?`, workspace, user).Scan(&role); err != nil {
		o.t.Fatal(err)
	}
	return role
}

func (o *orgEnv) invitedByOrgAdmin(email string) int64 {
	o.t.Helper()
	inv, _, err := o.svc.createInvite(o.acting, o.acme, o.actorID, email, RoleMember)
	if err != nil {
		o.t.Fatal(err)
	}
	return inv.ID
}

func TestTheMembershipWritesAskTheOrgAdminsScopeAgainInTheirOwnTransaction(t *testing.T) {
	o := newOrgEnv(t)
	o.exec(t, `DELETE FROM organization_workspaces`)

	for name, call := range map[string]func() error{
		"role":   func() error { return o.svc.setRole(o.acting, o.acme, o.ownerID, RoleMember) },
		"remove": func() error { return o.svc.removeMember(o.acting, o.acme, o.ownerID) },
		"invite": func() error {
			_, _, err := o.svc.createInvite(o.acting, o.acme, o.actorID, "new@example.com", RoleMember)
			return err
		},
		"withdraw": func() error { return o.svc.deleteInvite(o.acting, o.acme, 1) },
	} {
		if err := call(); !errors.Is(err, errNoWorkspace) {
			t.Errorf("%s in a workspace outside the organization: %v, want errNoWorkspace", name, err)
		}
	}
	if n := o.count(`SELECT count(*) FROM audit_events WHERE action IN ('member_role_changed', 'member_removed', 'invite_created', 'invite_revoked')`); n != 0 {
		t.Errorf("refused writes recorded %d events", n)
	}

	o.exec(t, `INSERT INTO organization_workspaces (workspace_id, organization_id, added_at) VALUES (?, 1, ?)`, o.acme, stampForTests)
	if err := o.svc.setRole(o.acting, o.acme, o.ownerID, RoleMember); !errors.Is(err, errLastAdmin) {
		t.Errorf("the last admin through the organization: %v, want errLastAdmin", err)
	}
}

func TestTheSetupWorkspaceCannotBeManagedThroughTheOrgAdminsWrites(t *testing.T) {
	o := newOrgEnv(t)
	o.exec(t, `INSERT INTO organization_workspaces (workspace_id, organization_id, added_at) VALUES (?, 1, ?)`, o.setup, stampForTests)
	second := o.addMember("second@example.com", o.setup)
	third := o.addMember("third@example.com", o.setup)
	o.exec(t, `UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, o.setup, second)
	o.exec(t, `INSERT INTO invites (workspace_id, token_hash, email, role, created_by, expires_at)
		VALUES (?, 'hash', 'pending@example.com', 'admin', ?, '2999-01-01T00:00:00.000Z')`, o.setup, o.ownerID)
	events := o.count(`SELECT count(*) FROM audit_events`)

	for name, call := range map[string]func() error{
		"promote a member to admin": func() error { return o.svc.setRole(o.acting, o.setup, third, RoleAdmin) },
		"invite as admin": func() error {
			_, _, err := o.svc.createInvite(o.acting, o.setup, o.actorID, "new@example.com", RoleAdmin)
			return err
		},
		"demote an admin":    func() error { return o.svc.setRole(o.acting, o.setup, second, RoleMember) },
		"remove an admin":    func() error { return o.svc.removeMember(o.acting, o.setup, second) },
		"withdraw an invite": func() error { return o.svc.deleteInvite(o.acting, o.setup, 1) },
		"remove a member":    func() error { return o.svc.removeMember(o.acting, o.setup, third) },
		"invite as a member": func() error {
			_, _, err := o.svc.createInvite(o.acting, o.setup, o.actorID, "plain@example.com", RoleMember)
			return err
		},
	} {
		if err := call(); !errors.Is(err, errNoWorkspace) {
			t.Errorf("%s in the setup workspace: %v, want errNoWorkspace", name, err)
		}
	}
	if got := o.role(o.setup, third); got != RoleMember {
		t.Errorf("a member of the setup workspace became %s", got)
	}
	if got := o.role(o.setup, second); got != RoleAdmin {
		t.Errorf("an admin of the setup workspace became %s", got)
	}
	if n := o.count(`SELECT count(*) FROM invites WHERE workspace_id = ?`, o.setup); n != 1 {
		t.Errorf("invites of the setup workspace = %d, want the one that was there", n)
	}
	if n := o.count(`SELECT count(*) FROM audit_events`); n != events {
		t.Errorf("refused writes recorded %d events", n-events)
	}
	if ok, err := isOperator(context.Background(), o.db, second); err != nil || !ok {
		t.Errorf("the second operator: %v %v", ok, err)
	}
}

func TestAnOrgAdminGrantsThemselvesNothing(t *testing.T) {
	o := newOrgEnv(t)
	events := o.count(`SELECT count(*) FROM audit_events`)
	for _, email := range []string{"actor@example.com", "Actor@Example.com"} {
		if _, _, err := o.svc.createInvite(o.acting, o.acme, o.actorID, email, RoleAdmin); !errors.Is(err, errOrgSelfGrant) {
			t.Errorf("an invitation to their own address %q: %v, want errOrgSelfGrant", email, err)
		}
	}
	if n := o.count(`SELECT count(*) FROM invites WHERE workspace_id = ?`, o.acme); n != 0 {
		t.Errorf("invites = %d", n)
	}
	o.exec(t, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, o.acme, o.actorID)
	if err := o.svc.setRole(o.acting, o.acme, o.actorID, RoleAdmin); !errors.Is(err, errOrgSelfGrant) {
		t.Errorf("promoting themselves: %v, want errOrgSelfGrant", err)
	}
	if got := o.role(o.acme, o.actorID); got != RoleMember {
		t.Errorf("their role became %s", got)
	}
	if n := o.count(`SELECT count(*) FROM audit_events WHERE action IN ('invite_created', 'member_role_changed')`); n != 0 {
		t.Errorf("refused grants recorded %d events", n-events)
	}
	other := o.addMember("other@example.com", o.acme)
	if err := o.svc.setRole(o.acting, o.acme, other, RoleAdmin); err != nil {
		t.Errorf("changing someone else's role: %v", err)
	}
}

func TestAnInvitationAnOrgAdminMadeIsNeverAcceptedByThem(t *testing.T) {
	o := newOrgEnv(t)
	id := o.invitedByOrgAdmin("friend@example.com")
	pending := pendingInvite{id: id, workspaceID: o.acme, email: "friend@example.com", role: RoleMember}
	if err := o.svc.acceptAsUser(context.Background(), pending, o.actorID); !errors.Is(err, errInviteInvalid) {
		t.Errorf("the org admin accepting their own invitation: %v, want errInviteInvalid", err)
	}
	if n := o.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, o.acme, o.actorID); n != 0 {
		t.Errorf("the org admin joined %d times", n)
	}
	if n := o.count(`SELECT count(*) FROM invites WHERE id = ? AND accepted_at IS NULL`, id); n != 1 {
		t.Errorf("the refused acceptance used the invitation")
	}
	friend := o.addMember("friend@example.com", o.setup)
	if err := o.svc.acceptAsUser(context.Background(), pending, friend); err != nil {
		t.Errorf("the invitee accepting: %v", err)
	}
}

func TestAnOrgAdminsInvitationsEndWithTheRoleOrTheWorkspace(t *testing.T) {
	o := newOrgEnv(t)
	plain, _, err := o.svc.createInvite(o.operator, o.acme, o.ownerID, "plain@example.com", RoleMember)
	if err != nil {
		t.Fatal(err)
	}
	mine := o.invitedByOrgAdmin("one@example.com")
	again := o.invitedByOrgAdmin("two@example.com")

	if err := o.svc.removeOrganizationAdmin(o.operator, o.actorID); err != nil {
		t.Fatal(err)
	}
	if n := o.count(`SELECT count(*) FROM invites WHERE id IN (?, ?)`, mine, again); n != 0 {
		t.Errorf("the invitations of an org admin who lost the role: %d left", n)
	}
	if n := o.count(`SELECT count(*) FROM invites WHERE id = ?`, plain.ID); n != 1 {
		t.Errorf("an invitation that wasn't the org admin's was revoked")
	}
	if n := o.count(`SELECT count(*) FROM audit_events WHERE action = 'invite_revoked' AND workspace_id = ? AND details LIKE '%"org_admin":true%' AND details LIKE '%"cascade":true%'`, o.acme); n != 2 {
		t.Errorf("invite_revoked events = %d, want 2", n)
	}

	o.exec(t, `INSERT INTO organization_admins (organization_id, user_id, granted_at) VALUES (1, ?, ?)`, o.actorID, stampForTests)
	left := o.invitedByOrgAdmin("three@example.com")
	if err := o.svc.setWorkspaceInOrganization(o.operator, o.acme, false); err != nil {
		t.Fatal(err)
	}
	if n := o.count(`SELECT count(*) FROM invites WHERE id = ?`, left); n != 0 {
		t.Errorf("an invitation of a workspace that left the organization is still there")
	}
	if n := o.count(`SELECT count(*) FROM invites WHERE id = ?`, plain.ID); n != 1 {
		t.Errorf("an invitation that wasn't the org admin's was revoked")
	}
}

func TestAnOrgAdminsInvitationIsRefusedAtAcceptanceWhenTheScopeIsGone(t *testing.T) {
	for name, revoke := range map[string]string{
		"the role is gone":           `DELETE FROM organization_admins`,
		"the workspace left":         `DELETE FROM organization_workspaces`,
		"the creator is disabled":    `UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = (SELECT user_id FROM organization_admins)`,
		"the creator's account went": `UPDATE invites SET created_by = NULL`,
	} {
		t.Run(name, func(t *testing.T) {
			o := newOrgEnv(t)
			id := o.invitedByOrgAdmin("friend@example.com")
			o.exec(t, revoke)
			friend := o.addMember("friend@example.com", o.setup)
			pending := pendingInvite{id: id, workspaceID: o.acme, email: "friend@example.com", role: RoleMember}
			if err := o.svc.acceptAsUser(context.Background(), pending, friend); !errors.Is(err, errInviteInvalid) {
				t.Errorf("accepting: %v, want errInviteInvalid", err)
			}
			if n := o.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, o.acme, friend); n != 0 {
				t.Errorf("the invitee joined")
			}
		})
	}
}

func TestTheOrgAdminsReadsAskTheirScopeAgainAndReadOneSnapshot(t *testing.T) {
	o := newOrgEnv(t)
	o.exec(t, `INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, o.acme, o.actorID)

	err := o.svc.readAsOrgAdmin(o.acting, o.acme, func(tx *sql.Tx, org Organization) error {
		o.exec(t, `DELETE FROM organization_admins`)
		o.exec(t, `DELETE FROM organization_workspaces`)
		view, err := organizationView(o.acting, tx, org)
		if err != nil {
			return err
		}
		if len(view.Workspaces) != 1 || view.Organization.Name != "Acme" {
			t.Errorf("the overview of a read that a revocation overlapped: %+v", view)
		}
		members, err := Roster(o.acting, tx, o.acme, RosterPage{})
		if err != nil {
			return err
		}
		if len(members) != 2 {
			t.Errorf("the roster of a read that a revocation overlapped: %d members", len(members))
		}
		return nil
	})
	if err != nil {
		t.Fatalf("the read that began while the role was held: %v", err)
	}
	if err := o.svc.readAsOrgAdmin(o.acting, o.acme, func(*sql.Tx, Organization) error {
		t.Error("a read ran after the role was revoked")
		return nil
	}); !errors.Is(err, errNoOrganization) {
		t.Errorf("a read after the role was revoked: %v, want errNoOrganization", err)
	}
}

func TestTheOverviewIsNeverAnEmptyOrganizationAfterARevocation(t *testing.T) {
	o := newOrgEnv(t)
	o.exec(t, `DELETE FROM organization_admins`)
	req := httptest.NewRequest(http.MethodGet, "/api/organization", nil).WithContext(context.WithValue(o.acting, userKey{}, User{ID: o.actorID}))
	rec := httptest.NewRecorder()
	o.svc.handleOrganizationView(rec, req)
	if rec.Code != http.StatusNotFound {
		t.Errorf("the overview after the role was revoked = %d %s, want 404", rec.Code, rec.Body)
	}
	for _, handler := range []http.HandlerFunc{o.svc.handleOrgMembers, o.svc.handleOrgInvites} {
		rec := httptest.NewRecorder()
		ctx := context.WithValue(req.Context(), membershipKey{}, Membership{WorkspaceID: o.acme, Role: RoleAdmin})
		handler(rec, req.WithContext(ctx))
		if rec.Code != http.StatusNotFound {
			t.Errorf("a roster or invitation read after the role was revoked = %d %s, want 404", rec.Code, rec.Body)
		}
	}
}

func TestTheMembershipWritesRefuseARevokedRoleWhileTheWorkspaceIsStillInTheOrganization(t *testing.T) {
	o := newOrgEnv(t)
	o.exec(t, `DELETE FROM organization_admins`)
	for name, call := range map[string]func() error{
		"role":   func() error { return o.svc.setRole(o.acting, o.acme, o.ownerID, RoleMember) },
		"remove": func() error { return o.svc.removeMember(o.acting, o.acme, o.ownerID) },
		"invite": func() error {
			_, _, err := o.svc.createInvite(o.acting, o.acme, o.actorID, "new@example.com", RoleMember)
			return err
		},
		"withdraw": func() error { return o.svc.deleteInvite(o.acting, o.acme, 1) },
	} {
		if err := call(); !errors.Is(err, errNoWorkspace) {
			t.Errorf("%s with the role revoked and the workspace attached: %v, want errNoWorkspace", name, err)
		}
	}
	if n := o.count(`SELECT count(*) FROM audit_events WHERE action IN ('member_role_changed', 'member_removed', 'invite_created', 'invite_revoked')`); n != 0 {
		t.Errorf("refused writes recorded %d events", n)
	}
}
