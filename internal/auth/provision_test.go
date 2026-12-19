package auth

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

const testIssuer = "https://idp.example.test"

func (tm *team) provision(subject, email string, active bool) (ProvisionedUser, bool) {
	tm.e.t.Helper()
	u, created, err := tm.e.svc.ProvisionUser(context.Background(), tm.ws, ProvisionInput{
		Issuer: testIssuer, ExternalID: subject, Email: email, Name: "Person " + subject, Active: active})
	if err != nil {
		tm.e.t.Fatalf("provisioning %s: %v", email, err)
	}
	return u, created
}

func (tm *team) handOver(user int64, subject string) {
	tm.e.t.Helper()
	ctx := audit.WithActor(context.Background(), tm.ownerID)
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, user, testIssuer, subject); err != nil {
		tm.e.t.Fatal(err)
	}
}

func (tm *team) source(user int64) string {
	tm.e.t.Helper()
	var source string
	if err := tm.e.db.QueryRow(`SELECT source FROM memberships WHERE workspace_id = ? AND user_id = ?`, tm.ws, user).Scan(&source); err != nil {
		return ""
	}
	return source
}

func (tm *team) provisioningEvents(action string) int {
	tm.e.t.Helper()
	return tm.e.count(`SELECT count(*) FROM audit_events WHERE action = ? AND actor_kind = 'provisioning' AND actor_id IS NULL`, action)
}

