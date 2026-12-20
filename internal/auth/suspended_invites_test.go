package auth

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/apierr"
)

func (e *env) suspend(workspace int64) {
	e.t.Helper()
	if _, err := e.db.Exec(`INSERT INTO workspace_deletions (workspace_id, workspace_created_at, requested_at, purge_after)
		SELECT id, created_at, '2030-01-01T00:00:00.000Z', '2030-01-31T00:00:00.000Z' FROM workspaces WHERE id = ?`, workspace); err != nil {
		e.t.Fatal(err)
	}
}

func (e *env) cancelSuspension(workspace int64) {
	e.t.Helper()
	if _, err := e.db.Exec(`UPDATE workspace_deletions SET state = 'cancelled', cancelled_at = '2030-01-02T00:00:00.000Z' WHERE workspace_id = ?`, workspace); err != nil {
		e.t.Fatal(err)
	}
}

func TestAnInviteIntoASuspendedWorkspaceIsNotAcceptedAndWaitsForTheCancel(t *testing.T) {
	e := newEnv(t, Options{})
	owner, _ := e.setup()
	ownerID := int64(e.count(`SELECT id FROM users`))
	suspended := e.addWorkspace(ownerID, "Side project")
	newToken := e.invite(owner, suspended, "new@example.com", RoleMember)
	existing, _ := e.join(e.invite(owner, 1, "existing@example.com", RoleMember), "Existing")
	existingToken := e.invite(owner, suspended, "existing@example.com", RoleMember)
	e.suspend(suspended)

	anon := e.client()
	rec := anon.do(http.MethodPost, "/api/invites/accept", map[string]string{"token": newToken, "name": "New", "password": otherPassword})
	expect(t, rec, http.StatusForbidden)
	if got := decode[struct {
		Code string `json:"code"`
	}](t, rec).Code; got != string(apierr.CodeWorkspaceSuspended) {
		t.Fatalf("code = %q", got)
	}
	expect(t, existing.do(http.MethodPost, "/api/invites/accept", map[string]string{"token": existingToken}), http.StatusForbidden)
	if n := e.count(`SELECT count(*) FROM users WHERE email = 'new@example.com'`); n != 0 {
		t.Fatalf("%d accounts made by a refused acceptance", n)
	}
	if n := e.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id <> ?`, suspended, ownerID); n != 0 {
		t.Fatalf("%d members added to a suspended workspace", n)
	}
	if n := e.count(`SELECT count(*) FROM invites WHERE workspace_id = ? AND accepted_at IS NULL`, suspended); n != 2 {
		t.Fatalf("%d invites still pending, want 2", n)
	}

	e.cancelSuspension(suspended)
	expect(t, e.client().do(http.MethodPost, "/api/invites/accept", map[string]string{"token": newToken, "name": "New", "password": otherPassword}), http.StatusCreated)
	expect(t, existing.do(http.MethodPost, "/api/invites/accept", map[string]string{"token": existingToken}), http.StatusOK)
}

func TestSSOSkipsTheInvitesOfASuspendedWorkspace(t *testing.T) {
	s := newSSOEnv(t)
	owner, ws1 := s.setup()
	ownerID := int64(s.count(`SELECT id FROM users`))
	ws2 := s.addWorkspace(ownerID, "Second")
	s.invite(owner, ws1, "new@example.com", RoleMember)
	if _, err := s.db.Exec(`INSERT INTO invites (workspace_id, token_hash, email, role, created_by, expires_at)
		VALUES (?, 'h2', 'new@example.com', 'admin', ?, ?)`, ws2, ownerID, stamp(s.svc.now().Add(time.Hour))); err != nil {
		t.Fatal(err)
	}
	s.suspend(ws2)

	b := s.browser()
	rec := s.signIn(b, "/invite#tok", map[string]any{"email": "new@example.com", "email_verified": true, "name": "Nia"})
	s.wantLogin(b, rec, fmt.Sprintf("/w/%d/conversations", ws1), "new@example.com")
	if n := s.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id <> ?`, ws2, ownerID); n != 0 {
		t.Fatalf("%d members added to a suspended workspace", n)
	}
	if n := s.count(`SELECT count(*) FROM invites WHERE workspace_id = ? AND accepted_at IS NULL`, ws2); n != 1 {
		t.Fatalf("%d invites of the suspended workspace pending, want 1", n)
	}
}

func TestSSOWithOnlyAnInviteToASuspendedWorkspaceMakesNoAccount(t *testing.T) {
	s := newSSOEnv(t)
	owner, _ := s.setup()
	ownerID := int64(s.count(`SELECT id FROM users`))
	suspended := s.addWorkspace(ownerID, "Second")
	s.invite(owner, suspended, "only@example.com", RoleMember)
	s.suspend(suspended)
	s.wantFailure(s.signIn(s.browser(), "", verified("only@example.com")), apierr.CodeSSONoAccount)
	if n := s.count(`SELECT count(*) FROM users`); n != 1 {
		t.Fatalf("users = %d, want only the owner", n)
	}
}
