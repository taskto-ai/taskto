package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

const (
	scimIdP     = "https://idp.example.test"
	userSchema  = "urn:ietf:params:scim:schemas:core:2.0:User"
	patchSchema = "urn:ietf:params:scim:api:messages:2.0:PatchOp"
)

func scimUsersPath(ws int64, tail string) string {
	return fmt.Sprintf("/scim/v2/workspaces/%d/%s", ws, tail)
}

func (s *scimStack) call(ws int64, token, method, tail string, body any) *httptest.ResponseRecorder {
	s.t.Helper()
	var raw []byte
	switch b := body.(type) {
	case nil:
	case []byte:
		raw = b
	default:
		var err error
		if raw, err = json.Marshal(b); err != nil {
			s.t.Fatal(err)
		}
	}
	return s.callRaw(ws, token, method, tail, raw, "application/scim+json")
}

func (s *scimStack) callRaw(ws int64, token, method, tail string, raw []byte, contentType string) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(method, scimUsersPath(ws, tail), bytes.NewReader(raw))
	if raw != nil {
		r.Header.Set("Content-Type", contentType)
	}
	r.Header.Set("Authorization", "Bearer "+token)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec
}

func (s *scimStack) create(ws int64, token, email, subject string) map[string]any {
	s.t.Helper()
	rec := s.call(ws, token, http.MethodPost, "Users", map[string]any{
		"schemas": []string{userSchema}, "userName": email, "externalId": subject, "displayName": "Person " + subject, "active": true,
	})
	if rec.Code != http.StatusCreated || rec.Header().Get("Content-Type") != "application/scim+json" {
		s.t.Fatalf("create %s: %d %s", email, rec.Code, rec.Body)
	}
	return decode(rec)
}

func (s *scimStack) patchActive(ws int64, token string, user any, active any) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.call(ws, token, http.MethodPatch, fmt.Sprintf("Users/%v", user), map[string]any{
		"schemas": []string{patchSchema}, "Operations": []map[string]any{{"op": "replace", "path": "active", "value": active}},
	})
}

func (s *scimStack) adopt(cookie string, ws, user int64, subject string) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPost, fmt.Sprintf("/api/workspaces/%d/scim/members/%d", ws, user), map[string]any{"external_id": subject})
}

func (s *scimStack) member(ws, user int64) (source string, ok bool) {
	s.t.Helper()
	err := s.db.QueryRow(`SELECT source FROM memberships WHERE workspace_id = ? AND user_id = ?`, ws, user).Scan(&source)
	return source, err == nil
}

func (s *scimStack) disabled(user int64) bool {
	s.t.Helper()
	return s.scalar(`SELECT disabled_at IS NOT NULL FROM users WHERE id = ?`, user) == 1
}

func (s *scimStack) count(q string, args ...any) int64 {
	s.t.Helper()
	return s.scalar(q, args...)
}

func (s *scimStack) actions(action string) []string {
	s.t.Helper()
	var out []string
	for _, e := range s.events() {
		if strings.HasPrefix(e, action+":") {
			out = append(out, e)
		}
	}
	return out
}

func (s *scimStack) provisioned(action string) int64 {
	s.t.Helper()
	return s.count(`SELECT count(*) FROM audit_events WHERE action = ? AND actor_kind = 'provisioning' AND actor_id IS NULL`, action)
}

func idOf(body map[string]any) int64 {
	var out int64
	_, _ = fmt.Sscan(fmt.Sprint(body["id"]), &out)
	return out
}

func subset(t *testing.T, path string, want, got any) {
	t.Helper()
	switch w := want.(type) {
	case map[string]any:
		g, ok := got.(map[string]any)
		if !ok {
			t.Errorf("%s: %v is not an object", path, got)
			return
		}
		for k, v := range w {
			subset(t, path+"."+k, v, g[k])
		}
	case []any:
		g, ok := got.([]any)
		if !ok || len(g) != len(w) {
			t.Errorf("%s: %v, want %d items", path, got, len(w))
			return
		}
		for i := range w {
			subset(t, fmt.Sprintf("%s[%d]", path, i), w[i], g[i])
		}
	default:
		if fmt.Sprint(want) != fmt.Sprint(got) {
			t.Errorf("%s = %v, want %v", path, got, want)
		}
	}
}

type fixtureStep struct {
	Name   string            `json:"name"`
	Method string            `json:"method"`
	Path   string            `json:"path"`
	Body   json.RawMessage   `json:"body"`
	Status int               `json:"status"`
	Expect map[string]any    `json:"expect"`
	Save   map[string]string `json:"save"`
}

type fixture struct {
	Client      string        `json:"client"`
	ContentType string        `json:"contentType"`
	Steps       []fixtureStep `json:"steps"`
}