func TestProvisioningMakesAnAccountWithNoPasswordAndRecordsItAsTheProvisioningClient(t *testing.T) {
	tm := newTeam(t, Options{})
	u, created := tm.provision("sub-1", "New@Example.test", true)
	if !created || !u.Active || u.Email != "new@example.test" || u.ExternalID != "sub-1" || u.Issuer != testIssuer {
		t.Fatalf("%+v %v", u, created)
	}
	if tm.source(u.ID) != "scim" || tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND password_hash = ''`, u.ID) != 1 {
		t.Fatal("not a directory member with no password")
	}
	if tm.e.count(`SELECT count(*) FROM spaces WHERE kind = 'private' AND owner_id = ? AND workspace_id = ?`, u.ID, tm.ws) != 1 {
		t.Fatal("no private space")
	}
	if tm.provisioningEvents(audit.SCIMUserCreated) != 1 {
		t.Fatal("no event as the provisioning client")
	}
	again, created := tm.provision("sub-1", "new@example.test", true)
	if created || again.ID != u.ID || tm.provisioningEvents(audit.SCIMUserCreated) != 1 {
		t.Fatalf("a replay: %+v %v", again, created)
	}
	if got := tm.e.svc.SSOIssuers(); len(got) != 0 {
		t.Fatalf("issuers %v", got)
	}
}

func TestProvisioningNeverLinksByEmailAndNeverTouchesAManualMember(t *testing.T) {
	tm := newTeam(t, Options{})
	_, _, err := tm.e.svc.ProvisionUser(context.Background(), tm.ws, ProvisionInput{Issuer: testIssuer, ExternalID: "sub-m", Email: "member@example.com", Active: true})
	if !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("an email that has an account: %v", err)
	}
	if _, err := tm.e.svc.ProvisionedUser(context.Background(), tm.ws, tm.memberID); !errors.Is(err, ErrProvisionedNotFound) {
		t.Fatalf("a manual member is seen: %v", err)
	}
	for name, run := range map[string]func() error{
		"update": func() error {
			active := false
			_, err := tm.e.svc.UpdateProvisionedUser(context.Background(), tm.ws, tm.memberID, ProvisionChange{Active: &active})
			return err
		},
		"remove": func() error { return tm.e.svc.RemoveProvisionedUser(context.Background(), tm.ws, tm.memberID) },
	} {
		if err := run(); !errors.Is(err, ErrProvisionedNotFound) {
			t.Errorf("%s: %v", name, err)
		}
	}
	if tm.source(tm.memberID) != "manual" || tm.e.count(`SELECT count(*) FROM users WHERE disabled_at IS NOT NULL`) != 0 {
		t.Fatal("a manual member changed")
	}
}

func TestDeactivatingAHandedOverMemberEndsAccessHereAndDisablesAnAccountWithNoOtherWorkspace(t *testing.T) {
	tm := newTeam(t, Options{})
	tm.handOver(tm.memberID, "sub-member")
	tm.e.exec(t, `INSERT INTO spaces (id, workspace_id, kind, name) VALUES (900, ?, 'shared', 'Team')`, tm.ws)
	tm.e.exec(t, `INSERT INTO space_members (space_id, user_id, role) VALUES (900, ?, 'editor')`, tm.memberID)
	active := false
	u, err := tm.e.svc.UpdateProvisionedUser(context.Background(), tm.ws, tm.memberID, ProvisionChange{Active: &active})
	if err != nil || u.Active {
		t.Fatalf("%+v %v", u, err)
	}
	if tm.source(tm.memberID) != "" || tm.e.count(`SELECT count(*) FROM space_members WHERE user_id = ?`, tm.memberID) != 0 ||
		tm.e.count(`SELECT count(*) FROM access_tokens WHERE user_id = ?`, tm.memberID) != 0 {
		t.Fatal("access stayed")
	}
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL AND disabled_by IS NULL AND disabled_by_directory = ?`, tm.memberID, tm.ws) != 1 ||
		tm.e.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, tm.memberID) != 0 {
		t.Fatal("the account wasn't disabled with its sessions ended")
	}
	expect(t, tm.member.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	expect(t, tm.phone.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	if code := tm.e.withToken(tm.token, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", tm.ws), nil); code == http.StatusOK {
		t.Fatal("the access token still works")
	}
	removed := tm.e.one(audit.SCIMUserRemoved)
	if removed.ActorKind != audit.ActorProvisioning || removed.Details["account_disabled"] != true ||
		removed.Details["logins_ended"] != float64(2) || removed.Details["manual_spaces_removed"] != float64(1) {
		t.Fatalf("%+v", removed)
	}
	for _, action := range []string{audit.AccessTokenRevoked, audit.SpaceMemberRemoved} {
		if rows := tm.e.events(action); len(rows) != 1 || rows[0].ActorKind != audit.ActorProvisioning {
			t.Errorf("%s: %+v", action, rows)
		}
	}
	if err := tm.e.svc.RemoveProvisionedUser(context.Background(), tm.ws, tm.memberID); err != nil {
		t.Fatal(err)
	}
	if _, err := tm.e.svc.ProvisionedUser(context.Background(), tm.ws, tm.memberID); !errors.Is(err, ErrProvisionedNotFound) ||
		tm.e.count(`SELECT count(*) FROM users WHERE id = ?`, tm.memberID) != 1 {
		t.Fatalf("a delete kept the resource or removed the account: %v", err)
	}

	again, created, err := tm.e.svc.ProvisionUser(context.Background(), tm.ws, ProvisionInput{Issuer: testIssuer, ExternalID: "sub-member", Email: "member@example.com", Active: true})
	if err != nil || !created || again.ID != tm.memberID || !again.Active || tm.source(tm.memberID) != "scim" {
		t.Fatalf("added back: %+v %v %v", again, created, err)
	}
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NULL`, tm.memberID) != 1 {
		t.Fatal("the account stayed disabled")
	}
	expect(t, tm.member.do(http.MethodGet, "/api/me", nil), http.StatusUnauthorized)
	if tm.e.count(`SELECT count(*) FROM space_members WHERE user_id = ?`, tm.memberID) != 0 {
		t.Fatal("a shared space grant came back")
	}
}

func TestDeactivatingKeepsTheAccountActiveInAnotherWorkspaceAndNeverEditsItsProfile(t *testing.T) {
	tm := newTeam(t, Options{})
	tm.handOver(tm.memberID, "sub-member")
	other := tm.e.addWorkspace(tm.ownerID, "Other")
	tm.e.addMembership(t, other, tm.memberID, RoleMember)
	name, email := "Renamed", "renamed@example.test"
	if _, err := tm.e.svc.UpdateProvisionedUser(context.Background(), tm.ws, tm.memberID, ProvisionChange{Name: &name, Email: &email}); err != nil {
		t.Fatal(err)
	}
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND email = 'member@example.com' AND name = 'Member'`, tm.memberID) != 1 || tm.provisioningEvents(audit.SCIMUserUpdated) != 0 {
		t.Fatal("a workspace changed the profile of a person who belongs to another")
	}
	active := false
	if _, err := tm.e.svc.UpdateProvisionedUser(context.Background(), tm.ws, tm.memberID, ProvisionChange{Active: &active}); err != nil {
		t.Fatal(err)
	}
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NULL`, tm.memberID) != 1 {
		t.Fatal("the account was disabled with another workspace left")
	}
	expect(t, tm.member.do(http.MethodGet, "/api/me", nil), http.StatusOK)
	if tm.e.one(audit.SCIMUserRemoved).Details["account_disabled"] != false {
		t.Fatal("the event says the account was disabled")
	}
	if _, err := tm.e.svc.ProvisionedUser(context.Background(), other, tm.memberID); !errors.Is(err, ErrProvisionedNotFound) {
		t.Fatalf("another workspace sees the person: %v", err)
	}
}

func TestTheLastAdminIsNeverRemovedByTheDirectory(t *testing.T) {
	tm := newTeam(t, Options{})
	tm.handOver(tm.ownerID, "sub-owner")
	active := false
	ctx := context.Background()
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, tm.ownerID, ProvisionChange{Active: &active}); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("deactivate: %v", err)
	}
	if err := tm.e.svc.RemoveProvisionedUser(ctx, tm.ws, tm.ownerID); !errors.Is(err, ErrLastAdmin) {
		t.Fatalf("remove: %v", err)
	}
	if tm.source(tm.ownerID) != "scim" || tm.e.count(`SELECT count(*) FROM scim_users WHERE user_id = ?`, tm.ownerID) != 1 ||
		tm.provisioningEvents(audit.SCIMUserRemoved) != 0 || tm.provisioningEvents(audit.SCIMSyncRefused) != 2 {
		t.Fatal("a refused change was kept or not recorded")
	}
	tm.e.exec(t, `UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, tm.ws, tm.memberID)
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, tm.ownerID, ProvisionChange{Active: &active}); err != nil {
		t.Fatalf("with another admin: %v", err)
	}
}

