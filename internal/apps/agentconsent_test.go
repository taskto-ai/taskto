package apps

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
)

type consentWorld struct {
	*world
	app App
}

func newConsentWorld(t *testing.T) *consentWorld {
	t.Helper()
	w := newWorld(t)
	w.e.addMember(w.owner, w.shared, w.mallory, access.RoleEditor)
	return &consentWorld{world: w, app: w.sharedApp}
}

func (c *consentWorld) path() string { return appPath(c.shared, c.app.ID, "/agent-consent") }

func (c *consentWorld) get(u *user) AppAgentConsent {
	c.e.t.Helper()
	rec := u.do(http.MethodGet, c.path(), nil)
	expect(c.e.t, rec, http.StatusOK)
	return decode[AppAgentConsent](c.e.t, rec)
}

func (c *consentWorld) grant(u *user, provider, model string) *httptest.ResponseRecorder {
	c.e.t.Helper()
	return u.do(http.MethodPut, c.path(), map[string]string{"provider": provider, "model_id": model})
}

func (c *consentWorld) revoke(u *user) *httptest.ResponseRecorder {
	c.e.t.Helper()
	return u.do(http.MethodDelete, c.path(), nil)
}

func (c *consentWorld) count(query string, args ...any) int {
	c.e.t.Helper()
	var n int
	if err := c.e.db.QueryRow(query, args...).Scan(&n); err != nil {
		c.e.t.Fatal(err)
	}
	return n
}

func (c *consentWorld) rows() int {
	return c.count(`SELECT count(*) FROM app_agent_consents`)
}

func (c *consentWorld) audited() int {
	return c.count(`SELECT count(*) FROM audit_events WHERE action LIKE 'app_agent_consent_%'`)
}

func mine(u *user, name string) string { return fmt.Sprintf("u%d-%s", u.id, name) }

func TestAPersonHasNoConsentUntilTheyGrantOneAndMayChangeTheModel(t *testing.T) {
	c := newConsentWorld(t)
	if got := c.get(c.alice); got.Granted || got.Provider != "" || got.ModelID != "" || got.GrantedAt != nil {
		t.Fatalf("consent before granting = %+v", got)
	}
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
	got := c.get(c.alice)
	if !got.Granted || got.Provider != mine(c.alice, "own") || got.ModelID != "small" || got.GrantedAt == nil {
		t.Fatalf("consent = %+v", got)
	}
	rec := c.grant(c.alice, fmt.Sprintf("ws%d-team", c.ws), "large")
	expect(t, rec, http.StatusOK)
	if got := decode[AppAgentConsent](t, rec); got.Provider != fmt.Sprintf("ws%d-team", c.ws) || got.ModelID != "large" {
		t.Fatalf("replaced consent = %+v", got)
	}
	if c.rows() != 1 {
		t.Fatalf("rows = %d, want one per person and app", c.rows())
	}
	expect(t, c.revoke(c.alice), http.StatusNoContent)
	if got := c.get(c.alice); got.Granted {
		t.Fatalf("consent after revoking = %+v", got)
	}
}

func TestOnePersonsConsentIsNeverReadOrChangedByAnother(t *testing.T) {
	c := newConsentWorld(t)
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
	if got := c.get(c.mallory); got.Granted || got.Provider != "" {
		t.Fatalf("another editor reads %+v", got)
	}
	if got := c.get(c.bob); got.Granted || got.Provider != "" {
		t.Fatalf("a viewer reads %+v", got)
	}
	expect(t, c.grant(c.mallory, mine(c.mallory, "own"), "other"), http.StatusOK)
	if got := c.get(c.alice); got.Provider != mine(c.alice, "own") || got.ModelID != "small" {
		t.Fatalf("Alice's consent was changed by Mallory's grant: %+v", got)
	}
	expect(t, c.revoke(c.bob), http.StatusNoContent)
	expect(t, c.revoke(c.mallory), http.StatusNoContent)
	if got := c.get(c.alice); !got.Granted {
		t.Fatal("a revoke by someone else removed Alice's consent")
	}
	if c.rows() != 1 {
		t.Fatalf("rows = %d, want only Alice's", c.rows())
	}
}

