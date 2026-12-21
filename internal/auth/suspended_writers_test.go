package auth

import (
	"context"
	"database/sql"
	"errors"
	"testing"
)

func TestTheOrgAdminsMembershipWritesAreRefusedWhileTheWorkspaceIsSuspendedAndWorkAfterTheCancel(t *testing.T) {
	o := newOrgEnv(t)
	member := o.addMember("member@example.com", o.acme)
	o.suspend(o.acme)
	for name, call := range map[string]func() error{
		"role":   func() error { return o.svc.setRole(o.acting, o.acme, member, RoleAdmin) },
		"remove": func() error { return o.svc.removeMember(o.acting, o.acme, member) },
		"invite": func() error {
			_, _, err := o.svc.createInvite(o.acting, o.acme, o.actorID, "new@example.com", RoleMember)
			return err
		},
	} {
		if err := call(); !errors.Is(err, errWorkspaceSuspended) {
			t.Errorf("%s in a suspended workspace: %v, want errWorkspaceSuspended", name, err)
		}
	}
	if o.role(o.acme, member) != RoleMember || o.count(`SELECT count(*) FROM invites WHERE email = 'new@example.com'`) != 0 {
		t.Fatal("a refused write changed something")
	}
	o.cancelSuspension(o.acme)
	if err := o.svc.setRole(o.acting, o.acme, member, RoleAdmin); err != nil {
		t.Fatalf("after the cancel: %v", err)
	}
}

func TestNobodyIsAddedToASuspendedWorkspaceByAnyPath(t *testing.T) {
	tm := newTeam(t, Options{})
	side := tm.e.addWorkspace(tm.ownerID, "Side")
	other := tm.e.addMember("someone@example.com", side)
	tm.e.suspend(side)
	if _, _, err := tm.e.svc.ProvisionUser(context.Background(), side, ProvisionInput{
		Issuer: testIssuer, ExternalID: "sub-9", Email: "late@example.test", Name: "Late", Active: true}); !errors.Is(err, errWorkspaceSuspended) {
		t.Fatalf("provisioning: %v, want errWorkspaceSuspended", err)
	}
	if n := tm.e.count(`SELECT count(*) FROM users WHERE email = 'late@example.test'`); n != 0 {
		t.Fatalf("%d accounts made by a refused provisioning", n)
	}
	err := tm.e.svc.write(context.Background(), func(tx *sql.Tx) error {
		_, err := tm.e.svc.addMember(context.Background(), tx, side, other+1000, RoleMember, sourceManual)
		return err
	})
	if !errors.Is(err, errWorkspaceSuspended) {
		t.Fatalf("addMember: %v, want errWorkspaceSuspended", err)
	}
}