func TestOnlyAnAdminHandsAMemberOver(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.memberID, tm.memberID, testIssuer, "sub"); !errors.Is(err, ErrNotAdmin) {
		t.Fatalf("a member: %v", err)
	}
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, 9999, testIssuer, "sub"); !errors.Is(err, ErrProvisionedNotFound) {
		t.Fatalf("a stranger: %v", err)
	}
	if tm.e.count(`SELECT count(*) FROM scim_users`) != 0 || tm.e.count(`SELECT count(*) FROM audit_events WHERE action = 'scim_user_adopted'`) != 0 {
		t.Fatal("a refused hand-over changed something")
	}
	tm.handOver(tm.memberID, "sub-member")
	tm.handOver(tm.memberID, "sub-member")
	if rows := tm.e.events(audit.SCIMUserAdopted); len(rows) != 1 || rows[0].ActorKind != audit.ActorUser || rows[0].ActorID == nil || *rows[0].ActorID != tm.ownerID {
		t.Fatalf("%+v", rows)
	}
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, tm.ownerID, testIssuer, "sub-member"); !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("an identity of someone else: %v", err)
	}
}

func (tm *team) elsewhere(admins ...int64) int64 {
	tm.e.t.Helper()
	other := tm.e.addWorkspace(admins[0], "Other")
	for _, a := range admins[1:] {
		tm.e.addMembership(tm.e.t, other, a, RoleAdmin)
	}
	return other
}

