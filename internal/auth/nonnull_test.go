package auth

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/apitypes/nonnull"
)

func TestMeWorkspacesAreNeverNil(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	got := decode[Me](t, owner.do(http.MethodGet, "/api/me", nil))
	nonnull.Require(t, got)
	if len(got.Workspaces) != 1 {
		t.Fatalf("workspaces: %+v", got.Workspaces)
	}

	if _, err := e.db.Exec(`DELETE FROM memberships WHERE workspace_id = ?`, ws); err != nil {
		t.Fatal(err)
	}
	got = decode[Me](t, owner.do(http.MethodGet, "/api/me", nil))
	if len(got.Workspaces) != 0 {
		t.Fatalf("workspaces: %+v", got.Workspaces)
	}
	nonnull.Require(t, got)

	rec := e.client().do(http.MethodPost, "/api/login", map[string]string{"email": "owner@example.com", "password": ownerPassword})
	expect(t, rec, http.StatusOK)
	nonnull.Require(t, decode[Me](t, rec))
}

func TestOrganizationListsAreNeverNil(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	path := fmt.Sprintf("/api/workspaces/%d/organization", ws)
	empty := decode[OrganizationState](t, owner.do(http.MethodGet, path, nil))
	if empty.Organization != nil {
		t.Fatalf("organization = %+v", empty.Organization)
	}
	nonnull.Require(t, empty)

	expect(t, owner.do(http.MethodPost, path, map[string]string{"name": "Acme"}), http.StatusCreated)
	made := decode[OrganizationState](t, owner.do(http.MethodGet, path, nil))
	if made.Organization == nil || len(made.Workspaces) != 1 || len(made.Admins) != 0 {
		t.Fatalf("state = %+v", made)
	}
	nonnull.Require(t, made)
}
