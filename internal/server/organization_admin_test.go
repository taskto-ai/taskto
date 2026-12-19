package server

import (
	"fmt"
	"net/http"
	"reflect"
	"testing"
)

func orgPath(tail string) string { return "/api/organization" + tail }

func orgWorkspacePath(ws int64, tail string) string {
	return fmt.Sprintf("/api/organization/workspaces/%d%s", ws, tail)
}

func orgStack(t *testing.T) *stack {
	t.Helper()
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	s.mustCreateOrganization("Acme")
	for _, ws := range []int64{s.one, s.two} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", ws)), nil); code != http.StatusNoContent {
			t.Fatal("join")
		}
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"}); code != http.StatusCreated {
		t.Fatalf("grant bob = %d %v", code, body)
	}
	return s
}

func (s *stack) orgAuditCount(action string, ws int64) int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = ? AND workspace_id = ? AND actor_id = ? AND details LIKE '%"org_admin":true%'`, action, ws, s.bob.id)
}

func TestOrgAdminRoutesAreForOrgAdminsInABrowserSessionOnly(t *testing.T) {
	s := orgStack(t)
	token, _ := s.newToken(s.bob.cookie, s.one, "monitor")
	calls := map[string][2]string{
		"the organization": {http.MethodGet, orgPath("")},
		"members":          {http.MethodGet, orgWorkspacePath(s.two, "/members")},
		"invites":          {http.MethodGet, orgWorkspacePath(s.two, "/invites")},
		"invite":           {http.MethodPost, orgWorkspacePath(s.two, "/invites")},
		"change a role":    {http.MethodPatch, orgWorkspacePath(s.two, fmt.Sprintf("/members/%d", s.alice.id))},
		"remove":           {http.MethodDelete, orgWorkspacePath(s.two, fmt.Sprintf("/members/%d", s.alice.id))},
		"withdraw":         {http.MethodDelete, orgWorkspacePath(s.two, "/invites/1")},
	}
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	snapshot := s.accessSnapshot()
	refused := map[string]struct {
		call func(method, path string) (int, map[string]any)
		code int
		want string
	}{
		"the operator, who isn't an org admin": {func(m, p string) (int, map[string]any) {
			return s.browser(s.alice.cookie, m, p, map[string]any{"role": "member"})
		}, http.StatusNotFound, "organization_not_found"},
		"a member": {func(m, p string) (int, map[string]any) {
			return s.browser(s.carol.cookie, m, p, map[string]any{"role": "member"})
		}, http.StatusNotFound, "organization_not_found"},
		"nobody":                       {func(m, p string) (int, map[string]any) { return s.browser("", m, p, nil) }, http.StatusUnauthorized, "not_logged_in"},
		"the org admin's access token": {func(m, p string) (int, map[string]any) { return s.api(token, m, p, nil) }, http.StatusForbidden, "token_refused"},
	}
	for who, w := range refused {
		for name, c := range calls {
			code, body := w.call(c[0], c[1])
			if code != w.code || body["code"] != w.want {
				t.Errorf("%s, %s: %d %v, want %d %s", who, name, code, body, w.code, w.want)
			}
			if body["members"] != nil || body["invites"] != nil || body["workspaces"] != nil {
				t.Errorf("%s, %s: data reached a refused request: %v", who, name, body)
			}
		}
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events`); n != before {
		t.Errorf("refused requests recorded %d events", n-before)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Errorf("refused requests changed access: %v, was %v", after, snapshot)
	}

	code, body := s.browser(s.bob.cookie, http.MethodGet, orgPath(""), nil)
	if code != http.StatusOK || body["organization"].(map[string]any)["name"] != "Acme" || len(body["workspaces"].([]any)) != 1 ||
		id(body["workspaces"].([]any)[0].(map[string]any)["id"]) != s.two {
		t.Errorf("the org admin sees %d %v, want the organization and Two only, never the setup workspace", code, body)
	}
	for _, w := range body["workspaces"].([]any) {
		if len(w.(map[string]any)) != 3 {
			t.Errorf("a workspace of the organization shows %v, want id, name and member count", w)
		}
	}

	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.bob.id)
	if code, body := s.browser(s.bob.cookie, http.MethodGet, orgPath(""), nil); code != http.StatusUnauthorized || body["organization"] != nil {
		t.Errorf("a disabled org admin's kept session: %d %v", code, body)
	}
}