func TestAnAdminHandsOverOnlyAMemberWhoseEveryWorkspaceTheyAdminister(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	other := tm.elsewhere(tm.memberID)
	tm.e.addMembership(t, other, tm.ownerID, RoleMember)
	tm.e.exec(t, `DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, other, tm.ownerID)
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, tm.memberID, testIssuer, "attacker-sub"); !errors.Is(err, ErrAdoptElsewhere) {
		t.Fatalf("a member of a workspace the admin doesn't administer: %v", err)
	}
	if tm.e.count(`SELECT count(*) FROM user_identities WHERE user_id = ?`, tm.memberID) != 0 ||
		tm.e.count(`SELECT count(*) FROM scim_users`) != 0 || tm.source(tm.memberID) != "manual" ||
		tm.e.count(`SELECT count(*) FROM audit_events WHERE action = 'scim_user_adopted'`) != 0 {
		t.Fatal("a refused hand-over bound an identity or changed the membership")
	}
	tm.e.addMembership(t, other, tm.ownerID, RoleAdmin)
	tm.handOver(tm.memberID, "sub-member")
	if tm.source(tm.memberID) != "scim" || tm.e.count(`SELECT count(*) FROM user_identities WHERE user_id = ?`, tm.memberID) != 1 {
		t.Fatal("an admin of both workspaces couldn't hand the member over")
	}
}

func TestHandingOverRefusesAnAccountWithAnotherIdentity(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	tm.e.exec(t, `INSERT INTO user_identities (issuer, subject, user_id) VALUES ('https://other.example.test', 'theirs', ?)`, tm.memberID)
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, tm.memberID, testIssuer, "sub-member"); !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("an identity of another issuer: %v", err)
	}
	tm.e.exec(t, `DELETE FROM user_identities`)
	tm.e.exec(t, `INSERT INTO user_identities (issuer, subject, user_id) VALUES (?, 'theirs', ?)`, testIssuer, tm.memberID)
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, tm.memberID, testIssuer, "sub-member"); !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("another subject of the same issuer: %v", err)
	}
	if tm.e.count(`SELECT count(*) FROM scim_users`) != 0 || tm.source(tm.memberID) != "manual" {
		t.Fatal("a refused hand-over changed something")
	}
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, tm.memberID, testIssuer, "theirs"); err != nil {
		t.Fatalf("the identity the account already has: %v", err)
	}
}

func TestHandingOverAgainWithAnotherSubjectIsRefusedNotIgnored(t *testing.T) {
	tm := newTeam(t, Options{})
	tm.handOver(tm.memberID, "sub-member")
	ctx := audit.WithActor(context.Background(), tm.ownerID)
	if err := tm.e.svc.AdoptMember(ctx, tm.ws, tm.ownerID, tm.memberID, testIssuer, "another-sub"); !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("a second hand-over with another subject: %v", err)
	}
	if tm.e.count(`SELECT count(*) FROM scim_users WHERE external_id = 'sub-member'`) != 1 || tm.e.count(`SELECT count(*) FROM audit_events WHERE action = 'scim_user_adopted'`) != 1 {
		t.Fatal("a refused second hand-over changed something")
	}
}

func TestAnIdentityIsProvisionedAgainOnlyThroughItsOwnDirectoryRow(t *testing.T) {
	tm := newTeam(t, Options{})
	u, _ := tm.provision("sub-a", "a@example.test", true)
	tm.e.exec(t, `INSERT INTO user_identities (issuer, subject, user_id) VALUES (?, 'sub-b', ?)`, testIssuer, u.ID)
	_, _, err := tm.e.svc.ProvisionUser(context.Background(), tm.ws, ProvisionInput{
		Issuer: testIssuer, ExternalID: "sub-b", Email: "a@example.test", Name: "Person sub-b", Active: true})
	if !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("an identity this directory didn't record: %v", err)
	}
}

func TestADirectoryNeverTakesOverAPersonAnotherWorkspaceHolds(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	other := tm.elsewhere(tm.ownerID)
	input := func(workspace int64) ProvisionInput {
		return ProvisionInput{Issuer: testIssuer, ExternalID: "sub-v", Email: "v@example.test", Name: "V Person", Active: true}
	}
	v, created, err := tm.e.svc.ProvisionUser(ctx, other, input(other))
	if err != nil || !created {
		t.Fatalf("the other workspace's own person: %v %v", created, err)
	}
	check := func(label string, wantDisabled bool) {
		t.Helper()
		got, created, err := tm.e.svc.ProvisionUser(ctx, tm.ws, input(tm.ws))
		if !errors.Is(err, ErrProvisionedExists) || created || got != (ProvisionedUser{}) {
			t.Fatalf("%s: %+v %v %v", label, got, created, err)
		}
		if tm.e.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, tm.ws, v.ID) != 0 ||
			tm.e.count(`SELECT count(*) FROM scim_users WHERE workspace_id = ?`, tm.ws) != 0 ||
			tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND (disabled_at IS NOT NULL) = ?`, v.ID, wantDisabled) != 1 {
			t.Fatalf("%s: a refused provisioning changed something", label)
		}
		if _, err := tm.e.svc.ProvisionedUser(ctx, tm.ws, v.ID); !errors.Is(err, ErrProvisionedNotFound) {
			t.Fatalf("%s: the workspace reads the person: %v", label, err)
		}
	}
	check("a member of the other workspace", false)
	if err := tm.e.svc.RemoveProvisionedUser(ctx, other, v.ID); err != nil {
		t.Fatal(err)
	}
	check("an account the other directory disabled", true)
	if tm.e.count(`SELECT count(*) FROM audit_events WHERE workspace_id = ? AND action = ?`, tm.ws, audit.SCIMUserCreated) != 0 {
		t.Fatal("a refused provisioning recorded a creation in this workspace")
	}
	again, created, err := tm.e.svc.ProvisionUser(ctx, other, input(other))
	if err != nil || !created || again.ID != v.ID || !again.Active {
		t.Fatalf("the other directory adds its own person back: %+v %v %v", again, created, err)
	}
}