func TestRecordedRequestsOfIdentityProvidersAreServed(t *testing.T) {
	files, err := filepath.Glob("testdata/scim/*.json")
	if err != nil || len(files) < 2 {
		t.Fatalf("fixtures: %v %v", files, err)
	}
	for _, file := range files {
		t.Run(filepath.Base(file), func(t *testing.T) {
			raw, err := os.ReadFile(file)
			if err != nil {
				t.Fatal(err)
			}
			var fx fixture
			if err := json.Unmarshal(raw, &fx); err != nil {
				t.Fatal(err)
			}
			s := newSCIMStack(t)
			token := s.issue(s.alice.cookie, s.one)
			saved := map[string]string{}
			fill := func(in string) string {
				for k, v := range saved {
					in = strings.ReplaceAll(in, "{"+k+"}", v)
				}
				return in
			}
			for _, step := range fx.Steps {
				var body []byte
				if len(step.Body) > 0 {
					body = []byte(fill(string(step.Body)))
				}
				rec := s.callRaw(s.one, token, step.Method, fill(step.Path), body, fx.ContentType)
				if rec.Code != step.Status {
					t.Fatalf("%s: %s %s = %d, want %d: %s", fx.Client, step.Method, step.Path, rec.Code, step.Status, rec.Body)
				}
				if step.Status != http.StatusNoContent && !strings.HasPrefix(rec.Header().Get("Content-Type"), "application/scim+json") {
					t.Errorf("%s: content type %q", step.Name, rec.Header().Get("Content-Type"))
				}
				got := decode(rec)
				for k, v := range step.Expect {
					want := fill(fmt.Sprint(v))
					if _, isText := v.(string); isText {
						subset(t, step.Name+"."+k, want, got[k])
						continue
					}
					subset(t, step.Name+"."+k, jsonRoundTrip(t, fill, v), got[k])
				}
				for name, field := range step.Save {
					saved[name] = fmt.Sprint(got[field])
				}
			}
		})
	}
}

func jsonRoundTrip(t *testing.T, fill func(string) string, v any) any {
	t.Helper()
	raw, err := json.Marshal(v)
	if err != nil {
		t.Fatal(err)
	}
	var out any
	if err := json.Unmarshal([]byte(fill(string(raw))), &out); err != nil {
		t.Fatal(err)
	}
	return out
}

func TestServiceProviderConfigAdvertisesExactlyWhatIsServed(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	rec := s.config(s.one, token)
	cfg := decode(rec)
	subset(t, "config", map[string]any{
		"patch":          map[string]any{"supported": true},
		"filter":         map[string]any{"supported": true, "maxResults": 200},
		"bulk":           map[string]any{"supported": false},
		"sort":           map[string]any{"supported": false},
		"etag":           map[string]any{"supported": false},
		"changePassword": map[string]any{"supported": false},
	}, cfg)
	for _, tail := range []string{"ResourceTypes", "Schemas"} {
		if rec := s.call(s.one, token, http.MethodGet, tail, nil); rec.Code != http.StatusOK || decode(rec)["totalResults"] != float64(2) {
			t.Errorf("%s: %d %s", tail, rec.Code, rec.Body)
		}
	}
}

