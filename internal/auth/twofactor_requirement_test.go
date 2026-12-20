package auth

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

func requirementPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/two-factor-requirement", ws)
}

func membersPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/members", ws) }

func (e *env) requireTwoFactor(admin *client, ws int64, on bool) {
	e.t.Helper()
	expect(e.t, admin.do(http.MethodPut, requirementPath(ws), map[string]bool{"required": on}), http.StatusOK)
}

func (e *env) wantGated(c *client, ws int64) {
	e.t.Helper()
	rec := c.do(http.MethodGet, membersPath(ws), nil)
	expect(e.t, rec, http.StatusForbidden)
	if got := errCode(e.t, rec); got != "two_factor_enrolment_required" {
		e.t.Fatalf("code = %q", got)
	}
}

func (e *env) flags(c *client, ws int64) Membership {
	e.t.Helper()
	rec := c.do(http.MethodGet, "/api/me", nil)
	expect(e.t, rec, http.StatusOK)
	for _, m := range decode[Me](e.t, rec).Workspaces {
		if m.WorkspaceID == ws {
			return m
		}
	}
	e.t.Fatalf("no workspace %d in %s", ws, rec.Body.String())
	return Membership{}
}

func TestRequirementGatesAnUnenrolledPasswordMemberUntilTheyEnrol(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	e.turnOn(owner, ownerPassword)

	expect(t, member.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)
	if m := e.flags(member, ws); m.RequireTwoFactor || m.EnrolmentRequired {
		t.Fatalf("flags with the switch off = %+v", m)
	}

	e.requireTwoFactor(owner, ws, true)
	e.wantGated(member, ws)
	expect(t, owner.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)
	if m := e.flags(member, ws); !m.RequireTwoFactor || !m.EnrolmentRequired {
		t.Fatalf("a gated member's flags = %+v", m)
	}
	if m := e.flags(owner, ws); !m.RequireTwoFactor || m.EnrolmentRequired {
		t.Fatalf("an enrolled admin's flags = %+v", m)
	}

	e.turnOn(member, otherPassword)
	expect(t, member.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)
	if m := e.flags(member, ws); m.EnrolmentRequired {
		t.Fatalf("flags after enrolling = %+v", m)
	}
}

func TestAGatedMemberCanEnrolAndSignOutButNotReachTheWorkspace(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	e.turnOn(owner, ownerPassword)
	e.requireTwoFactor(owner, ws, true)

	for _, path := range []string{membersPath(ws), fmt.Sprintf("/api/workspaces/%d/tokens", ws), fmt.Sprintf("/api/workspaces/%d/invites", ws)} {
		rec := member.do(http.MethodGet, path, nil)
		expect(t, rec, http.StatusForbidden)
		if got := errCode(t, rec); got != "two_factor_enrolment_required" {
			t.Fatalf("%s: code = %q", path, got)
		}
	}
	expect(t, member.do(http.MethodGet, "/api/me/two-factor", nil), http.StatusOK)
	expect(t, member.do(http.MethodPost, "/api/logout", nil), http.StatusNoContent)
}

func TestARequirementInOneWorkspaceLeavesAnotherOfTheSamePersonAlone(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, memberMe := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	other := e.addWorkspace(e.userID(owner), "Other")
	e.addMembership(t, other, memberMe.User.ID, RoleMember)
	e.turnOn(owner, ownerPassword)
	e.requireTwoFactor(owner, ws, true)

	e.wantGated(member, ws)
	expect(t, member.do(http.MethodGet, membersPath(other), nil), http.StatusOK)
	if m := e.flags(member, other); m.RequireTwoFactor || m.EnrolmentRequired {
		t.Fatalf("the other workspace's flags = %+v", m)
	}
}

func TestARequirementDoesNotAffectASingleSignOnSessionButDoesThePasswordOne(t *testing.T) {
	s := newSSOEnv(t)
	owner, ws := s.setup()
	if _, err := s.db.Exec(`UPDATE workspaces SET require_two_factor = 1 WHERE id = ?`, ws); err != nil {
		t.Fatal(err)
	}

	viaPassword := s.client()
	expect(t, viaPassword.login("owner@example.com", ownerPassword), http.StatusOK)
	s.wantGated(viaPassword, ws)
	s.wantGated(owner, ws)

	b := s.browser()
	rec := s.signIn(b, "", verified("owner@example.com"))
	s.wantLogin(b, rec, "/", "owner@example.com")
	expect(t, b.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)
}

func TestARequirementRefusesAnAccessTokenOfAGatedMemberUntilTheyEnrol(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	token := e.accessToken(member, ws)
	ownerToken := e.accessToken(owner, ws)
	e.turnOn(owner, ownerPassword)

	if got := e.withToken(token, http.MethodGet, membersPath(ws), nil); got != http.StatusOK {
		t.Fatalf("token with the switch off = %d", got)
	}
	e.requireTwoFactor(owner, ws, true)
	if got := e.withToken(token, http.MethodGet, membersPath(ws), nil); got != http.StatusForbidden {
		t.Fatalf("gated member's token = %d", got)
	}
	if got := e.withToken(ownerToken, http.MethodGet, membersPath(ws), nil); got != http.StatusOK {
		t.Fatalf("enrolled admin's token = %d", got)
	}
	gated, err := e.svc.TokenGated(t.Context(), ws, e.userID(member))
	if err != nil || !gated {
		t.Fatalf("TokenGated = %v, %v", gated, err)
	}
	e.turnOn(member, otherPassword)
	if got := e.withToken(token, http.MethodGet, membersPath(ws), nil); got != http.StatusOK {
		t.Fatalf("token after enrolling = %d", got)
	}
}