func TestTheDirectoryEnablesOnlyAnAccountItDisabled(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	admin, _ := tm.e.join(tm.e.invite(tm.owner, tm.ws, "second-admin@example.com", RoleAdmin), "Second")
	adminID := tm.e.userID(admin)
	tm.handOver(tm.memberID, "sub-member")
	expect(t, admin.do(http.MethodPost, tm.e.disablePath(tm.ws, tm.memberID, "disable"), nil), http.StatusNoContent)
	tm.e.exec(t, `DELETE FROM sessions WHERE user_id = ?`, adminID)
	tm.e.exec(t, `DELETE FROM spaces WHERE owner_id = ?`, adminID)
	tm.e.exec(t, `DELETE FROM memberships WHERE user_id = ?`, adminID)
	tm.e.exec(t, `DELETE FROM users WHERE id = ?`, adminID)
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL AND disabled_by IS NULL AND disabled_by_directory IS NULL`, tm.memberID) != 1 {
		t.Fatal("the account isn't an admin's disable whose admin is gone")
	}
	active := true
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, tm.memberID, ProvisionChange{Active: &active}); err != nil {
		t.Fatal(err)
	}
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL`, tm.memberID) != 1 {
		t.Fatal("the directory enabled an account an admin disabled")
	}
	if _, err := tm.e.svc.ProvisionedUser(ctx, tm.ws, tm.memberID); err != nil {
		t.Fatal(err)
	}
	if tm.provisioningEvents(audit.SCIMUserEnabled) != 0 {
		t.Fatal("an enable was recorded")
	}
}

func TestAnotherWorkspacesDirectoryNeverEnablesAnAccountThisOneDisabled(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	tm.handOver(tm.memberID, "sub-member")
	active := false
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, tm.memberID, ProvisionChange{Active: &active}); err != nil {
		t.Fatal(err)
	}
	other := tm.elsewhere(tm.ownerID)
	tm.e.exec(t, `INSERT INTO scim_users (workspace_id, user_id, issuer, external_id) VALUES (?, ?, ?, 'sub-member')`, other, tm.memberID, testIssuer)
	tm.e.addMembership(t, other, tm.memberID, RoleMember)
	tm.e.exec(t, `UPDATE memberships SET source = 'scim' WHERE workspace_id = ? AND user_id = ?`, other, tm.memberID)
	active = true
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, other, tm.memberID, ProvisionChange{Active: &active}); err != nil {
		t.Fatal(err)
	}
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL AND disabled_by_directory = ?`, tm.memberID, tm.ws) != 1 {
		t.Fatal("another workspace's directory enabled the account")
	}
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, tm.memberID, ProvisionChange{Active: &active}); err != nil {
		t.Fatal(err)
	}
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NULL AND disabled_by_directory IS NULL`, tm.memberID) != 1 {
		t.Fatal("the workspace that disabled the account couldn't enable it")
	}
}

func TestProvisioningRefusesAnEmailWithAPendingInviteElsewhere(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	other := tm.elsewhere(tm.ownerID)
	invite := func(token, email, expires string, accepted any) {
		tm.e.exec(t, `INSERT INTO invites (workspace_id, token_hash, email, role, expires_at, accepted_at) VALUES (?, ?, ?, 'member', ?, ?)`,
			other, token, email, expires, accepted)
	}
	invite("t1", "squat@example.test", "2999-01-01T00:00:00.000Z", nil)
	invite("t2", "expired@example.test", "2000-01-01T00:00:00.000Z", nil)
	invite("t3", "accepted@example.test", "2999-01-01T00:00:00.000Z", "2026-01-01T00:00:00.000Z")
	_, _, err := tm.e.svc.ProvisionUser(ctx, tm.ws, ProvisionInput{Issuer: testIssuer, ExternalID: "sub-squat", Email: "Squat@Example.test", Active: true})
	if !errors.Is(err, ErrProvisionedExists) || tm.e.count(`SELECT count(*) FROM users WHERE email = 'squat@example.test'`) != 0 {
		t.Fatalf("an email invited elsewhere: %v", err)
	}
	for i, email := range []string{"expired@example.test", "accepted@example.test"} {
		if _, _, err := tm.e.svc.ProvisionUser(ctx, tm.ws, ProvisionInput{Issuer: testIssuer, ExternalID: fmt.Sprintf("sub-free-%d", i), Email: email, Active: true}); err != nil {
			t.Errorf("%s: %v", email, err)
		}
	}
	tm.handOver(tm.memberID, "sub-member")
	invite("t4", "moved@example.test", "2999-01-01T00:00:00.000Z", nil)
	moved := "moved@example.test"
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, tm.memberID, ProvisionChange{Email: &moved}); !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("a change to an email invited elsewhere: %v", err)
	}
}