func TestAModelTheCallerMayNotUseIsRefusedAndNothingIsRecorded(t *testing.T) {
	c := newConsentWorld(t)
	for name, tc := range map[string]struct {
		provider, model string
		status          int
		code            string
	}{
		"a CLI login":                        {"cli-claude", "default", http.StatusBadRequest, "app_agent_model_cli"},
		"every CLI login":                    {"cli-grok", "default", http.StatusBadRequest, "app_agent_model_cli"},
		"a model on their computer":          {fmt.Sprintf("u%d-_computer9", c.alice.id), "small", http.StatusBadRequest, "app_agent_model_computer"},
		"another person's provider":          {mine(c.bob, "own"), "small", http.StatusBadRequest, "model_unknown"},
		"another workspace's provider":       {fmt.Sprintf("ws%d-team", c.other), "small", http.StatusBadRequest, "model_unknown"},
		"no provider":                        {"", "small", http.StatusBadRequest, "bad_request"},
		"no model":                           {mine(c.alice, "own"), "", http.StatusBadRequest, "bad_request"},
		"a model name with a space":          {mine(c.alice, "own"), "two words", http.StatusBadRequest, "bad_request"},
		"a model name with a control letter": {mine(c.alice, "own"), "a\x00b", http.StatusBadRequest, "bad_request"},
		"a long provider":                    {strings.Repeat("a", 101), "small", http.StatusBadRequest, "bad_request"},
		"a long model":                       {mine(c.alice, "own"), strings.Repeat("a", 201), http.StatusBadRequest, "bad_request"},
	} {
		t.Run(name, func(t *testing.T) {
			rec := c.grant(c.alice, tc.provider, tc.model)
			expectCode(t, rec, tc.status, tc.code)
			if c.rows() != 0 || c.audited() != 0 {
				t.Fatalf("a refused grant left %d rows and %d events", c.rows(), c.audited())
			}
		})
	}
	expectCode(t, c.alice.do(http.MethodPut, c.path(), map[string]any{"provider": mine(c.alice, "own"), "model_id": "m", "extra": 1}), http.StatusBadRequest, "invalid_json")
	if c.rows() != 0 {
		t.Fatal("a body with an unknown field recorded a consent")
	}
}

func TestAModelOfTheCallersOwnOrOfTheirWorkspaceIsAccepted(t *testing.T) {
	c := newConsentWorld(t)
	for _, provider := range []string{mine(c.alice, "own"), fmt.Sprintf("ws%d-team", c.ws), "builtin"} {
		expect(t, c.grant(c.alice, provider, "model-1"), http.StatusOK)
		if got := c.get(c.alice); got.Provider != provider {
			t.Fatalf("provider = %q, want %q", got.Provider, provider)
		}
	}
}

func TestAPersonWhoCannotOpenTheAppCannotReadGrantOrRevoke(t *testing.T) {
	c := newConsentWorld(t)
	hidden := c.mallory
	c.grantIn(c.sharedApp, c.alice.id, string(access.AppBuilder), string(access.AppPublisher), string(access.AppUser))
	for name, u := range map[string]*user{
		"a member of another workspace":            c.stranger,
		"a member of the space with no app role":   hidden,
		"a viewer of the space with no app role":   c.bob,
		"a member of the workspace outside spaces": c.e.join(c.owner, c.ws, "Outside"),
	} {
		t.Run(name, func(t *testing.T) {
			expect(t, u.do(http.MethodGet, c.path(), nil), http.StatusNotFound)
			expect(t, c.grant(u, mine(u, "own"), "small"), http.StatusNotFound)
			expect(t, u.do(http.MethodPut, c.path(), map[string]string{"provider": mine(u, "own"), "model_id": "small", "extra": "x"}), http.StatusNotFound)
			expect(t, c.revoke(u), http.StatusNotFound)
		})
	}
	if c.rows() != 0 || c.audited() != 0 {
		t.Fatalf("refused requests left %d rows and %d events", c.rows(), c.audited())
	}
}

