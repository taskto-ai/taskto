package server

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/quota"
)

func (s *stack) setOrganizationDefaults(body map[string]any) (int, map[string]any) {
	s.t.Helper()
	return s.browser(s.alice.cookie, http.MethodPatch, organizationPath(s.one, "/defaults"), body)
}

func (s *stack) mustSetOrganizationDefaults(body map[string]any) {
	s.t.Helper()
	if code, resp := s.setOrganizationDefaults(body); code != http.StatusOK {
		s.t.Fatalf("set defaults %v = %d %v", body, code, resp)
	}
}

func (s *stack) mustJoinOrganization(ws int64) {
	s.t.Helper()
	if code, body := s.browser(s.alice.cookie, http.MethodPut, organizationPath(s.one, fmt.Sprintf("/workspaces/%d", ws)), nil); code != http.StatusNoContent {
		s.t.Fatalf("join %d = %d %v", ws, code, body)
	}
}

func TestOrganizationDefaultsAreTheOperatorsBrowserSessionOnly(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	s.mustCreateOrganization("Acme")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	s.mustJoinOrganization(bobs)
	if code, body := s.browser(s.alice.cookie, http.MethodPost, organizationPath(s.one, "/admins"), map[string]any{"email": "bob@example.com"}); code != http.StatusCreated {
		t.Fatalf("grant = %d %v", code, body)
	}
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	body := map[string]any{"storage_quota_workspace": 1 << 20, "storage_quota_user": 1 << 10, "workspace_creation": "off"}
	before := s.scalar(`SELECT count(*) FROM audit_events`)
	for name, w := range map[string]struct {
		call func() (int, map[string]any)
		code int
		want string
	}{
		"a member": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodPatch, organizationPath(s.one, "/defaults"), body)
		}, http.StatusForbidden, "admin_only"},
		"an org admin who is no operator": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodPatch, organizationPath(bobs, "/defaults"), body)
		}, http.StatusForbidden, "operator_only"},
		"an outsider": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodPatch, organizationPath(s.two, "/defaults"), body)
		}, http.StatusNotFound, "workspace_not_found"},
		"nobody": {func() (int, map[string]any) {
			return s.browser("", http.MethodPatch, organizationPath(s.one, "/defaults"), body)
		}, http.StatusUnauthorized, "not_logged_in"},
		"the operator's access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodPatch, organizationPath(s.one, "/defaults"), body)
		}, http.StatusForbidden, "token_refused"},
	} {
		if code, resp := w.call(); code != w.code || resp["code"] != w.want {
			t.Errorf("%s: %d %v, want %d %s", name, code, resp, w.code, w.want)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events`); n != before {
		t.Errorf("refused requests recorded %d events", n-before)
	}
	if n := s.scalar(`SELECT count(*) FROM organization_defaults`); n != 0 {
		t.Errorf("refused requests wrote %d rows", n)
	}
	if code, resp := s.setOrganizationDefaults(body); code != http.StatusOK {
		t.Fatalf("the operator: %d %v", code, resp)
	}
}

func TestOrganizationDefaultsAreCheckedAndAuditedInTheSetupWorkspacesLog(t *testing.T) {
	s := newStack(t)
	if code, body := s.setOrganizationDefaults(map[string]any{"storage_quota_user": 5}); code != http.StatusNotFound || body["code"] != "organization_not_found" {
		t.Fatalf("with no organization: %d %v", code, body)
	}
	s.mustCreateOrganization("Acme")
	if d := s.organization()["defaults"].(map[string]any); d["storage_quota_workspace"] != float64(0) || d["storage_quota_user"] != float64(0) || d["workspace_creation"] != "anyone" {
		t.Fatalf("a new organization's defaults %v", d)
	}
	for name, body := range map[string]map[string]any{
		"nothing":            {},
		"a negative quota":   {"storage_quota_workspace": -1},
		"a fractional quota": {"storage_quota_user": 1.5},
		"a text quota":       {"storage_quota_user": "10MiB"},
		"a huge quota":       {"storage_quota_user": 1e18},
		"an unknown mode":    {"workspace_creation": "everyone"},
		"an unknown field":   {"storage_quota_group": 1},
		"a null":             {"workspace_creation": nil},
	} {
		if code, resp := s.setOrganizationDefaults(body); code != http.StatusBadRequest {
			t.Errorf("%s: %d %v, want 400", name, code, resp)
		}
	}
	if code, resp := s.setOrganizationDefaults(map[string]any{"workspace_creation": "everyone"}); resp["code"] != "organization_defaults_invalid" || resp["params"].(map[string]any)["field"] != "workspace_creation" {
		t.Errorf("an unknown mode: %d %v", code, resp)
	}
	if n := s.auditCount("organization_defaults_changed"); n != 0 {
		t.Fatalf("refused changes recorded %d events", n)
	}

	code, state := s.setOrganizationDefaults(map[string]any{"storage_quota_workspace": 1 << 30, "workspace_creation": "admins"})
	if code != http.StatusOK {
		t.Fatalf("set = %d %v", code, state)
	}
	d := state["defaults"].(map[string]any)
	if d["storage_quota_workspace"] != float64(1<<30) || d["storage_quota_user"] != float64(0) || d["workspace_creation"] != "admins" {
		t.Errorf("defaults %v", d)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_defaults_changed' AND workspace_id = ? AND actor_id = ?`, s.one, s.alice.id); n != 1 {
		t.Errorf("events in the setup workspace's log = %d, want 1", n)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'organization_defaults_changed' AND workspace_id = ?`, s.two); n != 0 {
		t.Errorf("events in another workspace's log = %d", n)
	}
	if code, _ := s.setOrganizationDefaults(map[string]any{"storage_quota_workspace": 1 << 30, "workspace_creation": "admins"}); code != http.StatusOK {
		t.Fatalf("saving it again = %d", code)
	}
	if n := s.auditCount("organization_defaults_changed"); n != 1 {
		t.Errorf("saving the same values recorded %d events in all, want 1", n)
	}
	code, log := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/audit?action=organization_defaults_changed", s.one), nil)
	if code != http.StatusOK || len(log["events"].([]any)) != 1 {
		t.Fatalf("the audit log: %d %v", code, log)
	}
	if details := log["events"].([]any)[0].(map[string]any)["details"].(map[string]any); details["workspace_creation"] != "admins" || details["storage_quota_workspace"] != float64(1<<30) {
		t.Errorf("details %v", details)
	}
}

func orgQuotaStack(t *testing.T, server quota.Limits, org map[string]any) *stack {
	t.Helper()
	s := quotaStack(t, server)
	s.mustCreateOrganization("Acme")
	s.mustJoinOrganization(s.one)
	s.mustSetOrganizationDefaults(org)
	return s
}

func TestAnOrganizationQuotaStricterThanTheServersRefusesWritesInItsWorkspacesOnly(t *testing.T) {
	s := orgQuotaStack(t, quota.Limits{User: 200 << 10, Workspace: 1 << 30}, map[string]any{"storage_quota_user": 50 << 10, "storage_quota_workspace": 150 << 10})
	if code, body := s.putClip(s.bob.cookie, s.one, s.bob.private, "a.mp4", 60<<10); code != http.StatusInsufficientStorage || body["code"] != "quota_user" {
		t.Fatalf("60 KiB past the organization's 50 KiB: %d %v", code, body)
	}
	if code, body := s.putClip(s.bob.cookie, s.one, s.bob.private, "a.mp4", 40<<10); code != http.StatusCreated {
		t.Fatalf("40 KiB under it: %d %v", code, body)
	}
	for i, who := range []person{s.carol, s.alice} {
		if code, body := s.putClip(who.cookie, s.one, who.private, "b.mp4", 45<<10); code != http.StatusCreated {
			t.Fatalf("private clip %d = %d %v", i, code, body)
		}
	}
	if code, body := s.putClip(s.carol.cookie, s.one, s.secret, "c.mp4", 40<<10); code != http.StatusInsufficientStorage || body["code"] != "quota_workspace" {
		t.Fatalf("past the organization's workspace quota: %d %v", code, body)
	}
	if code, body := s.putClip(s.alice.cookie, s.two, s.alicePrivate2, "z.mp4", 150<<10); code != http.StatusCreated {
		t.Fatalf("a workspace outside the organization was held to its limits: %d %v", code, body)
	}
}

func TestAServerQuotaStricterThanTheOrganizationsStillApplies(t *testing.T) {
	s := orgQuotaStack(t, quota.Limits{User: 50 << 10}, map[string]any{"storage_quota_user": 500 << 10})
	if code, body := s.putClip(s.bob.cookie, s.one, s.bob.private, "a.mp4", 60<<10); code != http.StatusInsufficientStorage || body["code"] != "quota_user" {
		t.Fatalf("60 KiB past the server's 50 KiB with a looser organization: %d %v", code, body)
	}
	if code, body := s.putClip(s.bob.cookie, s.one, s.bob.private, "a.mp4", 40<<10); code != http.StatusCreated {
		t.Fatalf("40 KiB: %d %v", code, body)
	}
}

func TestAnOrganizationQuotaHoldsWhenTheServerHasNoneAndAnUnlimitedOrganizationAddsNone(t *testing.T) {
	s := orgQuotaStack(t, quota.Limits{}, map[string]any{"storage_quota_user": 50 << 10})
	if code, body := s.putClip(s.bob.cookie, s.one, s.bob.private, "a.mp4", 60<<10); code != http.StatusInsufficientStorage || body["code"] != "quota_user" {
		t.Fatalf("an unlimited server let an organization workspace past the default: %d %v", code, body)
	}
	s.mustSetOrganizationDefaults(map[string]any{"storage_quota_user": 0})
	if code, body := s.putClip(s.bob.cookie, s.one, s.bob.private, "a.mp4", 60<<10); code != http.StatusCreated {
		t.Fatalf("a default cleared back to unlimited: %d %v", code, body)
	}
}

func TestTheUsageViewsShowTheEffectiveLimitAndItsSource(t *testing.T) {
	s := orgQuotaStack(t, quota.Limits{User: 200 << 10, Workspace: 100 << 20}, map[string]any{"storage_quota_user": 50 << 10})
	code, rep := s.usage(s.alice.cookie, s.one, "")
	if code != http.StatusOK {
		t.Fatalf("usage = %d %v", code, rep)
	}
	if q := rep["quota"].(map[string]any); q["user"] != float64(50<<10) || q["workspace"] != float64(100<<20) {
		t.Errorf("effective quota %v", q)
	}
	if src := rep["quota_sources"].(map[string]any); src["user"] != "organization" || src["workspace"] != "server" {
		t.Errorf("sources %v", src)
	}
	if sp := spaceUsage(t, rep, s.bob.private); sp["limit"] != float64(50<<10) {
		t.Errorf("a private space's limit %v", sp["limit"])
	}
	code, mine := s.usage(s.bob.cookie, s.one, "/me")
	if code != http.StatusOK || mine["quota"].(map[string]any)["user"] != float64(50<<10) || mine["quota_sources"].(map[string]any)["user"] != "organization" {
		t.Errorf("usage/me = %d %v", code, mine)
	}
	code, outside := s.usage(s.alice.cookie, s.two, "")
	if code != http.StatusOK || outside["quota"].(map[string]any)["user"] != float64(200<<10) || outside["quota_sources"].(map[string]any)["user"] != "server" {
		t.Errorf("a workspace outside the organization: %d %v", code, outside)
	}
}