func TestAPersonTheDirectoryDeactivatedComesBackAsEnabledNotCreated(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	tm.handOver(tm.memberID, "sub-member")
	active := false
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, tm.memberID, ProvisionChange{Active: &active}); err != nil {
		t.Fatal(err)
	}
	in := ProvisionInput{Issuer: testIssuer, ExternalID: "sub-member", Email: "member@example.com", Active: true}
	back, created, err := tm.e.svc.ProvisionUser(ctx, tm.ws, in)
	if err != nil || created || !back.Active || back.ID != tm.memberID {
		t.Fatalf("%+v %v %v", back, created, err)
	}
	if tm.provisioningEvents(audit.SCIMUserEnabled) != 1 || tm.provisioningEvents(audit.SCIMUserCreated) != 0 {
		t.Fatal("the return of a deactivated person was audited as a creation")
	}
}

func TestEachFeedSeesAndChangesOnlyTheRowsOfItsOwnSource(t *testing.T) {
	tm := newTeam(t, Options{})
	ctx := context.Background()
	scim, _ := tm.provision("sub-scim", "scim-feed@example.test", true)
	pulled := tm.e.svc.ProvisionedFeed(ProvisionedByDirectory)
	other, created, err := pulled.ProvisionUser(ctx, tm.ws, ProvisionInput{Issuer: testIssuer, ExternalID: "sub-pull", Email: "pulled-feed@example.test", Name: "Pulled", Active: true})
	if err != nil || !created {
		t.Fatalf("%v %v", created, err)
	}

	page, err := pulled.ProvisionedUsers(ctx, tm.ws, "", 0, 50)
	if err != nil || page.Total != 1 || page.Users[0].ID != other.ID {
		t.Fatalf("the pull's listing: %+v %v", page, err)
	}
	page, err = tm.e.svc.ProvisionedUsers(ctx, tm.ws, "", 0, 50)
	if err != nil || page.Total != 1 || page.Users[0].ID != scim.ID {
		t.Fatalf("SCIM's listing: %+v %v", page, err)
	}
	inactive := false
	if _, err := pulled.UpdateProvisionedUser(ctx, tm.ws, scim.ID, ProvisionChange{Active: &inactive}); !errors.Is(err, ErrProvisionedNotFound) {
		t.Fatalf("the pull changed a SCIM person: %v", err)
	}
	if err := pulled.RemoveProvisionedUser(ctx, tm.ws, scim.ID); !errors.Is(err, ErrProvisionedNotFound) {
		t.Fatalf("the pull removed a SCIM person: %v", err)
	}
	if _, err := tm.e.svc.UpdateProvisionedUser(ctx, tm.ws, other.ID, ProvisionChange{Active: &inactive}); !errors.Is(err, ErrProvisionedNotFound) {
		t.Fatalf("SCIM changed a pulled person: %v", err)
	}
	if err := tm.e.svc.RemoveProvisionedUser(ctx, tm.ws, other.ID); !errors.Is(err, ErrProvisionedNotFound) {
		t.Fatalf("SCIM removed a pulled person: %v", err)
	}
	if _, _, err := pulled.ProvisionUser(ctx, tm.ws, ProvisionInput{Issuer: testIssuer, ExternalID: "sub-scim", Email: "scim-feed@example.test", Active: true}); !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("the pull took over a SCIM identity: %v", err)
	}
	if _, _, err := tm.e.svc.ProvisionUser(ctx, tm.ws, ProvisionInput{Issuer: testIssuer, ExternalID: "sub-pull", Email: "pulled-feed@example.test", Active: true}); !errors.Is(err, ErrProvisionedExists) {
		t.Fatalf("SCIM took over a pulled identity: %v", err)
	}
	if tm.e.count(`SELECT count(*) FROM user_identities WHERE issuer = ? AND subject IN ('sub-scim', 'sub-pull')`, testIssuer) != 2 {
		t.Fatal("the identities the sign-in links by changed")
	}
}