func TestAViewerOfTheSpaceMayNotGrantButMayRevoke(t *testing.T) {
	c := newConsentWorld(t)
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
	if _, err := c.e.db.Exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, c.shared.ID, c.alice.id); err != nil {
		t.Fatal(err)
	}
	if rec := c.grant(c.alice, mine(c.alice, "own"), "big"); rec.Code != http.StatusForbidden {
		t.Fatalf("a viewer's grant: status %d, body %s", rec.Code, rec.Body.String())
	}
	if got := c.get(c.alice); got.ModelID != "small" {
		t.Fatalf("a viewer changed the consent: %+v", got)
	}
	expect(t, c.revoke(c.alice), http.StatusNoContent)
	if c.rows() != 0 {
		t.Fatal("a viewer could not withdraw their consent")
	}
}

func TestAnAccessTokenCannotReadGrantOrRevokeAConsent(t *testing.T) {
	c := newConsentWorld(t)
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
	created := c.alice.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", c.ws), map[string]any{"name": "laptop"})
	expect(t, created, http.StatusCreated)
	bearer := map[string]string{"Authorization": "Bearer " + decode[struct{ Token string }](t, created).Token}
	before := c.audited()
	for _, call := range []struct {
		method string
		body   any
	}{
		{http.MethodGet, nil},
		{http.MethodPut, map[string]string{"provider": mine(c.alice, "own"), "model_id": "big"}},
		{http.MethodDelete, nil},
	} {
		rec := c.alice.doWith(bearer, call.method, c.path(), call.body)
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != "token_refused" {
			t.Fatalf("%s with a token: status %d, body %s", call.method, rec.Code, rec.Body.String())
		}
	}
	if got := c.get(c.alice); got.ModelID != "small" || c.audited() != before {
		t.Fatalf("a token changed the consent (%+v) or audited (%d events)", got, c.audited()-before)
	}
}