func TestMeSaysWhetherThePersonIsAnOrgAdmin(t *testing.T) {
	s := orgStack(t)
	for name, want := range map[string]struct {
		cookie string
		is     bool
	}{"bob": {s.bob.cookie, true}, "alice, the operator": {s.alice.cookie, false}, "carol": {s.carol.cookie, false}} {
		code, body := s.browser(want.cookie, http.MethodGet, "/api/me", nil)
		if code != http.StatusOK || body["is_org_admin"] != want.is {
			t.Errorf("%s: %d is_org_admin %v, want %v", name, code, body["is_org_admin"], want.is)
		}
	}
}

func TestAnOrgAdminManagesMembershipWithTheWorkspaceAdminsRulesAndEveryActionIsAudited(t *testing.T) {
	s := orgStack(t)
	two := s.two
	if n := s.scalar(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, two, s.bob.id); n != 0 {
		t.Fatal("bob is meant to be no member of Two")
	}
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, two, s.carol.id)

	code, body := s.browser(s.bob.cookie, http.MethodGet, orgWorkspacePath(two, "/members"), nil)
	if code != http.StatusOK || len(body["members"].([]any)) != 2 {
		t.Fatalf("members of a workspace the org admin isn't in = %d %v", code, body)
	}

	code, inv := s.browser(s.bob.cookie, http.MethodPost, orgWorkspacePath(two, "/invites"), map[string]any{"email": "dana@example.com"})
	if code != http.StatusCreated || inv["token"] == "" {
		t.Fatalf("invite = %d %v", code, inv)
	}
	if n := s.orgAuditCount("invite_created", two); n != 1 {
		t.Errorf("invite_created events marked as an org admin's = %d, want 1", n)
	}
	if n := s.scalar(`SELECT count(*) FROM invites WHERE workspace_id = ? AND email = 'dana@example.com'`, two); n != 1 {
		t.Errorf("invites = %d", n)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, orgWorkspacePath(two, "/invites"), map[string]any{"email": "carol@example.com"}); code != http.StatusConflict || body["code"] != "already_member" {
		t.Errorf("inviting a member = %d %v", code, body)
	}
	code, list := s.browser(s.bob.cookie, http.MethodGet, orgWorkspacePath(two, "/invites"), nil)
	if code != http.StatusOK || len(list["invites"].([]any)) != 1 {
		t.Errorf("invites = %d %v", code, list)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodDelete, orgWorkspacePath(two, fmt.Sprintf("/invites/%d", id(inv["id"]))), nil); code != http.StatusNoContent {
		t.Errorf("withdraw = %d", code)
	}
	if n := s.orgAuditCount("invite_revoked", two); n != 1 {
		t.Errorf("invite_revoked events = %d, want 1", n)
	}

	role := func(user int64, to string) (int, map[string]any) {
		return s.browser(s.bob.cookie, http.MethodPatch, orgWorkspacePath(two, fmt.Sprintf("/members/%d", user)), map[string]any{"role": to})
	}
	if code, body := role(s.carol.id, "admin"); code != http.StatusNoContent {
		t.Fatalf("promote = %d %v", code, body)
	}
	if code, body := role(s.alice.id, "member"); code != http.StatusNoContent {
		t.Fatalf("demote = %d %v", code, body)
	}
	if n := s.orgAuditCount("member_role_changed", two); n != 2 {
		t.Errorf("member_role_changed events = %d, want 2", n)
	}
	events := s.auditCount("member_role_changed")
	if code, body := role(s.carol.id, "member"); code != http.StatusConflict || body["code"] != "last_admin" {
		t.Errorf("demoting the last admin = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, orgWorkspacePath(two, fmt.Sprintf("/members/%d", s.carol.id)), nil); code != http.StatusConflict || body["code"] != "last_admin" {
		t.Errorf("removing the last admin = %d %v", code, body)
	}
	if code, body := role(s.carol.id, "owner"); code != http.StatusBadRequest {
		t.Errorf("a bad role = %d %v", code, body)
	}
	if code, body := role(99999, "admin"); code != http.StatusNotFound {
		t.Errorf("changing someone who isn't a member = %d %v", code, body)
	}
	if got := s.scalar(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND role = 'admin'`, two); got != 1 {
		t.Errorf("admins of Two = %d, want 1", got)
	}
	if n := s.auditCount("member_role_changed"); n != events {
		t.Errorf("refused changes recorded %d events", n-events)
	}
	if n := s.auditCount("member_removed"); n != 0 {
		t.Errorf("refused removals recorded %d events", n)
	}

	if code, body := s.browser(s.bob.cookie, http.MethodDelete, orgWorkspacePath(two, fmt.Sprintf("/members/%d", s.alice.id)), nil); code != http.StatusNoContent {
		t.Fatalf("remove = %d %v", code, body)
	}
	if n := s.orgAuditCount("member_removed", two); n != 1 {
		t.Errorf("member_removed events = %d, want 1", n)
	}
	if n := s.scalar(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ?`, two, s.alice.id); n != 0 {
		t.Errorf("the removed member is still in")
	}
	if n := s.scalar(`SELECT count(*) FROM memberships WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.one); n != 1 {
		t.Errorf("removing from one workspace touched another")
	}
}

func TestAnOrgAdminCannotActOnAWorkspaceOutsideTheOrganization(t *testing.T) {
	s := orgStack(t)
	outside := s.createWorkspace(s.carol.cookie, "Carol's")
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, outside, s.bob.id)
	snapshot := s.accessSnapshot()
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	for name, c := range map[string]struct {
		method, tail string
		body         any
	}{
		"members":       {http.MethodGet, "/members", nil},
		"invite":        {http.MethodPost, "/invites", map[string]any{"email": "x@example.com"}},
		"invites":       {http.MethodGet, "/invites", nil},
		"change a role": {http.MethodPatch, fmt.Sprintf("/members/%d", s.carol.id), map[string]any{"role": "member"}},
		"remove":        {http.MethodDelete, fmt.Sprintf("/members/%d", s.carol.id), nil},
		"withdraw":      {http.MethodDelete, "/invites/1", nil},
	} {
		for _, ws := range []string{fmt.Sprint(outside), "999", "abc"} {
			code, body := s.browser(s.bob.cookie, c.method, "/api/organization/workspaces/"+ws+c.tail, c.body)
			if code != http.StatusNotFound || body["code"] != "workspace_not_found" {
				t.Errorf("%s in %s: %d %v", name, ws, code, body)
			}
		}
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events`); n != before {
		t.Errorf("refused requests recorded %d events", n-before)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Errorf("refused requests changed access: %v, was %v", after, snapshot)
	}

	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", s.two)), nil); code != http.StatusNoContent {
		t.Fatal("remove Two")
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, orgWorkspacePath(s.two, "/members"), nil); code != http.StatusNotFound || body["code"] != "workspace_not_found" {
		t.Errorf("a workspace taken out of the organization: %d %v", code, body)
	}
	s.exec(`DELETE FROM organization_admins`)
	if code, body := s.browser(s.bob.cookie, http.MethodGet, orgWorkspacePath(s.one, "/members"), nil); code != http.StatusNotFound || body["code"] != "organization_not_found" {
		t.Errorf("a role taken away: %d %v", code, body)
	}
}