func TestCreatingAPersonMakesAnAccountWithNoPasswordAndAnIdentity(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	made := s.create(s.one, token, "Dana@Example.Test", "sub-dana")
	dana := idOf(made)
	if made["userName"] != "dana@example.test" || made["active"] != true || made["meta"].(map[string]any)["location"] != fmt.Sprintf("/scim/v2/workspaces/%d/Users/%d", s.one, dana) {
		t.Fatalf("resource: %v", made)
	}
	if source, ok := s.member(s.one, dana); !ok || source != "scim" {
		t.Fatalf("membership: %q %v", source, ok)
	}
	if role := s.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND user_id = ? AND role = 'member'`, s.one, dana); role != 1 {
		t.Fatal("not a member role")
	}
	if n := s.count(`SELECT count(*) FROM users WHERE id = ? AND password_hash = ''`, dana); n != 1 {
		t.Fatal("the account has a password")
	}
	if n := s.count(`SELECT count(*) FROM user_identities WHERE user_id = ? AND issuer = ? AND subject = 'sub-dana'`, dana, scimIdP); n != 1 {
		t.Fatal("no identity bound")
	}
	if n := s.count(`SELECT count(*) FROM spaces WHERE workspace_id = ? AND owner_id = ? AND kind = 'private'`, s.one, dana); n != 1 {
		t.Fatal("no private space")
	}
	if s.provisioned("scim_user_created") != 1 {
		t.Fatalf("events %v", s.events())
	}
	rec := s.call(s.one, token, http.MethodPost, "Users", map[string]any{"userName": "dana@example.test", "externalId": "sub-dana"})
	if rec.Code != http.StatusOK || idOf(decode(rec)) != dana || s.provisioned("scim_user_created") != 1 {
		t.Fatalf("replay: %d %s", rec.Code, rec.Body)
	}
}

func TestCreatingNeverLinksAnAccountByEmailAlone(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	eventsBefore := len(s.events())
	for name, body := range map[string]map[string]any{
		"an account made by an invite": {"userName": "bob@example.com", "externalId": "sub-bob"},
		"the admin's own account":      {"userName": "ALICE@example.com", "externalId": "sub-alice"},
	} {
		rec := s.call(s.one, token, http.MethodPost, "Users", body)
		got := decode(rec)
		if rec.Code != http.StatusConflict || got["detail"] != "scim_user_exists" || got["scimType"] != "uniqueness" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if s.count(`SELECT count(*) FROM user_identities`) != 0 || len(s.events()) != eventsBefore {
		t.Fatal("a refused create changed something")
	}

	first := s.create(s.one, token, "erin@example.test", "sub-erin")
	other := s.call(s.one, token, http.MethodPost, "Users", map[string]any{"userName": "erin@example.test", "externalId": "sub-other"})
	if other.Code != http.StatusConflict || decode(other)["detail"] != "scim_user_exists" {
		t.Fatalf("another identity for a taken email: %d %s", other.Code, other.Body)
	}
	moved := s.call(s.one, token, http.MethodPost, "Users", map[string]any{"userName": "new-address@example.test", "externalId": "sub-erin"})
	if moved.Code != http.StatusOK || idOf(decode(moved)) != idOf(first) || s.count(`SELECT count(*) FROM users WHERE email = 'new-address@example.test'`) != 0 {
		t.Fatalf("the same identity with another email made a second account: %d %s", moved.Code, moved.Body)
	}
}

func TestTheDirectoryOnlySeesMembersItManages(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	managed := idOf(s.create(s.one, token, "frank@example.test", "sub-frank"))
	rec := s.call(s.one, token, http.MethodGet, "Users", nil)
	if got := decode(rec); got["totalResults"] != float64(1) || got["Resources"].([]any)[0].(map[string]any)["id"] != fmt.Sprint(managed) {
		t.Fatalf("list: %s", rec.Body)
	}
	before := s.count(`SELECT count(*) FROM memberships WHERE workspace_id = ?`, s.one)
	eventsBefore := len(s.events())
	for _, manual := range []int64{s.bob.id, s.carol.id, s.alice.id} {
		for _, call := range []struct {
			method string
			body   any
		}{
			{http.MethodGet, nil},
			{http.MethodPatch, map[string]any{"schemas": []string{patchSchema}, "Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}}}},
			{http.MethodPut, map[string]any{"userName": "x@example.test", "active": false}},
			{http.MethodDelete, nil},
		} {
			rec := s.call(s.one, token, call.method, fmt.Sprintf("Users/%d", manual), call.body)
			if rec.Code != http.StatusNotFound || s.detail(rec) != "scim_user_not_found" {
				t.Errorf("%s of a manual member %d: %d %s", call.method, manual, rec.Code, rec.Body)
			}
		}
		filtered := s.call(s.one, token, http.MethodGet, "Users?filter="+url.QueryEscape(`userName eq "bob@example.com"`), nil)
		if decode(filtered)["totalResults"] != float64(0) {
			t.Errorf("a manual member is listed: %s", filtered.Body)
		}
	}
	if s.count(`SELECT count(*) FROM memberships WHERE workspace_id = ? AND source = 'manual'`, s.one) != before-1 || len(s.events()) != eventsBefore {
		t.Fatal("a manual membership changed or an event was recorded")
	}

	if code, body := s.adopt(s.alice.cookie, s.one, s.bob.id, "sub-bob"); code != http.StatusNoContent {
		t.Fatalf("adopt: %d %v", code, body)
	}
	if rec := s.call(s.one, token, http.MethodGet, fmt.Sprintf("Users/%d", s.bob.id), nil); rec.Code != http.StatusOK || decode(rec)["externalId"] != "sub-bob" {
		t.Fatalf("an adopted member: %d %s", rec.Code, rec.Body)
	}
}

func TestAnAdminHandsAMemberToTheDirectoryAndOnlyAnAdminMay(t *testing.T) {
	s := newSCIMStack(t)
	_ = s.issue(s.alice.cookie, s.one)
	access, _ := s.newToken(s.alice.cookie, s.one, "admin")
	if code, _ := s.adopt(s.bob.cookie, s.one, s.carol.id, "sub-carol"); code != http.StatusForbidden {
		t.Errorf("a member: %d", code)
	}
	if code, _ := s.adopt("", s.one, s.carol.id, "sub-carol"); code != http.StatusUnauthorized {
		t.Errorf("nobody: %d", code)
	}
	if code, _ := s.adopt(s.carol.cookie, s.two, s.carol.id, "sub-carol"); code != http.StatusNotFound {
		t.Errorf("an outsider: %d", code)
	}
	rec := s.request(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/scim/members/%d", s.one, s.carol.id), map[string]any{"external_id": "sub-carol"}, bearer(access))
	if rec.Code != http.StatusForbidden || decode(rec)["code"] != "token_refused" {
		t.Errorf("an access token: %d %s", rec.Code, rec.Body)
	}
	if code, body := s.adopt(s.alice.cookie, s.one, 9999, "sub-x"); code != http.StatusNotFound || body["code"] != "member_not_found" {
		t.Errorf("a stranger: %d %v", code, body)
	}
	if s.count(`SELECT count(*) FROM scim_users`) != 0 || s.count(`SELECT count(*) FROM audit_events WHERE action = 'scim_user_adopted'`) != 0 {
		t.Fatal("a refused hand-over changed something")
	}

	if code, body := s.adopt(s.alice.cookie, s.one, s.carol.id, "sub-carol"); code != http.StatusNoContent {
		t.Fatalf("adopt: %d %v", code, body)
	}
	if code, _ := s.adopt(s.alice.cookie, s.one, s.carol.id, "sub-carol"); code != http.StatusNoContent {
		t.Fatalf("adopt again: %d", code)
	}
	if source, _ := s.member(s.one, s.carol.id); source != "scim" || s.count(`SELECT count(*) FROM audit_events WHERE action = 'scim_user_adopted' AND actor_id = ? AND actor_kind = 'user'`, s.alice.id) != 1 {
		t.Fatalf("source %q, events %v", source, s.events())
	}
	if code, body := s.adopt(s.alice.cookie, s.one, s.bob.id, "sub-carol"); code != http.StatusConflict || body["code"] != "scim_user_exists" {
		t.Errorf("an identity of someone else: %d %v", code, body)
	}
	if source, _ := s.member(s.one, s.bob.id); source != "manual" {
		t.Error("a refused hand-over changed the membership")
	}
}

func TestDeactivatingEndsAccessInThisWorkspaceAndDisablesOnlyALastWorkspace(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	access, _ := s.newToken(s.bob.cookie, s.one, "bob-token")
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, s.two, s.carol.id)
	if code, body := s.adopt(s.alice.cookie, s.one, s.bob.id, "sub-bob"); code != http.StatusNoContent {
		t.Fatalf("adopt bob: %d %v", code, body)
	}
	if code, body := s.adopt(s.alice.cookie, s.one, s.carol.id, "sub-carol"); code != http.StatusNoContent {
		t.Fatalf("adopt carol: %d %v", code, body)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, "/api/me", nil); code != http.StatusOK {
		t.Fatalf("bob before: %d", code)
	}
	manualSpaces := s.count(`SELECT count(*) FROM space_members sm JOIN spaces sp ON sp.id = sm.space_id WHERE sp.workspace_id = ? AND sm.user_id = ? AND sm.source = 'manual'`, s.one, s.bob.id)
	if manualSpaces == 0 {
		t.Fatal("bob has no manual shared space grant")
	}
	conversations := s.count(`SELECT count(*) FROM conversation_members cm JOIN conversations c ON c.id = cm.conversation_id WHERE c.workspace_id = ? AND cm.user_id = ?`, s.one, s.bob.id)

	if rec := s.patchActive(s.one, token, s.carol.id, false); rec.Code != http.StatusOK || decode(rec)["active"] != false {
		t.Fatalf("deactivate carol: %d %s", rec.Code, rec.Body)
	}
	if _, ok := s.member(s.one, s.carol.id); ok || s.disabled(s.carol.id) {
		t.Fatalf("carol: member there %v, disabled %v", ok, s.disabled(s.carol.id))
	}
	if _, ok := s.member(s.two, s.carol.id); !ok {
		t.Fatal("carol lost her other workspace")
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, "/api/me", nil); code != http.StatusOK {
		t.Fatalf("carol's session in her other workspace: %d", code)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", s.one), nil); code == http.StatusOK {
		t.Fatal("carol still reads the workspace she was removed from")
	}
	if s.count(`SELECT count(*) FROM users WHERE id = ?`, s.carol.id) != 1 {
		t.Fatal("the account was deleted")
	}

	rec := s.patchActive(s.one, token, s.bob.id, "False")
	if rec.Code != http.StatusOK || decode(rec)["active"] != false {
		t.Fatalf("deactivate bob: %d %s", rec.Code, rec.Body)
	}
	if _, ok := s.member(s.one, s.bob.id); ok || !s.disabled(s.bob.id) {
		t.Fatalf("bob: member there %v, disabled %v", ok, s.disabled(s.bob.id))
	}
	if s.count(`SELECT count(*) FROM sessions WHERE user_id = ?`, s.bob.id) != 0 {
		t.Fatal("bob's sessions stayed")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, "/api/me", nil); code != http.StatusUnauthorized {
		t.Fatalf("bob's session: %d", code)
	}
	if code, _ := s.api(access, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/spaces", s.one), nil); code != http.StatusUnauthorized && code != http.StatusForbidden {
		t.Fatalf("bob's access token: %d", code)
	}
	if s.count(`SELECT count(*) FROM access_tokens WHERE user_id = ? AND workspace_id = ?`, s.bob.id, s.one) != 0 {
		t.Fatal("bob's access tokens stayed")
	}
	if s.count(`SELECT count(*) FROM space_members sm JOIN spaces sp ON sp.id = sm.space_id WHERE sp.workspace_id = ? AND sm.user_id = ?`, s.one, s.bob.id) != 0 {
		t.Fatal("bob kept a shared space grant")
	}
	if got := s.count(`SELECT count(*) FROM conversation_members cm JOIN conversations c ON c.id = cm.conversation_id WHERE c.workspace_id = ? AND cm.user_id = ?`, s.one, s.bob.id); got != 0 || conversations < got {
		t.Fatalf("conversation shares %d -> %d", conversations, got)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'scim_user_removed' AND target_id = ?`, s.bob.id).Scan(&details); err != nil {
		t.Fatal(err)
	}
	var got map[string]any
	_ = json.Unmarshal([]byte(details), &got)
	if got["account_disabled"] != true || got["logins_ended"] != float64(1) || got["manual_spaces_removed"] != float64(manualSpaces) {
		t.Fatalf("details %v", got)
	}
	for _, action := range []string{"scim_user_removed", "access_token_revoked", "space_member_removed"} {
		if s.provisioned(action) == 0 {
			t.Errorf("%s isn't recorded as the provisioning client's", action)
		}
	}
	if s.count(`SELECT count(*) FROM audit_events WHERE actor_kind = 'provisioning' AND actor_id IS NOT NULL`) != 0 {
		t.Error("a provisioning event names a person")
	}

	rec = s.patchActive(s.one, token, s.bob.id, true)
	if rec.Code != http.StatusOK || decode(rec)["active"] != true {
		t.Fatalf("reactivate bob: %d %s", rec.Code, rec.Body)
	}
	if source, ok := s.member(s.one, s.bob.id); !ok || source != "scim" || s.disabled(s.bob.id) {
		t.Fatalf("bob after: %q %v disabled %v", source, ok, s.disabled(s.bob.id))
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, "/api/me", nil); code != http.StatusUnauthorized {
		t.Fatal("a session that ended came back")
	}
	if s.count(`SELECT count(*) FROM space_members sm JOIN spaces sp ON sp.id = sm.space_id WHERE sp.workspace_id = ? AND sm.user_id = ?`, s.one, s.bob.id) != 0 {
		t.Fatal("a shared space grant came back")
	}
	if s.provisioned("scim_user_enabled") != 1 {
		t.Fatalf("events %v", s.events())
	}
}

