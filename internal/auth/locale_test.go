package auth

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit"
)

func TestValidLocale(t *testing.T) {
	for _, tag := range []string{"", "en", "pt-BR", "zh-Hant-TW", "sr-Latn", "es-419", "fil"} {
		if !ValidLocale(tag) {
			t.Errorf("ValidLocale(%q) = false", tag)
		}
	}
	for _, tag := range []string{"pt_BR", "pt-br", "PT", "english", "en-", "-en", "en-US-x-private", "zh-hant", "e", "en\n"} {
		if ValidLocale(tag) {
			t.Errorf("ValidLocale(%q) = true", tag)
		}
	}
}

func TestLocales(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")

	got := decode[me](t, member.do(http.MethodGet, "/api/me", nil))
	if got.User.Locale != "" || got.Workspaces[0].Locale != "" {
		t.Fatalf("GET /api/me = %+v, want no locales", got)
	}

	got = decode[me](t, member.do(http.MethodPatch, "/api/me", map[string]string{"locale": "pt-BR"}))
	if got.User.Locale != "pt-BR" || got.User.Email != "member@example.com" {
		t.Fatalf("PATCH /api/me = %+v", got)
	}
	if got := decode[me](t, member.do(http.MethodGet, "/api/me", nil)); got.User.Locale != "pt-BR" {
		t.Fatalf("GET /api/me after the change = %+v", got)
	}
	if got := decode[me](t, owner.do(http.MethodGet, "/api/me", nil)); got.User.Locale != "" {
		t.Fatalf("the owner's locale = %q after a member picked one", got.User.Locale)
	}
	rec := owner.do(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", ws), nil)
	expect(t, rec, http.StatusOK)
	if body := rec.Body.String(); strings.Contains(body, "locale") {
		t.Fatalf("the members list shows locales: %s", body)
	}

	if got := decode[me](t, member.do(http.MethodPatch, "/api/me", map[string]string{})); got.User.Locale != "pt-BR" {
		t.Fatalf("PATCH /api/me {} changed the locale to %q", got.User.Locale)
	}
	if got := decode[me](t, member.do(http.MethodPatch, "/api/me", map[string]string{"locale": ""})); got.User.Locale != "" {
		t.Fatalf("PATCH /api/me {locale: \"\"} left %q", got.User.Locale)
	}

	for _, body := range []any{
		map[string]string{"locale": "pt_BR"},
		map[string]string{"locale": "<script>"},
		map[string]any{"locale": 1},
	} {
		expect(t, member.do(http.MethodPatch, "/api/me", body), http.StatusBadRequest)
		expect(t, owner.do(http.MethodPatch, fmt.Sprintf("/api/workspaces/%d", ws), body), http.StatusBadRequest)
	}

	path := fmt.Sprintf("/api/workspaces/%d", ws)
	expect(t, member.do(http.MethodPatch, path, map[string]string{"locale": "pt-BR"}), http.StatusForbidden)
	expect(t, e.client().do(http.MethodPatch, path, map[string]string{"locale": "pt-BR"}), http.StatusUnauthorized)
	expect(t, e.client().do(http.MethodPatch, "/api/me", map[string]string{"locale": "pt-BR"}), http.StatusUnauthorized)
	m := decode[Membership](t, owner.do(http.MethodPatch, path, map[string]string{"locale": "pt-BR"}))
	if m.WorkspaceID != ws || m.Locale != "pt-BR" || m.Role != RoleAdmin {
		t.Fatalf("PATCH %s = %+v", path, m)
	}
	if got := decode[me](t, member.do(http.MethodGet, "/api/me", nil)); got.Workspaces[0].Locale != "pt-BR" || got.User.Locale != "" {
		t.Fatalf("a member's GET /api/me = %+v, want the workspace's pt-BR and their own none", got)
	}
}

func TestWorkspaceRename(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	member, _ := e.join(e.invite(owner, ws, "member@example.com", RoleMember), "Member")
	path := fmt.Sprintf("/api/workspaces/%d", ws)
	count := func() int {
		var n int
		if err := e.db.QueryRow(`SELECT count(*) FROM audit_events WHERE action = 'workspace_updated'`).Scan(&n); err != nil {
			t.Fatal(err)
		}
		return n
	}
	before := count()
	expect(t, member.do(http.MethodPatch, path, map[string]string{"name": "Denied", "current_name": "Home"}), http.StatusForbidden)
	if count() != before {
		t.Fatal("member attempt recorded an audit event")
	}
	for _, bad := range []string{"", strings.Repeat("x", maxNameLen+1), "bad\x00name"} {
		expect(t, owner.do(http.MethodPatch, path, map[string]string{"name": bad, "current_name": "Home"}), http.StatusBadRequest)
	}
	got := decode[Membership](t, owner.do(http.MethodPatch, path, map[string]string{"name": "  Studio  ", "current_name": "Home"}))
	if got.WorkspaceName != "Studio" || got.WorkspaceID != ws {
		t.Fatalf("rename: %+v", got)
	}
	rec := owner.do(http.MethodPatch, path, map[string]string{"name": "Other", "current_name": "Home", "locale": "pt-BR"})
	expect(t, rec, http.StatusConflict)
	conflict := decode[WorkspaceNameChanged](t, rec)
	if conflict.Current != "Studio" {
		t.Fatalf("conflict: %+v", conflict)
	}
	if count() != before+1 {
		t.Fatal("unexpected audit count")
	}
	ownerID := decode[me](t, owner.do(http.MethodGet, "/api/me", nil)).User.ID
	var eventWorkspace, eventActor, eventTarget int64
	var targetType, fields string
	if err := e.db.QueryRow(`SELECT workspace_id, actor_id, target_id, target_type, details->>'$.fields' FROM audit_events WHERE action = 'workspace_updated' ORDER BY id DESC LIMIT 1`).
		Scan(&eventWorkspace, &eventActor, &eventTarget, &targetType, &fields); err != nil {
		t.Fatal(err)
	}
	if eventWorkspace != ws || eventActor != ownerID || eventTarget != ws || targetType != string(audit.TargetWorkspace) || fields != `["name"]` {
		t.Fatalf("audit event = workspace %d actor %d target %d %q fields %s", eventWorkspace, eventActor, eventTarget, targetType, fields)
	}
	if got := decode[Membership](t, owner.do(http.MethodPatch, path, map[string]string{"locale": "pt-BR"})); got.Locale != "pt-BR" {
		t.Fatalf("locale change: %+v", got)
	}
	again := decode[Membership](t, owner.do(http.MethodPatch, path, map[string]string{"name": "Atelier", "current_name": "Studio"}))
	if again.WorkspaceName != "Atelier" || again.Locale != "pt-BR" {
		t.Fatalf("a rename without a locale changed the language: %+v", again)
	}
	me := decode[me](t, member.do(http.MethodGet, "/api/me", nil))
	if me.Workspaces[0].WorkspaceName != "Atelier" || me.Workspaces[0].Locale != "pt-BR" {
		t.Fatalf("member sees %+v", me.Workspaces[0])
	}
}

func TestWorkspaceRenameConcurrent(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	other, _ := e.join(e.invite(owner, ws, "admin@example.com", RoleAdmin), "Admin")
	path := fmt.Sprintf("/api/workspaces/%d", ws)
	start := make(chan struct{})
	results := make(chan int, 2)
	for i, c := range []*client{owner, other} {
		go func(i int, c *client) {
			<-start
			rec := c.do(http.MethodPatch, path, map[string]string{"name": fmt.Sprintf("Name %d", i), "current_name": "Home"})
			results <- rec.Code
		}(i, c)
	}
	close(start)
	a, b := <-results, <-results
	if !((a == http.StatusOK && b == http.StatusConflict) || (b == http.StatusOK && a == http.StatusConflict)) {
		t.Fatalf("simultaneous renames: %d, %d", a, b)
	}
}