func TestAGrantAndARevokeAreAuditedAndARefusalIsNot(t *testing.T) {
	c := newConsentWorld(t)
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "big"), http.StatusOK)
	expectCode(t, c.grant(c.alice, "cli-codex", "default"), http.StatusBadRequest, "app_agent_model_cli")
	expect(t, c.revoke(c.alice), http.StatusNoContent)
	expect(t, c.revoke(c.alice), http.StatusNoContent)
	expect(t, c.revoke(c.bob), http.StatusNoContent)

	rows, err := c.e.db.Query(`SELECT action, workspace_id, actor_id, target_type, target_id, details FROM audit_events WHERE action LIKE 'app_agent_consent_%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer rows.Close()
	var got []string
	for rows.Next() {
		var action, targetType, details string
		var ws, actor, target int64
		if err := rows.Scan(&action, &ws, &actor, &targetType, &target, &details); err != nil {
			t.Fatal(err)
		}
		if ws != c.ws || actor != c.alice.id || targetType != "user" || target != c.alice.id {
			t.Fatalf("%s: workspace %d actor %d target %s %d", action, ws, actor, targetType, target)
		}
		got = append(got, action+" "+details)
	}
	app := fmt.Sprintf(`{"app_id":%d}`, c.app.ID)
	want := []string{"app_agent_consent_granted " + app, "app_agent_consent_granted " + app, "app_agent_consent_revoked " + app}
	if fmt.Sprint(got) != fmt.Sprint(want) {
		t.Fatalf("events = %v, want %v", got, want)
	}
}

func (c *consentWorld) failAudits() {
	c.e.t.Helper()
	if _, err := c.e.db.Exec(`CREATE TRIGGER fail_consent_audit BEFORE INSERT ON audit_events WHEN NEW.action LIKE 'app_agent_consent_%'
		BEGIN SELECT RAISE(ABORT, 'audit refused'); END`); err != nil {
		c.e.t.Fatal(err)
	}
}

func TestAConsentChangeAndItsAuditEventCommitTogether(t *testing.T) {
	t.Run("a replacement grant", func(t *testing.T) {
		c := newConsentWorld(t)
		expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
		c.failAudits()
		if rec := c.grant(c.alice, mine(c.alice, "own"), "big"); rec.Code == http.StatusOK {
			t.Fatalf("a grant whose audit failed answered %d", rec.Code)
		}
		if got := c.get(c.alice); !got.Granted || got.ModelID != "small" {
			t.Fatalf("consent after a failed audit = %+v, want the original", got)
		}
	})
	t.Run("a first grant", func(t *testing.T) {
		c := newConsentWorld(t)
		c.failAudits()
		if rec := c.grant(c.alice, mine(c.alice, "own"), "big"); rec.Code == http.StatusOK {
			t.Fatalf("a grant whose audit failed answered %d", rec.Code)
		}
		if c.rows() != 0 {
			t.Fatalf("a grant whose audit failed left %d rows", c.rows())
		}
	})
	t.Run("a revoke", func(t *testing.T) {
		c := newConsentWorld(t)
		expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
		c.failAudits()
		if rec := c.revoke(c.alice); rec.Code == http.StatusNoContent {
			t.Fatalf("a revoke whose audit failed answered %d", rec.Code)
		}
		if got := c.get(c.alice); !got.Granted || got.ModelID != "small" {
			t.Fatalf("consent after a failed audit = %+v, want the original", got)
		}
	})
}

func TestAGrantByAPersonWhoLostTheSpaceWhileItRanRecordsNothing(t *testing.T) {
	c := newConsentWorld(t)
	sp := c.shared
	actor := Actor{UserID: c.alice.id}
	ctx := context.Background()
	body := agentConsentBody{Provider: mine(c.alice, "own"), ModelID: "small"}
	if _, err := c.e.db.Exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, sp.ID, c.alice.id); err != nil {
		t.Fatal(err)
	}
	if _, err := c.e.s.grantAgentConsent(ctx, sp, actor, c.app.ID, body); !errors.Is(err, ErrReadOnly) {
		t.Fatalf("a grant after losing write access: %v", err)
	}
	if _, err := c.e.db.Exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, sp.ID, c.alice.id); err != nil {
		t.Fatal(err)
	}
	if _, err := c.e.s.grantAgentConsent(ctx, sp, actor, c.app.ID, body); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a grant after losing the space: %v", err)
	}
	if err := c.e.s.revokeAgentConsent(ctx, sp, actor, c.app.ID); !errors.Is(err, ErrNotFound) {
		t.Fatalf("a revoke after losing the space: %v", err)
	}
	if c.rows() != 0 || c.audited() != 0 {
		t.Fatalf("left %d rows and %d events", c.rows(), c.audited())
	}
}

func TestAConsentDoesNotSurviveItsAppAndAReusedIDStartsWithNone(t *testing.T) {
	c := newConsentWorld(t)
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
	expect(t, c.grant(c.mallory, mine(c.mallory, "own"), "small"), http.StatusOK)
	old := c.app.ID
	if _, err := c.e.db.Exec(`DELETE FROM apps WHERE id = ?`, old); err != nil {
		t.Fatal(err)
	}
	if c.count(`SELECT count(*) FROM app_agent_consents WHERE app_id = ?`, old) != 0 {
		t.Fatal("a deleted app kept consents")
	}
	if _, err := c.e.db.Exec(`INSERT INTO apps (id, space_id, name, definition) VALUES (?, ?, 'Again', '{}')`, old, c.shared.ID); err != nil {
		t.Fatal(err)
	}
	if got := c.count(`SELECT count(*) FROM app_agent_consents WHERE app_id = ?`, old); got != 0 {
		t.Fatalf("an app that reuses an ID inherited %d consents", got)
	}
	if got := c.count(`SELECT count(*) FROM app_agent_consents WHERE user_id = ?`, c.mallory.id); got != 0 {
		t.Fatalf("Mallory's consent for the deleted app: %d rows", got)
	}
}

func TestACopyOfAnAppStartsWithoutTheConsentOfTheOriginal(t *testing.T) {
	c := newConsentWorld(t)
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
	rec := c.alice.do(http.MethodPost, appPath(c.shared, c.app.ID, "/duplicate"), map[string]any{"name": "Copy"})
	expect(t, rec, http.StatusCreated)
	copied := decode[App](t, rec)
	if copied.ID == c.app.ID {
		t.Fatal("a copy has the original's ID")
	}
	if got := c.count(`SELECT count(*) FROM app_agent_consents WHERE app_id = ?`, copied.ID); got != 0 {
		t.Fatalf("a copy has %d consents", got)
	}
}