func TestDeactivatingAndDeletingNeverLeaveAWorkspaceWithoutAnAdmin(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	if code, body := s.adopt(s.alice.cookie, s.one, s.alice.id, "sub-alice"); code != http.StatusNoContent {
		t.Fatalf("adopt: %d %v", code, body)
	}
	before := s.events()
	for name, rec := range map[string]*httptest.ResponseRecorder{
		"deactivating": s.patchActive(s.one, token, s.alice.id, false),
		"deleting":     s.call(s.one, token, http.MethodDelete, fmt.Sprintf("Users/%d", s.alice.id), nil),
	} {
		if rec.Code != http.StatusConflict || s.detail(rec) != "scim_last_admin" {
			t.Errorf("%s the last admin: %d %s", name, rec.Code, rec.Body)
		}
	}
	if _, ok := s.member(s.one, s.alice.id); !ok || s.disabled(s.alice.id) {
		t.Fatal("the last admin was removed or disabled")
	}
	if s.count(`SELECT count(*) FROM scim_users WHERE user_id = ?`, s.alice.id) != 1 {
		t.Fatal("the directory's resource of the last admin was dropped")
	}
	if got := s.events(); len(got) != len(before)+2 || s.provisioned("scim_sync_refused") != 2 || s.provisioned("scim_user_removed") != 0 {
		t.Fatalf("events %v", got)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, "/api/me", nil); code != http.StatusOK {
		t.Fatalf("the admin's session: %d", code)
	}

	s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.one, s.bob.id)
	if rec := s.patchActive(s.one, token, s.alice.id, false); rec.Code != http.StatusOK {
		t.Fatalf("with another admin: %d %s", rec.Code, rec.Body)
	}
}