func TestAnAdminClearOfASecondFactorGatesTheMemberAgain(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, memberMe := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	e.turnOn(owner, ownerPassword)
	e.requireTwoFactor(owner, ws, true)
	e.turnOn(member, otherPassword)
	expect(t, member.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)

	expect(t, owner.do(http.MethodDelete, fmt.Sprintf("/api/workspaces/%d/members/%d/two-factor", ws, memberMe.User.ID), nil), http.StatusNoContent)
	wantEvent(t, e.one(audit.TwoFactorCleared), ws, e.userID(owner), audit.TargetUser, memberMe.User.ID)

	again := e.client()
	expect(t, again.login("member@example.com", otherPassword), http.StatusOK)
	e.wantGated(again, ws)
}

func TestOnlyAnAdminsBrowserSessionChangesTheRequirement(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	token := e.accessToken(owner, ws)
	e.turnOn(owner, ownerPassword)

	rec := member.do(http.MethodPut, requirementPath(ws), map[string]bool{"required": true})
	expect(t, rec, http.StatusForbidden)
	if got := errCode(t, rec); got != "admin_only" {
		t.Fatalf("member's code = %q", got)
	}
	r := owner.req(http.MethodPut, requirementPath(ws), map[string]bool{"required": true})
	r.Header.Set("Authorization", "Bearer "+token)
	rec = e.client().send(r)
	expect(t, rec, http.StatusForbidden)
	if got := errCode(t, rec); got != "token_refused" {
		t.Fatalf("token's code = %q", got)
	}
	expect(t, e.client().do(http.MethodPut, requirementPath(ws), map[string]bool{"required": true}), http.StatusUnauthorized)
	expect(t, owner.do(http.MethodPut, requirementPath(ws), map[string]any{}), http.StatusBadRequest)

	adminElsewhere, _ := newEnvWithSecondWorkspaceAdmin(e, "elsewhere@example.com")
	expect(t, adminElsewhere.do(http.MethodPut, requirementPath(ws), map[string]bool{"required": true}), http.StatusNotFound)

	if n := e.count(`SELECT count(*) FROM workspaces WHERE require_two_factor = 1`); n != 0 {
		t.Fatalf("%d workspaces require two-factor after refused requests", n)
	}
	if n := len(e.events(audit.TwoFactorRequirementChanged)); n != 0 {
		t.Fatalf("two_factor_requirement_changed = %d events after refusals", n)
	}
}

func TestAnAdminCannotLockThemselvesOutByTurningTheRequirementOn(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()

	rec := owner.do(http.MethodPut, requirementPath(ws), map[string]bool{"required": true})
	expect(t, rec, http.StatusConflict)
	if got := errCode(t, rec); got != "two_factor_requirement_self" {
		t.Fatalf("code = %q", got)
	}
	if n := e.count(`SELECT count(*) FROM workspaces WHERE require_two_factor = 1`); n != 0 {
		t.Fatal("a refused request turned the requirement on")
	}
	if n := len(e.events(audit.TwoFactorRequirementChanged)); n != 0 {
		t.Fatalf("two_factor_requirement_changed = %d events after a refusal", n)
	}

	e.turnOn(owner, ownerPassword)
	e.requireTwoFactor(owner, ws, true)
}

func TestTheRequirementChangeIsAuditedOnceAndOnlyWhenItChanges(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	ownerID := e.userID(owner)
	e.turnOn(owner, ownerPassword)

	e.requireTwoFactor(owner, ws, false)
	if n := len(e.events(audit.TwoFactorRequirementChanged)); n != 0 {
		t.Fatalf("a request that changed nothing recorded %d events", n)
	}
	e.requireTwoFactor(owner, ws, true)
	row := e.one(audit.TwoFactorRequirementChanged)
	wantEvent(t, row, ws, ownerID, audit.TargetWorkspace, ws)
	if row.Details["required"] != true || len(row.Details) != 1 {
		t.Fatalf("details = %v", row.Details)
	}
	e.requireTwoFactor(owner, ws, true)
	if n := len(e.events(audit.TwoFactorRequirementChanged)); n != 1 {
		t.Fatalf("a repeated request recorded %d events", n)
	}
	e.requireTwoFactor(owner, ws, false)
	rows := e.events(audit.TwoFactorRequirementChanged)
	if len(rows) != 2 || rows[1].Details["required"] != false {
		t.Fatalf("events = %+v", rows)
	}
}

func TestTurningTheRequirementOffFreesTheGatedMember(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	e.turnOn(owner, ownerPassword)
	e.requireTwoFactor(owner, ws, true)
	e.wantGated(member, ws)

	e.requireTwoFactor(owner, ws, false)
	expect(t, member.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)
}

func TestNothingIsGatedWhilePasswordLoginsAreOff(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	e.turnOn(owner, ownerPassword)
	e.requireTwoFactor(owner, ws, true)
	e.wantGated(member, ws)

	e.svc.opts.DisablePasswordLogin = true
	expect(t, member.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)
}

func TestAnAccountWithNoPasswordIsNeverGated(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, memberMe := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	e.turnOn(owner, ownerPassword)
	e.requireTwoFactor(owner, ws, true)
	e.wantGated(member, ws)

	if _, err := e.db.Exec(`UPDATE users SET password_hash = '' WHERE id = ?`, memberMe.User.ID); err != nil {
		t.Fatal(err)
	}
	expect(t, member.do(http.MethodGet, membersPath(ws), nil), http.StatusOK)
}
