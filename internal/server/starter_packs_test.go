package server

import (
	"fmt"
	"net/http"
	"sort"
	"strings"
	"sync"
	"testing"

	"taskto.ai/taskto/internal/apierr"
)

const starterPackID = "team-basics"

func starterPacksPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/starter-packs%s", ws, tail)
}

func (s *stack) packItems(t *testing.T) []string {
	t.Helper()
	code, body := s.browser(s.alice.cookie, http.MethodPost, starterPacksPath(s.two, "/"+starterPackID+"/preview"), map[string]any{"locale": "en", "selected": []string{}})
	if code != http.StatusOK {
		t.Fatalf("preview = %d %v", code, body)
	}
	var keys []string
	for _, it := range body["items"].([]any) {
		keys = append(keys, it.(map[string]any)["key"].(string))
	}
	if len(keys) == 0 {
		t.Fatal("the bundled pack has no items")
	}
	return keys
}

func (s *stack) packDigest(ws int64, selected []string) string {
	s.t.Helper()
	code, body := s.browser(s.alice.cookie, http.MethodPost, starterPacksPath(ws, "/"+starterPackID+"/preview"), map[string]any{"locale": "en", "selected": selected})
	if code != http.StatusOK {
		s.t.Fatalf("preview = %d %v", code, body)
	}
	return body["digest"].(string)
}

func (s *stack) packApply(cookie string, ws int64, selected []string, digest string) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPost, starterPacksPath(ws, "/"+starterPackID+"/apply"), map[string]any{"locale": "en", "selected": selected, "digest": digest})
}

var starterPackTables = []string{
	"spaces", "boards", "apps", "skills", "starter_pack_applications", "starter_pack_items", "audit_events",
}

func (s *stack) packTables() map[string]int64 {
	out := map[string]int64{}
	for _, t := range starterPackTables {
		out[t] = s.scalar(`SELECT COUNT(*) FROM ` + t)
	}
	return out
}

func (s *stack) wantSameTables(before map[string]int64) {
	s.t.Helper()
	after := s.packTables()
	for table, n := range before {
		if after[table] != n {
			s.t.Errorf("%s: %d rows before, %d after", table, n, after[table])
		}
	}
}

func (s *stack) packAudits() int64 {
	return s.scalar(`SELECT COUNT(*) FROM audit_events WHERE action = 'starter_pack_applied'`)
}

func TestStarterPackRoutesAreAdminOnly(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	keys := s.packItems(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "ci")
	bobsOwn := s.createWorkspace(s.bob.cookie, "Bob's")
	routes := []struct {
		method, tail string
		body         map[string]any
	}{
		{http.MethodGet, "", nil},
		{http.MethodPost, "/" + starterPackID + "/preview", map[string]any{"locale": "en", "selected": keys}},
		{http.MethodPost, "/" + starterPackID + "/apply", map[string]any{"locale": "en", "selected": keys, "digest": "x"}},
	}
	for _, r := range routes {
		name := r.method + " " + r.tail
		if code, body := s.browser(s.bob.cookie, r.method, starterPacksPath(s.one, r.tail), r.body); code != http.StatusForbidden || body["code"] != string(apierr.CodeAdminOnly) {
			t.Errorf("%s as a member = %d %v", name, code, body)
		}
		if code, body := s.api(token, r.method, starterPacksPath(s.one, r.tail), r.body); code != http.StatusForbidden || body["code"] != "token_refused" {
			t.Errorf("%s with a token = %d %v", name, code, body)
		}
		if code, body := s.browser(s.carol.cookie, r.method, starterPacksPath(s.two, r.tail), r.body); code != http.StatusNotFound || body["code"] != "workspace_not_found" {
			t.Errorf("%s as an outsider = %d %v", name, code, body)
		}
		if code, body := s.browser(s.bob.cookie, r.method, starterPacksPath(s.two, r.tail), r.body); code != http.StatusNotFound || body["code"] != "workspace_not_found" {
			t.Errorf("%s as another workspace's admin = %d %v", name, code, body)
		}
		if code, body := s.browser(s.bob.cookie, r.method, starterPacksPath(bobsOwn, r.tail), r.body); code == http.StatusNotFound || code == http.StatusForbidden && body["code"] == string(apierr.CodeAdminOnly) {
			t.Errorf("%s as the admin of one's own workspace = %d %v", name, code, body)
		}
		if rec := s.request(r.method, starterPacksPath(s.one, r.tail), r.body, sameOrigin("")); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s without a session = %d", name, rec.Code)
		}
	}
	if s.scalar(`SELECT COUNT(*) FROM starter_pack_items WHERE workspace_id IN (?, ?)`, s.one, s.two) != 0 {
		t.Error("a refused request made something")
	}
}