func TestDeleteDropsTheResourceAndAPostWithTheSameIdentityAddsThePersonBack(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	made := s.create(s.one, token, "gina@example.test", "sub-gina")
	gina := idOf(made)
	if rec := s.patchActive(s.one, token, gina, false); rec.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", rec.Code, rec.Body)
	}
	if rec := s.patchActive(s.one, token, gina, false); rec.Code != http.StatusOK || s.provisioned("scim_user_removed") != 1 {
		t.Fatalf("deactivating again: %d, events %v", rec.Code, s.events())
	}
	back := s.call(s.one, token, http.MethodPost, "Users", map[string]any{"userName": "gina@example.test", "externalId": "sub-gina", "active": true})
	if back.Code != http.StatusOK || idOf(decode(back)) != gina || decode(back)["active"] != true || s.provisioned("scim_user_enabled") != 1 {
		t.Fatalf("a post of the same identity: %d %s", back.Code, back.Body)
	}
	if rec := s.call(s.one, token, http.MethodDelete, fmt.Sprintf("Users/%d", gina), nil); rec.Code != http.StatusNoContent {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, ok := s.member(s.one, gina); ok || s.count(`SELECT count(*) FROM users WHERE id = ?`, gina) != 1 || s.count(`SELECT count(*) FROM scim_users WHERE user_id = ? AND deleted_at IS NULL`, gina) != 0 {
		t.Fatal("a delete removed the account or kept the resource")
	}
	if rec := s.call(s.one, token, http.MethodGet, fmt.Sprintf("Users/%d", gina), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("a deleted resource is read: %d", rec.Code)
	}
	if rec := s.call(s.one, token, http.MethodDelete, fmt.Sprintf("Users/%d", gina), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("delete again: %d", rec.Code)
	}
	again := s.call(s.one, token, http.MethodPost, "Users", map[string]any{"userName": "gina@example.test", "externalId": "sub-gina"})
	if again.Code != http.StatusCreated || idOf(decode(again)) != gina {
		t.Fatalf("after a delete: %d %s", again.Code, again.Body)
	}
}