func TestAnOrgAdminReadsNoSpaceWithoutAMembership(t *testing.T) {
	s := orgStack(t)
	s.exec(`DELETE FROM organization_admins`)
	spaceRoutes := func(ws, space int64) []string {
		base := fmt.Sprintf("/api/workspaces/%d", ws)
		return []string{
			base + "/spaces",
			fmt.Sprintf("%s/spaces/%d", base, space),
			fmt.Sprintf("%s/spaces/%d/members", base, space),
			fmt.Sprintf("%s/spaces/%d/boards", base, space),
			fmt.Sprintf("%s/spaces/%d/apps", base, space),
			fmt.Sprintf("%s/spaces/%d/docs", base, space),
			fmt.Sprintf("%s/spaces/%d/docs/readme.md", base, space),
			fmt.Sprintf("%s/spaces/%d/search?q=secret", base, space),
			fmt.Sprintf("%s/spaces/%d/search/cards?q=secret", base, space),
			fmt.Sprintf("%s/spaces/%d/agent-private", base, space),
			base + "/conversations",
			base + "/search?q=secret",
			base + "/members",
			base + "/audit",
		}
	}
	type answer struct {
		code int
		body string
	}
	read := func(cookie string, paths []string) map[string]answer {
		out := map[string]answer{}
		for _, p := range paths {
			code, body := s.browser(cookie, http.MethodGet, p, nil)
			out[p] = answer{code, fmt.Sprint(body["code"])}
		}
		return out
	}
	inOne := spaceRoutes(s.one, s.secret)
	inTwo := spaceRoutes(s.two, s.alicePrivate2)
	beforeOne, beforeTwo := read(s.bob.cookie, inOne), read(s.bob.cookie, inTwo)

	if code, _ := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"}); code != http.StatusCreated {
		t.Fatal("grant")
	}
	afterOne, afterTwo := read(s.bob.cookie, inOne), read(s.bob.cookie, inTwo)
	if !reflect.DeepEqual(beforeOne, afterOne) {
		t.Errorf("the role changed what a member reads in their own workspace:\n%v\n%v", beforeOne, afterOne)
	}
	if !reflect.DeepEqual(beforeTwo, afterTwo) {
		t.Errorf("the role changed what is read in another workspace:\n%v\n%v", beforeTwo, afterTwo)
	}
	for p, a := range afterTwo {
		if a.code != http.StatusNotFound || a.body != "workspace_not_found" {
			t.Errorf("GET %s in a workspace the org admin isn't in: %d %s", p, a.code, a.body)
		}
	}
	for _, p := range inOne[1:10] {
		if a := afterOne[p]; a.code == http.StatusOK {
			t.Errorf("GET %s of a space the org admin isn't a member of: %d", p, a.code)
		}
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, inOne[0], nil); code != http.StatusOK {
		t.Errorf("spaces = %d", code)
	} else if fmt.Sprint(body) != "" {
		for _, sp := range body["spaces"].([]any) {
			if id(sp.(map[string]any)["id"]) == s.secret {
				t.Errorf("the space list shows a space the org admin isn't in: %v", sp)
			}
		}
	}
}