func TestPreviewRouteWritesNothingAndAuditsNothing(t *testing.T) {
	s := newStack(t)
	keys := s.packItems(t)
	before := s.packTables()
	for i := 0; i < 3; i++ {
		code, body := s.browser(s.alice.cookie, http.MethodPost, starterPacksPath(s.two, "/"+starterPackID+"/preview"), map[string]any{"locale": "pt-BR", "selected": keys})
		if code != http.StatusOK || body["digest"] == "" {
			t.Fatalf("preview = %d %v", code, body)
		}
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, starterPacksPath(s.two, ""), nil); code != http.StatusOK {
		t.Fatalf("list = %d %v", code, body)
	}
	s.wantSameTables(before)
	if n := s.packAudits(); n != 0 {
		t.Fatalf("%d starter_pack_applied events", n)
	}
}

func TestApplyRouteAuditsOnceAndARefusedApplyAuditsNone(t *testing.T) {
	s := newStack(t)
	keys := s.packItems(t)
	digest := s.packDigest(s.two, keys)
	before := s.packTables()
	refused := []struct {
		name   string
		cookie string
		pack   string
		body   map[string]any
		code   int
		err    string
	}{
		{"a wrong digest", s.alice.cookie, starterPackID, map[string]any{"locale": "en", "selected": keys, "digest": "0"}, http.StatusConflict, "starter_pack_changed"},
		{"an unknown item", s.alice.cookie, starterPackID, map[string]any{"locale": "en", "selected": []string{"nope"}, "digest": digest}, http.StatusBadRequest, "starter_pack_item"},
		{"an unknown language", s.alice.cookie, starterPackID, map[string]any{"locale": "fr", "selected": keys, "digest": digest}, http.StatusBadRequest, "starter_pack_locale"},
		{"an unknown pack", s.alice.cookie, "nope", map[string]any{"locale": "en", "selected": keys, "digest": digest}, http.StatusNotFound, "starter_pack_not_found"},
		{"an unknown field", s.alice.cookie, starterPackID, map[string]any{"locale": "en", "selected": keys, "digest": digest, "extra": 1}, http.StatusBadRequest, "invalid_json"},
		{"a member", s.bob.cookie, starterPackID, map[string]any{"locale": "en", "selected": keys, "digest": digest}, http.StatusForbidden, "admin_only"},
	}
	for _, c := range refused {
		path := starterPacksPath(s.two, "/"+c.pack+"/apply")
		if c.cookie == s.bob.cookie {
			path = starterPacksPath(s.one, "/"+c.pack+"/apply")
		}
		code, body := s.browser(c.cookie, http.MethodPost, path, c.body)
		if code != c.code || body["code"] != c.err {
			t.Errorf("%s = %d %v, want %d %s", c.name, code, body, c.code, c.err)
		}
	}
	s.wantSameTables(before)
	if n := s.packAudits(); n != 0 {
		t.Fatalf("a refused apply audited %d events", n)
	}
	code, body := s.packApply(s.alice.cookie, s.two, keys, digest)
	if code != http.StatusOK || body["created"].(float64) == 0 {
		t.Fatalf("apply = %d %v", code, body)
	}
	if n := s.packAudits(); n != 1 {
		t.Fatalf("an apply audited %d events, want 1", n)
	}
	if code, body = s.packApply(s.alice.cookie, s.two, keys, s.packDigest(s.two, keys)); code != http.StatusOK || body["created"].(float64) != 0 {
		t.Fatalf("second apply = %d %v", code, body)
	}
	if n := s.packAudits(); n != 1 {
		t.Fatalf("a second apply audited again: %d events", n)
	}
}