func TestOneWorkspacesTokenNeverReachesAnotherWorkspacesUsers(t *testing.T) {
	s := newSCIMStack(t)
	one := s.issue(s.alice.cookie, s.one)
	two := s.issue(s.alice.cookie, s.two)
	inOne := idOf(s.create(s.one, one, "hana@example.test", "sub-hana"))
	inTwo := idOf(s.create(s.two, two, "ivan@example.test", "sub-ivan"))
	eventsBefore := len(s.events())

	for _, call := range []struct {
		method string
		body   any
	}{
		{http.MethodGet, nil},
		{http.MethodPut, map[string]any{"userName": "x@example.test", "active": false}},
		{http.MethodPatch, map[string]any{"schemas": []string{patchSchema}, "Operations": []map[string]any{{"op": "replace", "path": "active", "value": false}}}},
		{http.MethodDelete, nil},
	} {
		if rec := s.call(s.one, one, call.method, fmt.Sprintf("Users/%d", inTwo), call.body); rec.Code != http.StatusNotFound || s.detail(rec) != "scim_user_not_found" {
			t.Errorf("%s another workspace's user: %d %s", call.method, rec.Code, rec.Body)
		}
		if rec := s.call(s.two, one, call.method, fmt.Sprintf("Users/%d", inTwo), call.body); rec.Code != http.StatusUnauthorized || s.detail(rec) != "scim_token_required" {
			t.Errorf("%s with the wrong workspace's token: %d %s", call.method, rec.Code, rec.Body)
		}
	}
	if rec := s.call(s.one, one, http.MethodGet, "Users", nil); decode(rec)["totalResults"] != float64(1) || strings.Contains(rec.Body.String(), "ivan@") {
		t.Fatalf("a list shows another workspace's user: %s", rec.Body)
	}
	if rec := s.call(s.one, one, http.MethodGet, "Users?filter="+url.QueryEscape(`userName eq "ivan@example.test"`), nil); decode(rec)["totalResults"] != float64(0) {
		t.Fatalf("a filter finds another workspace's user: %s", rec.Body)
	}
	if _, ok := s.member(s.two, inTwo); !ok || len(s.events()) != eventsBefore {
		t.Fatal("another workspace's user changed")
	}
	if _, ok := s.member(s.one, inOne); !ok {
		t.Fatal("this workspace's user changed")
	}
}

