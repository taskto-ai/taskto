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
	if tm.e.count(`SELECT count(*) FROM users WHERE id = ? AND disabled_at IS NOT NULL AND disabled_by IS NULL`, tm.memberID) != 1 ||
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
	if tm.e.count(`SELECT count(*) FROM scim_users WHERE user_id = ?`, tm.memberID) != 0 || tm.e.count(`SELECT count(*) FROM users WHERE id = ?`, tm.memberID) != 1 {
		t.Fatal("a delete kept the resource or removed the account")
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