func TestStarterPackListNeverShowsAnotherWorkspacesLedger(t *testing.T) {
	s := newStack(t)
	keys := s.packItems(t)
	if code, body := s.packApply(s.alice.cookie, s.two, keys, s.packDigest(s.two, keys)); code != http.StatusOK {
		t.Fatalf("apply = %d %v", code, body)
	}
	applied := func(ws int64) (done, total int) {
		code, body := s.browser(s.alice.cookie, http.MethodGet, starterPacksPath(ws, ""), nil)
		if code != http.StatusOK {
			t.Fatalf("list = %d %v", code, body)
		}
		for _, p := range body["packs"].([]any) {
			for _, it := range p.(map[string]any)["items"].([]any) {
				total++
				if it.(map[string]any)["applied"] == true {
					done++
				}
			}
		}
		return done, total
	}
	if done, total := applied(s.two); done == 0 || done != total {
		t.Fatalf("the workspace that applied the pack shows %d of %d applied", done, total)
	}
	if done, total := applied(s.one); done != 0 || total == 0 {
		t.Fatalf("another workspace shows %d of %d applied", done, total)
	}
}

func TestApplyRouteIsIdempotent(t *testing.T) {
	s := newStack(t)
	keys := s.packItems(t)
	digest := s.packDigest(s.two, keys)
	var wg sync.WaitGroup
	codes := make([]int, 2)
	bodies := make([]map[string]any, 2)
	start := make(chan struct{})
	for i := range codes {
		wg.Add(1)
		go func() {
			defer wg.Done()
			<-start
			codes[i], bodies[i] = s.packApply(s.alice.cookie, s.two, keys, digest)
		}()
	}
	close(start)
	wg.Wait()
	made := 0
	for i, code := range codes {
		switch {
		case code == http.StatusOK:
			made++
		case code == http.StatusConflict && (bodies[i]["code"] == "starter_pack_busy" || bodies[i]["code"] == "starter_pack_changed"):
		default:
			t.Fatalf("request %d = %d %v", i, code, bodies[i])
		}
	}
	if made == 0 {
		t.Fatalf("neither request applied: %v %v", bodies[0], bodies[1])
	}
	after := s.packTables()
	if code, body := s.packApply(s.alice.cookie, s.two, keys, s.packDigest(s.two, keys)); code != http.StatusOK || body["created"].(float64) != 0 {
		t.Fatalf("a repeat made something: %d %v", code, body)
	}
	s.wantSameTables(after)
	for _, c := range []struct{ table, where string }{
		{"spaces", "workspace_id = ? AND kind = 'shared' AND name = 'Team'"},
		{"starter_pack_applications", "workspace_id = ?"},
	} {
		want := int64(1)
		if got := s.scalar(`SELECT COUNT(*) FROM `+c.table+` WHERE `+c.where, s.two); got != want {
			t.Errorf("%s: %d rows, want %d", c.table, got, want)
		}
	}
	if n := s.scalar(`SELECT COUNT(*) FROM starter_pack_items WHERE workspace_id = ?`, s.two); n == 0 || n > int64(len(keys)) {
		t.Errorf("the ledger holds %d rows for %d items", n, len(keys))
	}
	if n := s.packAudits(); n != 1 {
		t.Errorf("%d events for one apply", n)
	}
}

func TestStarterPackBusyIsRefusedWithItsCode(t *testing.T) {
	r := &starterPackRoutes{applying: map[int64]bool{}}
	if !r.begin(7) || r.begin(7) || !r.begin(8) {
		t.Fatal("a workspace is applying at most once, and another one is independent")
	}
	r.end(7)
	if !r.begin(7) {
		t.Fatal("a finished apply holds its workspace")
	}
}

