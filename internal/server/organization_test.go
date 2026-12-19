package server

import (
	"fmt"
	"net/http"
	"reflect"
	"strings"
	"testing"
)

func organizationPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/organization%s", ws, tail)
}

func (s *stack) mustCreateOrganization(name string) {
	s.t.Helper()
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, ""), map[string]any{"name": name}); code != http.StatusCreated {
		s.t.Fatalf("create organization = %d %v", code, body)
	}
}

func (s *stack) organization() map[string]any {
	s.t.Helper()
	code, body := s.browser(s.alice.cookie, http.MethodGet, organizationPath(s.one, ""), nil)
	if code != http.StatusOK {
		s.t.Fatalf("organization = %d %v", code, body)
	}
	return body
}

func (s *stack) organizationAdmins() []int64 {
	var out []int64
	for _, a := range s.organization()["admins"].([]any) {
		out = append(out, id(a.(map[string]any)["user_id"]))
	}
	return out
}

func (s *stack) accessSnapshot() map[string]int64 {
	out := map[string]int64{}
	for name, q := range map[string]string{
		"memberships":   `SELECT count(*) FROM memberships`,
		"admin roles":   `SELECT count(*) FROM memberships WHERE role = 'admin'`,
		"space members": `SELECT count(*) FROM space_members`,
		"access grants": `SELECT count(*) FROM access_tokens`,
		"spaces":        `SELECT count(*) FROM spaces`,
		"invites":       `SELECT count(*) FROM invites`,
	} {
		out[name] = s.scalar(q)
	}
	return out
}