func TestAWorkspaceTokenNeverChangesTheProfileOfSomeoneWhoBelongsElsewhere(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	jules := idOf(s.create(s.one, token, "jules@example.test", "sub-jules"))
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, s.two, jules)
	rec := s.call(s.one, token, http.MethodPatch, fmt.Sprintf("Users/%d", jules), map[string]any{
		"schemas": []string{patchSchema}, "Operations": []map[string]any{
			{"op": "replace", "path": "displayName", "value": "Renamed"}, {"op": "replace", "path": "userName", "value": "other@example.test"}},
	})
	if rec.Code != http.StatusOK || decode(rec)["userName"] != "jules@example.test" || decode(rec)["displayName"] != "Person sub-jules" {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if s.provisioned("scim_user_updated") != 0 {
		t.Fatal("an ignored change was audited")
	}

	solo := idOf(s.create(s.one, token, "kai@example.test", "sub-kai"))
	rec = s.call(s.one, token, http.MethodPut, fmt.Sprintf("Users/%d", solo), map[string]any{
		"userName": "kai.new@example.test", "externalId": "sub-kai", "displayName": "Kai New", "active": true})
	if rec.Code != http.StatusOK || decode(rec)["userName"] != "kai.new@example.test" || decode(rec)["displayName"] != "Kai New" {
		t.Fatalf("a replace: %d %s", rec.Code, rec.Body)
	}
	events := s.actions("scim_user_updated")
	if len(events) != 1 || !strings.Contains(events[0], `"fields":["email","name"]`) {
		t.Fatalf("events %v", events)
	}
	if rec := s.call(s.one, token, http.MethodPut, fmt.Sprintf("Users/%d", solo), map[string]any{"userName": "kai.new@example.test", "externalId": "another"}); rec.Code != http.StatusBadRequest || decode(rec)["scimType"] != "mutability" {
		t.Fatalf("a changed externalId: %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(s.one, token, http.MethodPut, fmt.Sprintf("Users/%d", solo), map[string]any{"userName": "bob@example.com"}); rec.Code != http.StatusConflict || decode(rec)["detail"] != "scim_user_exists" {
		t.Fatalf("an email that is taken: %d %s", rec.Code, rec.Body)
	}
}

func TestListingFiltersAndPagesAndRefusesEveryOtherFilter(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	for i := range 3 {
		s.create(s.one, token, fmt.Sprintf("p%d@example.test", i), fmt.Sprintf("sub-%d", i))
	}
	page := decode(s.call(s.one, token, http.MethodGet, "Users?startIndex=2&count=1", nil))
	if page["totalResults"] != float64(3) || page["startIndex"] != float64(2) || page["itemsPerPage"] != float64(1) || len(page["Resources"].([]any)) != 1 {
		t.Fatalf("page: %v", page)
	}
	if none := decode(s.call(s.one, token, http.MethodGet, "Users?count=0", nil)); none["totalResults"] != float64(3) || len(none["Resources"].([]any)) != 0 {
		t.Fatalf("count 0: %v", none)
	}
	for _, filter := range []string{
		`externalId eq "sub-1"`, `userName co "p1"`, `userName eq "a" and active eq true`, `active eq true`, `userName eq p1`, `userName ne "p1@example.test"`,
	} {
		rec := s.call(s.one, token, http.MethodGet, "Users?filter="+url.QueryEscape(filter), nil)
		got := decode(rec)
		if rec.Code != http.StatusBadRequest || got["scimType"] != "invalidFilter" || got["detail"] != "scim_invalid" {
			t.Errorf("filter %q: %d %s", filter, rec.Code, rec.Body)
		}
	}
	for _, filter := range []string{`userName eq "P1@EXAMPLE.test"`, `USERNAME EQ "p1@example.test"`} {
		if got := decode(s.call(s.one, token, http.MethodGet, "Users?filter="+url.QueryEscape(filter), nil)); got["totalResults"] != float64(1) {
			t.Errorf("filter %q: %v", filter, got)
		}
	}
	if rec := s.call(s.one, token, http.MethodGet, "Users?startIndex=x", nil); rec.Code != http.StatusBadRequest {
		t.Errorf("a bad startIndex: %d", rec.Code)
	}
}

func TestBadBodiesAreSCIMErrorsAndChangeNothing(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	made := idOf(s.create(s.one, token, "lena@example.test", "sub-lena"))
	eventsBefore := len(s.events())
	for name, tc := range map[string]struct {
		method, tail string
		body         any
		status       int
		scimType     string
	}{
		"no userName":                    {http.MethodPost, "Users", map[string]any{"externalId": "x"}, 400, "invalidValue"},
		"no externalId":                  {http.MethodPost, "Users", map[string]any{"userName": "m@example.test"}, 400, "invalidValue"},
		"a userName that isn't an email": {http.MethodPost, "Users", map[string]any{"userName": "not an email", "externalId": "x"}, 400, "invalidValue"},
		"a bad active":                   {http.MethodPost, "Users", map[string]any{"userName": "m@example.test", "externalId": "x", "active": "maybe"}, 400, "invalidValue"},
		"not JSON":                       {http.MethodPost, "Users", []byte("{"), 400, "invalidSyntax"},
		"no operations":                  {http.MethodPatch, fmt.Sprintf("Users/%d", made), map[string]any{"schemas": []string{patchSchema}}, 400, "invalidSyntax"},
		"an unknown op":                  {http.MethodPatch, fmt.Sprintf("Users/%d", made), map[string]any{"Operations": []map[string]any{{"op": "move", "path": "active", "value": true}}}, 400, "invalidSyntax"},
		"a bad active in a path":         {http.MethodPatch, fmt.Sprintf("Users/%d", made), map[string]any{"Operations": []map[string]any{{"op": "replace", "path": "active", "value": 3}}}, 400, "invalidValue"},
		"a bad name":                     {http.MethodPatch, fmt.Sprintf("Users/%d", made), map[string]any{"Operations": []map[string]any{{"op": "replace", "path": "displayName", "value": "a\u0000b"}}}, 400, "invalidValue"},
		"an id that isn't one":           {http.MethodGet, "Users/abc", nil, 404, ""},
	} {
		rec := s.call(s.one, token, tc.method, tc.tail, tc.body)
		got := decode(rec)
		s.detail(rec)
		var want any
		if tc.scimType != "" {
			want = tc.scimType
		}
		if rec.Code != tc.status || got["scimType"] != want {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if len(s.events()) != eventsBefore || s.count(`SELECT count(*) FROM users WHERE email = 'm@example.test'`) != 0 {
		t.Fatal("a refused request changed something")
	}
}

func TestAFailedAuditWriteKeepsAPersonInTheWorkspace(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	made := idOf(s.create(s.one, token, "mia@example.test", "sub-mia"))
	s.exec(`CREATE TRIGGER audit_refuses_removal BEFORE INSERT ON audit_events WHEN NEW.action = 'scim_user_removed' BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	if rec := s.patchActive(s.one, token, made, false); rec.Code != http.StatusInternalServerError {
		t.Fatalf("deactivate: %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(s.one, token, http.MethodDelete, fmt.Sprintf("Users/%d", made), nil); rec.Code != http.StatusInternalServerError {
		t.Fatalf("delete: %d %s", rec.Code, rec.Body)
	}
	if _, ok := s.member(s.one, made); !ok || s.disabled(made) || s.count(`SELECT count(*) FROM scim_users WHERE user_id = ?`, made) != 1 {
		t.Fatal("a change whose audit write failed was kept")
	}
}

func TestProvisioningEventsShowAsTheProvisioningClientInTheAuditLog(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	s.create(s.one, token, "nora@example.test", "sub-nora")
	code, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/audit?action=scim_user_created", s.one), nil)
	events, _ := body["events"].([]any)
	if code != http.StatusOK || len(events) != 1 {
		t.Fatalf("%d %v", code, body)
	}
	event := events[0].(map[string]any)
	if event["actor_kind"] != "provisioning" || event["actor_id"] != nil || event["actor"] != nil {
		t.Fatalf("%v", event)
	}
	_, body = s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/audit?action=scim_token_created", s.one), nil)
	if first := body["events"].([]any)[0].(map[string]any); first["actor_kind"] != "user" || first["actor_id"] == nil {
		t.Fatalf("an admin's event: %v", first)
	}
}

func TestACreateNeedsExactlyOneSingleSignOnProvider(t *testing.T) {
	second := auth.SSOProvider{ID: "other", Name: "Other", Issuer: "https://other.example.test", ClientID: "c", ClientSecret: "s"}
	first := auth.SSOProvider{ID: "idp", Name: "IdP", Issuer: scimIdP, ClientID: "c", ClientSecret: "s"}
	for name, providers := range map[string][]auth.SSOProvider{"none": nil, "two": {first, second}} {
		s := newSCIMStackWith(t, providers)
		token := s.issue(s.alice.cookie, s.one)
		eventsBefore := len(s.events())
		rec := s.call(s.one, token, http.MethodPost, "Users", map[string]any{"userName": "o@example.test", "externalId": "x"})
		if rec.Code != http.StatusConflict || s.detail(rec) != "scim_provider_required" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
		if code, body := s.adopt(s.alice.cookie, s.one, s.bob.id, "x"); code != http.StatusConflict || body["code"] != "scim_provider_required" {
			t.Errorf("%s adopt: %d %v", name, code, body)
		}
		if rec := s.call(s.one, token, http.MethodGet, "Users", nil); rec.Code != http.StatusOK {
			t.Errorf("%s list: %d", name, rec.Code)
		}
		if len(s.events()) != eventsBefore || s.count(`SELECT count(*) FROM users WHERE email = 'o@example.test'`) != 0 {
			t.Errorf("%s: a refused create changed something", name)
		}
	}
}

func TestAPersonWhoComesBackAsAManualMemberStopsBeingTheDirectorys(t *testing.T) {
	s := newSCIMStack(t)
	token := s.issue(s.alice.cookie, s.one)
	back := idOf(s.create(s.one, token, "omar@example.test", "sub-omar"))
	if rec := s.patchActive(s.one, token, back, false); rec.Code != http.StatusOK {
		t.Fatalf("deactivate: %d %s", rec.Code, rec.Body)
	}
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, s.one, back)
	eventsBefore := len(s.events())

	if rec := s.call(s.one, token, http.MethodGet, fmt.Sprintf("Users/%d", back), nil); rec.Code != http.StatusNotFound {
		t.Errorf("get: %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(s.one, token, http.MethodGet, "Users", nil); decode(rec)["totalResults"] != float64(0) {
		t.Errorf("list: %s", rec.Body)
	}
	if rec := s.patchActive(s.one, token, back, false); rec.Code != http.StatusNotFound {
		t.Errorf("patch: %d %s", rec.Code, rec.Body)
	}
	if rec := s.call(s.one, token, http.MethodDelete, fmt.Sprintf("Users/%d", back), nil); rec.Code != http.StatusNotFound {
		t.Errorf("delete: %d %s", rec.Code, rec.Body)
	}
	rec := s.call(s.one, token, http.MethodPost, "Users", map[string]any{"userName": "omar@example.test", "externalId": "sub-omar"})
	if rec.Code != http.StatusConflict || decode(rec)["detail"] != "scim_user_exists" {
		t.Errorf("post: %d %s", rec.Code, rec.Body)
	}
	if source, ok := s.member(s.one, back); !ok || source != "manual" || len(s.events()) != eventsBefore {
		t.Fatalf("the manual membership changed: %q %v", source, ok)
	}
}

func TestAnAdminHandsOverOnlyAMemberWhoseEveryWorkspaceTheyAdminister(t *testing.T) {
	s := newSCIMStack(t)
	s.exec(`INSERT INTO workspaces (name) VALUES ('Three')`)
	three := s.scalar(`SELECT id FROM workspaces WHERE name = 'Three'`)
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, three, s.carol.id)
	code, body := s.adopt(s.alice.cookie, s.one, s.carol.id, "attacker-sub")
	if code != http.StatusForbidden || body["code"] != "scim_adopt_elsewhere" {
		t.Fatalf("a member of a workspace the admin doesn't administer: %d %v", code, body)
	}
	if s.count(`SELECT count(*) FROM user_identities WHERE user_id = ?`, s.carol.id) != 0 || s.count(`SELECT count(*) FROM scim_users`) != 0 {
		t.Fatal("a refused hand-over bound an identity")
	}
	if source, _ := s.member(s.one, s.carol.id); source != "manual" {
		t.Fatal("a refused hand-over changed the membership")
	}
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin')`, three, s.alice.id)
	if code, body := s.adopt(s.alice.cookie, s.one, s.carol.id, "sub-carol"); code != http.StatusNoContent {
		t.Fatalf("an admin of both: %d %v", code, body)
	}
}

func TestAnotherWorkspacesTokenNeverTakesOverAPersonItsDirectoryDoesNotHold(t *testing.T) {
	s := newSCIMStack(t)
	one := s.issue(s.alice.cookie, s.one)
	two := s.issue(s.alice.cookie, s.two)
	victim := idOf(s.create(s.two, two, "victim@example.test", "sub-victim"))
	rec := s.call(s.one, one, http.MethodPost, "Users", map[string]any{"userName": "other@example.test", "externalId": "sub-victim"})
	if rec.Code != http.StatusConflict || s.detail(rec) != "scim_user_exists" || strings.Contains(rec.Body.String(), "victim") {
		t.Fatalf("the identity of another workspace's person: %d %s", rec.Code, rec.Body)
	}
	if _, ok := s.member(s.one, victim); ok || s.count(`SELECT count(*) FROM scim_users WHERE workspace_id = ?`, s.one) != 0 {
		t.Fatal("a refused create joined the person or gave this workspace the resource")
	}
	if rec := s.call(s.one, one, http.MethodGet, fmt.Sprintf("Users/%d", victim), nil); rec.Code != http.StatusNotFound {
		t.Fatalf("the person is readable: %d %s", rec.Code, rec.Body)
	}
}