func TestStarterPackPostsAreRateLimitedPerAdmin(t *testing.T) {
	s := newStack(t)
	path := starterPacksPath(s.two, "/"+starterPackID+"/preview")
	for i := 0; i < starterPackPreviewsEach; i++ {
		if code, body := s.browser(s.alice.cookie, http.MethodPost, path, map[string]any{"locale": "en", "selected": []string{}}); code != http.StatusOK {
			t.Fatalf("preview %d = %d %v", i, code, body)
		}
	}
	rec := s.request(http.MethodPost, path, map[string]any{"locale": "en", "selected": []string{}}, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusTooManyRequests || decode(rec)["code"] != "starter_pack_rate_limited" || rec.Header().Get("Retry-After") == "" {
		t.Fatalf("over the limit = %d %s", rec.Code, rec.Body)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, starterPacksPath(s.two, ""), nil); code != http.StatusOK {
		t.Fatalf("the list is not limited: %d %v", code, body)
	}
}

func TestStarterPackBodyIsCapped(t *testing.T) {
	s := newStack(t)
	huge := strings.Repeat("a", starterPackBodyBytes)
	code, body := s.browser(s.alice.cookie, http.MethodPost, starterPacksPath(s.two, "/"+starterPackID+"/apply"), map[string]any{"locale": "en", "selected": []string{huge}, "digest": "x"})
	if code != http.StatusBadRequest || body["code"] != "invalid_json" {
		t.Fatalf("an oversized body = %d %v", code, body)
	}
}

func TestStarterPackRepliesHaveOnlyTheClosedFields(t *testing.T) {
	s := newStack(t)
	keys := s.packItems(t)
	common := []string{"locale", "key", "kind"}
	allowed := map[string][]string{
		"list": append([]string{"packs", "id", "version", "name", "description", "counts", "spaces", "boards", "glossaries", "skills", "apps", "items", "applied"}, common...),
		"preview": append([]string{"pack_id", "pack_version", "name", "description", "items", "digest", "parent", "title", "body", "terms",
			"starts_disabled", "template", "template_version", "app", "state", "reason", "selected", "needs", "missing",
			"icon", "id", "version", "recommended_space", "needs_board", "captures", "roles", "widgets", "installer", "members"}, common...),
		"apply": append([]string{"pack_id", "pack_version", "created", "applied_before", "skipped", "refused", "items", "state", "reason", "code", "secret_findings", "line"}, common...),
	}
	digest := s.packDigest(s.two, keys)
	_, list := s.browser(s.alice.cookie, http.MethodGet, starterPacksPath(s.two, ""), nil)
	_, preview := s.browser(s.alice.cookie, http.MethodPost, starterPacksPath(s.two, "/"+starterPackID+"/preview"), map[string]any{"locale": "pt-BR", "selected": keys})
	code, apply := s.packApply(s.alice.cookie, s.two, keys, digest)
	if code != http.StatusOK {
		t.Fatalf("apply = %d %v", code, apply)
	}
	for name, reply := range map[string]map[string]any{"list": list, "preview": preview, "apply": apply} {
		ok := map[string]bool{}
		for _, f := range allowed[name] {
			ok[f] = true
		}
		var bad []string
		fieldsOutside(reply, ok, "", &bad)
		sort.Strings(bad)
		if len(bad) > 0 {
			t.Errorf("%s reply has fields outside the closed list: %v", name, bad)
		}
	}
}

func fieldsOutside(v any, allowed map[string]bool, path string, bad *[]string) {
	switch x := v.(type) {
	case map[string]any:
		for k, child := range x {
			if !allowed[k] {
				*bad = append(*bad, path+"."+k)
			}
			fieldsOutside(child, allowed, path+"."+k, bad)
		}
	case []any:
		for _, child := range x {
			fieldsOutside(child, allowed, path, bad)
		}
	}
}