func TestOrganizationRoutesAreForTheOperatorsBrowserSessionOnly(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	s.mustCreateOrganization("Acme")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	calls := map[string]struct {
		method, tail string
		body         any
	}{
		"read":          {http.MethodGet, "", nil},
		"create":        {http.MethodPost, "", map[string]any{"name": "Other"}},
		"add":           {http.MethodPut, fmt.Sprintf("/workspaces/%d", s.two), nil},
		"remove":        {http.MethodDelete, fmt.Sprintf("/workspaces/%d", s.two), nil},
		"grant":         {http.MethodPost, "/admins", map[string]any{"email": "bob@example.com"}},
		"remove access": {http.MethodDelete, fmt.Sprintf("/admins/%d", s.bob.id), nil},
	}
	who := map[string]struct {
		call func(method, tail string, body any) (int, map[string]any)
		code int
		want string
	}{
		"a member": {func(m, tail string, b any) (int, map[string]any) {
			return s.browser(s.bob.cookie, m, organizationPath(s.one, tail), b)
		}, http.StatusForbidden, "admin_only"},
		"an admin of a workspace they made": {func(m, tail string, b any) (int, map[string]any) {
			return s.browser(s.bob.cookie, m, organizationPath(bobs, tail), b)
		}, http.StatusForbidden, "operator_only"},
		"an outsider": {func(m, tail string, b any) (int, map[string]any) {
			return s.browser(s.bob.cookie, m, organizationPath(s.two, tail), b)
		}, http.StatusNotFound, "workspace_not_found"},
		"nobody": {func(m, tail string, b any) (int, map[string]any) {
			return s.browser("", m, organizationPath(s.one, tail), b)
		}, http.StatusUnauthorized, "not_logged_in"},
		"the operator's access token": {func(m, tail string, b any) (int, map[string]any) {
			return s.api(token, m, organizationPath(s.one, tail), b)
		}, http.StatusForbidden, "token_refused"},
	}
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	snapshot := s.accessSnapshot()
	for name, w := range who {
		for call, c := range calls {
			code, body := w.call(c.method, c.tail, c.body)
			if code != w.code || body["code"] != w.want {
				t.Errorf("%s, %s: %d %v, want %d %s", name, call, code, body, w.code, w.want)
			}
			if code != http.StatusOK && body["organization"] != nil {
				t.Errorf("%s, %s: the organization reached a refused request: %v", name, call, body)
			}
		}
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events`); n != before {
		t.Errorf("refused requests recorded %d events", n-before)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Errorf("refused requests changed access: %v, was %v", after, snapshot)
	}
	if n := s.scalar(`SELECT count(*) FROM organization_workspaces`); n != 0 {
		t.Errorf("%d workspaces joined by refused requests", n)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, organizationPath(s.one, ""), nil); code != http.StatusOK || body["organization"] == nil {
		t.Errorf("the operator: %d %v", code, body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, organizationPath(s.two, ""), nil); code != http.StatusOK || body["organization"] == nil {
		t.Errorf("the operator in another workspace: %d %v", code, body)
	}
}

func TestAnOrganizationIsMadeOncePerServerAndAudited(t *testing.T) {
	s := newStack(t)
	state := s.organization()
	if state["organization"] != nil || len(state["workspaces"].([]any)) != 0 || len(state["admins"].([]any)) != 0 {
		t.Fatalf("a server with no organization shows %v", state)
	}
	for tail, call := range map[string]func() (int, map[string]any){
		"adding a workspace": func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", s.two)), nil)
		},
		"granting": func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"})
		},
		"removing a workspace": func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodDelete, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", s.two)), nil)
		},
		"removing an admin": func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodDelete, organizationPath(s.one, fmt.Sprintf("/admins/%d", s.bob.id)), nil)
		},
	} {
		if code, body := call(); code != http.StatusNotFound || body["code"] != "organization_not_found" {
			t.Errorf("%s with no organization: %d %v", tail, code, body)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'organization_%'`); n != 0 {
		t.Fatalf("%d events for refused requests", n)
	}

	for _, name := range []string{"", "   ", strings.Repeat("x", 101), "bad\x00name"} {
		if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, ""), map[string]any{"name": name}); code != http.StatusBadRequest {
			t.Errorf("name %q: %d %v", name, code, body)
		}
	}
	code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, ""), map[string]any{"name": "  Acme  "})
	if code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	if org := body["organization"].(map[string]any); org["name"] != "Acme" {
		t.Errorf("organization %v", org)
	}
	if n := len(body["workspaces"].([]any)); n != 2 {
		t.Errorf("the operator sees %d workspaces to choose from, want 2", n)
	}
	for _, w := range body["workspaces"].([]any) {
		if w.(map[string]any)["in_organization"] != false {
			t.Errorf("a new organization holds %v", w)
		}
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, ""), map[string]any{"name": "Second"}); code != http.StatusConflict || body["code"] != "organization_exists" {
		t.Errorf("a second organization: %d %v", code, body)
	}
	if n := s.scalar(`SELECT count(*) FROM organizations`); n != 1 {
		t.Errorf("%d organizations", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_created' AND workspace_id = ? AND actor_id = ?`, s.one, s.alice.id); n != 1 {
		t.Errorf("organization_created events in the setup workspace's log = %d, want 1", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'organization_%'`); n != 1 {
		t.Errorf("%d organization events, want 1", n)
	}
}

func TestAWorkspaceJoinsAndLeavesTheOrganizationWithoutChangingAnyAccess(t *testing.T) {
	s := newStack(t)
	s.mustCreateOrganization("Acme")
	snapshot := s.accessSnapshot()
	spaceRoles := s.scalar(`SELECT count(*) FROM space_members`)
	join := func(ws int64) int {
		code, _ := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", ws)), nil)
		return code
	}
	if code := join(s.two); code != http.StatusNoContent {
		t.Fatalf("join = %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_workspace_added' AND workspace_id = ? AND actor_id = ?`, s.two, s.alice.id); n != 1 {
		t.Errorf("added events in the workspace's own log = %d, want 1", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_workspace_added' AND workspace_id = ?`, s.one); n != 0 {
		t.Errorf("an event in the wrong log: %d", n)
	}
	if code := join(s.two); code != http.StatusNoContent {
		t.Fatalf("joining again = %d", code)
	}
	if n := s.auditCount("organization_workspace_added"); n != 1 {
		t.Errorf("a second join recorded %d events in all, want 1", n)
	}
	if code := join(s.two + 100); code != http.StatusNotFound {
		t.Errorf("joining a workspace that doesn't exist = %d", code)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, "/workspaces/abc"), nil); code != http.StatusNotFound || body["code"] != "workspace_not_found" {
		t.Errorf("joining a bad id = %d %v", code, body)
	}
	if n := s.auditCount("organization_workspace_added"); n != 1 {
		t.Errorf("refused joins recorded events: %d", n)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Errorf("joining changed access: %v, was %v", after, snapshot)
	}

	state := s.organization()
	in := map[string]bool{}
	for _, w := range state["workspaces"].([]any) {
		in[w.(map[string]any)["name"].(string)] = w.(map[string]any)["in_organization"].(bool)
	}
	if !reflect.DeepEqual(in, map[string]bool{"One": false, "Two": true}) {
		t.Errorf("workspaces %v", in)
	}

	code, audit := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/audit?action=organization_workspace_added", s.two), nil)
	if code != http.StatusOK || len(audit["events"].([]any)) != 1 {
		t.Fatalf("the workspace's audit log: %d %v", code, audit)
	}
	if e := audit["events"].([]any)[0].(map[string]any); e["target_name"] != "Acme" || e["target_type"] != "organization" {
		t.Errorf("event %v", e)
	}

	remove := func(ws int64) int {
		code, _ := s.browser(s.alice.cookie, http.MethodDelete, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", ws)), nil)
		return code
	}
	if code := remove(s.one); code != http.StatusNoContent {
		t.Errorf("removing a workspace that is not in it = %d", code)
	}
	if n := s.auditCount("organization_workspace_removed"); n != 0 {
		t.Errorf("removing a workspace that wasn't in it recorded %d events", n)
	}
	if code := remove(s.two); code != http.StatusNoContent {
		t.Fatalf("remove = %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_workspace_removed' AND workspace_id = ? AND actor_id = ?`, s.two, s.alice.id); n != 1 {
		t.Errorf("removed events in the workspace's own log = %d, want 1", n)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) || s.scalar(`SELECT count(*) FROM space_members`) != spaceRoles {
		t.Errorf("leaving changed access: %v, was %v", after, snapshot)
	}
	if n := s.scalar(`SELECT count(*) FROM organization_workspaces`); n != 0 {
		t.Errorf("%d workspaces still in it", n)
	}
}

func TestTheOperatorGrantsAndRemovesTheOrgAdminRoleIncludingToThemselves(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	s.mustCreateOrganization("Acme")
	grant := func(email string) (int, map[string]any) {
		return s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": email})
	}
	if code, body := grant("bob@example.com"); code != http.StatusNotFound || body["code"] != "member_not_found" {
		t.Fatalf("granting before any workspace joined = %d %v", code, body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", s.one)), nil); code != http.StatusNoContent {
		t.Fatalf("join = %d %v", code, body)
	}
	for _, email := range []string{"nobody@example.com", "alice@example.org"} {
		if code, body := grant(email); code != http.StatusNotFound || body["code"] != "member_not_found" {
			t.Errorf("granting %s = %d %v", email, code, body)
		}
	}
	if code, body := grant("not an email"); code != http.StatusBadRequest || body["code"] != "email_invalid" {
		t.Errorf("a bad address = %d %v", code, body)
	}
	if n := s.auditCount("organization_admin_granted"); n != 0 {
		t.Fatalf("refused grants recorded %d events", n)
	}
	snapshot := s.accessSnapshot()

	code, body := grant("  Alice@Example.com ")
	if code != http.StatusCreated || id(body["user_id"]) != s.alice.id || body["email"] != "alice@example.com" {
		t.Fatalf("granting themselves = %d %v", code, body)
	}
	if code, body := grant("bob@example.com"); code != http.StatusCreated || id(body["user_id"]) != s.bob.id {
		t.Fatalf("granting bob = %d %v", code, body)
	}
	if code, _ := grant("bob@example.com"); code != http.StatusOK {
		t.Errorf("granting again = %d, want 200", code)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_admin_granted' AND workspace_id = ? AND actor_id = ?`, s.one, s.alice.id); n != 2 {
		t.Errorf("granted events = %d, want 2", n)
	}
	if got := s.organizationAdmins(); !reflect.DeepEqual(got, []int64{s.alice.id, s.bob.id}) {
		t.Errorf("admins %v", got)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Errorf("granting changed access: %v, was %v", after, snapshot)
	}

	drop := func(user int64) (int, map[string]any) {
		return s.browser(s.alice.cookie, http.MethodDelete, organizationPath(s.one, fmt.Sprintf("/admins/%d", user)), nil)
	}
	if code, body := drop(s.carol.id); code != http.StatusNotFound || body["code"] != "member_not_found" {
		t.Errorf("removing someone who isn't one = %d %v", code, body)
	}
	if n := s.auditCount("organization_admin_removed"); n != 0 {
		t.Fatalf("a refused removal recorded %d events", n)
	}
	if code, _ := drop(s.bob.id); code != http.StatusNoContent {
		t.Fatalf("removing = %d", code)
	}
	if code, _ := drop(s.alice.id); code != http.StatusNoContent {
		t.Fatalf("removing themselves = %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_admin_removed' AND workspace_id = ? AND actor_id = ?`, s.one, s.alice.id); n != 2 {
		t.Errorf("removed events = %d, want 2", n)
	}
	if got := s.organizationAdmins(); len(got) != 0 {
		t.Errorf("admins %v", got)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Errorf("removing changed access: %v, was %v", after, snapshot)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, organizationPath(s.one, ""), nil); code != http.StatusOK {
		t.Errorf("the operator stays the operator after removing the role: %d %v", code, body)
	}
}

func TestAnOrgAdminMustBeAMemberOfAnOrganizationWorkspace(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	s.mustCreateOrganization("Acme")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	if code, _ := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", bobs)), nil); code != http.StatusNoContent {
		t.Fatal("join")
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "carol@example.com"}); code != http.StatusNotFound {
		t.Errorf("a person in no organization workspace = %d %v", code, body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"}); code != http.StatusCreated {
		t.Errorf("a member of an organization workspace = %d %v", code, body)
	}
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.bob.id)
	s.exec(`DELETE FROM organization_admins`)
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"}); code != http.StatusNotFound {
		t.Errorf("a disabled account = %d %v", code, body)
	}
}

func TestOrganizationRowsGoWithTheAccountAndTheWorkspace(t *testing.T) {
	s := newStack(t)
	s.mustCreateOrganization("Acme")
	for _, ws := range []int64{s.one, s.two} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", ws)), nil); code != http.StatusNoContent {
			t.Fatal("join")
		}
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"}); code != http.StatusCreated {
		t.Fatalf("grant = %d %v", code, body)
	}
	s.exec(`DELETE FROM workspaces WHERE id = ?`, s.two)
	if n := s.scalar(`SELECT count(*) FROM organization_workspaces`); n != 1 {
		t.Errorf("%d workspaces in the organization after one was removed, want 1", n)
	}
	s.exec(`INSERT INTO users (email, name, password_hash) VALUES ('bare@example.com', 'Bare', '')`)
	bare := s.scalar(`SELECT id FROM users WHERE email = 'bare@example.com'`)
	s.exec(`INSERT INTO organization_admins (organization_id, user_id, granted_at, granted_by) SELECT id, ?, '2026-12-18T00:00:00.000Z', ? FROM organizations`, bare, bare)
	if n := s.scalar(`SELECT count(*) FROM organization_admins`); n != 2 {
		t.Fatalf("%d org admin rows, want 2", n)
	}
	s.exec(`DELETE FROM users WHERE id = ?`, bare)
	if n := s.scalar(`SELECT count(*) FROM organization_admins`); n != 1 {
		t.Errorf("%d org admin rows left after the account went, want bob's only", n)
	}
	if n := s.scalar(`SELECT count(*) FROM organization_admins WHERE user_id = ?`, bare); n != 0 {
		t.Errorf("%d org admin rows left after the account went", n)
	}
	if n := s.scalar(`SELECT count(*) FROM organizations`); n != 1 {
		t.Errorf("the organization went with an account: %d", n)
	}
}