func TestAnOrgAdminCannotManageTheSetupWorkspaceAtAll(t *testing.T) {
	s := orgStack(t)
	if n := s.scalar(`SELECT count(*) FROM organization_workspaces WHERE workspace_id = ?`, s.one); n != 1 {
		t.Fatal("the setup workspace is meant to be in the organization")
	}
	snapshot := s.accessSnapshot()
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	operators := s.scalar(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND role = 'admin'`, s.one)
	for name, c := range map[string]struct {
		method, tail string
		body         any
	}{
		"members":            {http.MethodGet, "/members", nil},
		"invites":            {http.MethodGet, "/invites", nil},
		"invite as admin":    {http.MethodPost, "/invites", map[string]any{"email": "x@example.com", "role": "admin"}},
		"invite as member":   {http.MethodPost, "/invites", map[string]any{"email": "y@example.com"}},
		"promote to admin":   {http.MethodPatch, fmt.Sprintf("/members/%d", s.carol.id), map[string]any{"role": "admin"}},
		"demote an operator": {http.MethodPatch, fmt.Sprintf("/members/%d", s.alice.id), map[string]any{"role": "member"}},
		"remove an operator": {http.MethodDelete, fmt.Sprintf("/members/%d", s.alice.id), nil},
		"remove a member":    {http.MethodDelete, fmt.Sprintf("/members/%d", s.carol.id), nil},
		"withdraw an invite": {http.MethodDelete, "/invites/1", nil},
	} {
		code, body := s.browser(s.bob.cookie, c.method, orgWorkspacePath(s.one, c.tail), c.body)
		if code != http.StatusNotFound || body["code"] != "workspace_not_found" {
			t.Errorf("%s in the setup workspace: %d %v", name, code, body)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events`); n != before {
		t.Errorf("refused requests recorded %d events", n-before)
	}
	if after := s.accessSnapshot(); !reflect.DeepEqual(after, snapshot) {
		t.Errorf("refused requests changed access: %v, was %v", after, snapshot)
	}
	if n := s.scalar(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND role = 'admin'`, s.one); n != operators {
		t.Errorf("the setup workspace's admins went from %d to %d", operators, n)
	}
}

func TestAnOrgAdminGrantsThemselvesNothingThroughTheRoutes(t *testing.T) {
	s := orgStack(t)
	two := s.two
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	for _, email := range []string{"bob@example.com", "BOB@example.com"} {
		code, body := s.browser(s.bob.cookie, http.MethodPost, orgWorkspacePath(two, "/invites"), map[string]any{"email": email, "role": "admin"})
		if code != http.StatusForbidden || body["code"] != "org_admin_self_grant" {
			t.Errorf("an invitation to their own address %s: %d %v", email, code, body)
		}
	}
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, two, s.bob.id)
	code, body := s.browser(s.bob.cookie, http.MethodPatch, orgWorkspacePath(two, fmt.Sprintf("/members/%d", s.bob.id)), map[string]any{"role": "admin"})
	if code != http.StatusForbidden || body["code"] != "org_admin_self_grant" {
		t.Errorf("promoting themselves: %d %v", code, body)
	}
	if n := s.scalar(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ? AND role = 'admin'`, two, s.bob.id); n != 0 {
		t.Errorf("the org admin became an admin of Two")
	}
	if n := s.scalar(`SELECT count(*) FROM invites WHERE workspace_id = ?`, two); n != 0 {
		t.Errorf("invites = %d", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events`); n != before {
		t.Errorf("refused requests recorded %d events", n-before)
	}
}

func TestAnOrgAdminsPendingInvitationsEndWithTheRoleOrTheWorkspace(t *testing.T) {
	s := orgStack(t)
	two := s.two
	invite := func(email string) string {
		code, inv := s.browser(s.bob.cookie, http.MethodPost, orgWorkspacePath(two, "/invites"), map[string]any{"email": email})
		if code != http.StatusCreated {
			t.Fatalf("invite = %d %v", code, inv)
		}
		return fmt.Sprint(inv["token"])
	}
	accept := func(token string) (int, map[string]any) {
		return s.browser("", http.MethodPost, "/api/invites/accept", map[string]any{"token": token, "name": "Dana", "password": fakePassword})
	}

	tokenA := invite("dana@example.com")
	if code, body := s.browser(s.alice.cookie, http.MethodDelete, organizationPath(s.one, fmt.Sprintf("/admins/%d", s.bob.id)), nil); code != http.StatusNoContent {
		t.Fatalf("remove the role = %d %v", code, body)
	}
	if n := s.scalar(`SELECT count(*) FROM invites WHERE workspace_id = ?`, two); n != 0 {
		t.Errorf("invitations left after the role was removed: %d", n)
	}
	if code, body := accept(tokenA); code != http.StatusNotFound || body["code"] != "invite_invalid" {
		t.Errorf("accepting after the role was removed: %d %v", code, body)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'invite_revoked' AND workspace_id = ? AND details LIKE '%"cascade":true%'`, two); n != 1 {
		t.Errorf("invite_revoked events for the removal = %d, want 1", n)
	}

	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"}); code != http.StatusCreated {
		t.Fatalf("grant again = %d %v", code, body)
	}
	tokenB := invite("erin@example.com")
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", two)), nil); code != http.StatusNoContent {
		t.Fatal("remove Two")
	}
	if n := s.scalar(`SELECT count(*) FROM invites WHERE workspace_id = ?`, two); n != 0 {
		t.Errorf("invitations left after the workspace left: %d", n)
	}
	if code, body := accept(tokenB); code != http.StatusNotFound || body["code"] != "invite_invalid" {
		t.Errorf("accepting after the workspace left: %d %v", code, body)
	}

	if code, _ := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", two)), nil); code != http.StatusNoContent {
		t.Fatal("add Two")
	}
	tokenC := invite("fay@example.com")
	s.exec(`DELETE FROM organization_admins`)
	if code, body := accept(tokenC); code != http.StatusNotFound || body["code"] != "invite_invalid" {
		t.Errorf("accepting an invitation whose creator lost the role without a revocation: %d %v", code, body)
	}
	if n := s.scalar(`SELECT count(*) FROM users WHERE email = 'fay@example.com'`); n != 0 {
		t.Errorf("the refused acceptance made an account")
	}
}
