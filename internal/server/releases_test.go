package server

import (
	"context"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/auth"
)

func serveRelease(t *testing.T, s *stack, version string) {
	t.Helper()
	mux := http.NewServeMux()
	accounts := auth.New(s.db, auth.Options{InsecureCookies: true})
	data := []byte(fmt.Sprintf(`{"version":%q,"highlights":{"en":"Approved words","pt-BR":"Palavras aprovadas","fr":"Mots","de":"  "},"notes":"operator secret","prs":"private title"}`, version))
	if err := releaseRoutes(mux, accounts, s.db, version, data); err != nil {
		t.Fatal(err)
	}
	s.h = mux
}

func TestReleaseMemberDismissal(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/releases", s.one)
	token, _ := s.newToken(s.alice.cookie, s.one, "reader")
	serveRelease(t, s, "v1.2.3")
	check := func(cookie, path, want string) {
		t.Helper()
		rec := s.request(http.MethodGet, path, nil, sameOrigin(cookie))
		if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || strings.TrimSpace(rec.Body.String()) != want {
			t.Fatalf("read %d %s", rec.Code, rec.Body.String())
		}
	}
	const visible = `{"notes":[{"version":"v1.2.3","highlights":{"en":"Approved words","pt-BR":"Palavras aprovadas"}}]}`
	const hidden = `{"notes":[]}`
	check(s.bob.cookie, base, visible)
	for _, method := range []string{http.MethodGet, http.MethodPost} {
		suffix := ""
		if method == http.MethodPost {
			suffix = "/v1.2.3/dismiss"
		}
		if code, _ := s.browser("", method, base+suffix, map[string]any{}); code != 401 {
			t.Fatalf("no session %d", code)
		}
		if code, _ := s.browser(s.bob.cookie, method, fmt.Sprintf("/api/workspaces/%d/releases%s", s.two, suffix), map[string]any{}); code != 404 {
			t.Fatalf("outsider %d", code)
		}
		if code, _ := s.api(token, method, base+suffix, map[string]any{}); code < 400 {
			t.Fatalf("token %d", code)
		}
	}
	for range 2 {
		if code, _ := s.browser(s.bob.cookie, http.MethodPost, base+"/v1.2.3/dismiss", map[string]any{}); code != 204 {
			t.Fatal(code)
		}
	}
	serveRelease(t, s, "v1.2.3")
	check(s.bob.cookie, base, hidden)
	check(s.alice.cookie, base, visible)
	check(s.bob.cookie, base+"?history", visible)
	serveRelease(t, s, "v1.2.4")
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, base+"/v1.2.3/dismiss", map[string]any{}); code != 404 {
		t.Fatal(code)
	}
	check(s.bob.cookie, base, strings.ReplaceAll(visible, "v1.2.3", "v1.2.4"))
	serveRelease(t, s, strings.Repeat("a", 40))
	check(s.bob.cookie, base, hidden)
	check(s.bob.cookie, base+"?history", `{"notes":[{"version":"v1.2.4","highlights":{"en":"Approved words","pt-BR":"Palavras aprovadas"}},{"version":"v1.2.3","highlights":{"en":"Approved words","pt-BR":"Palavras aprovadas"}}]}`)
}

func TestReleaseHistoryPages(t *testing.T) {
	s := newStack(t)
	for i := 0; i < 11; i++ {
		serveRelease(t, s, fmt.Sprintf("v1.0.%d", i))
	}
	path := fmt.Sprintf("/api/workspaces/%d/releases?history", s.one)
	code, body := s.browser(s.bob.cookie, http.MethodGet, path, nil)
	if code != 200 || body["before"] != "v1.0.1" || len(body["notes"].([]any)) != 10 {
		t.Fatalf("page one %d %v", code, body)
	}
	code, body = s.browser(s.bob.cookie, http.MethodGet, path+"&before=v1.0.1", nil)
	if code != 200 || body["before"] != nil || len(body["notes"].([]any)) != 1 || !strings.Contains(fmt.Sprint(body), "v1.0.0") {
		t.Fatalf("page two %d %v", code, body)
	}
}

func TestReleaseNeedsMatchingApprovedTag(t *testing.T) {
	for _, version := range []string{"dev", "v01.2.3", "v1.2.3-rc", strings.Repeat("e", 40)} {
		data := []byte(fmt.Sprintf(`{"version":%q,"highlights":{"en":"text"}}`, version))
		if installedRelease(version, data).Version != "" {
			t.Fatal(version)
		}
	}
	for _, data := range []string{`{}`, `{"version":"v1.0.0","highlights":{"en":"   "}}`, `{"version":"v1.0.0","highlights":{"pt-BR":"só português"}}`, `{"version":"v1.0.0","highlights":"text"}`, `{"version":"v2.0.0","highlights":{"en":"text"}}`, `bad`} {
		if installedRelease("v1.0.0", []byte(data)).Version != "" {
			t.Fatal(data)
		}
	}
}

func TestReleaseDismissalBelongsToItsWorkspace(t *testing.T) {
	s := newStack(t)
	serveRelease(t, s, "v1.2.3")
	one := fmt.Sprintf("/api/workspaces/%d/releases", s.one)
	two := fmt.Sprintf("/api/workspaces/%d/releases", s.two)
	notes := func(path string) int {
		t.Helper()
		code, body := s.browser(s.alice.cookie, http.MethodGet, path, nil)
		if code != 200 {
			t.Fatalf("read %s %d", path, code)
		}
		return len(body["notes"].([]any))
	}
	if notes(one) != 1 || notes(two) != 1 {
		t.Fatal("both workspaces start with the card")
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, one+"/v1.2.3/dismiss", map[string]any{}); code != 204 {
		t.Fatal(code)
	}
	if notes(one) != 0 || notes(two) != 1 {
		t.Fatal("dismissing in one workspace hides the card in the other")
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPost, two+"/v1.2.3/dismiss", map[string]any{}); code != 404 {
		t.Fatalf("a non-member dismissed in %d", code)
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM dismissed_releases WHERE user_id = ? AND workspace_id = ?`, s.bob.id, s.two).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows %d %v", rows, err)
	}
}

func TestReleaseDismissalEndsWhenAMemberLeavesTheWorkspace(t *testing.T) {
	s := newStack(t)
	serveRelease(t, s, "v1.2.3")
	base := fmt.Sprintf("/api/workspaces/%d/releases", s.one)
	other := fmt.Sprintf("/api/workspaces/%d/releases", s.two)
	for _, path := range []string{base, other} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPost, path+"/v1.2.3/dismiss", map[string]any{}); code != 204 {
			t.Fatal(code)
		}
	}
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.one, s.alice.id)
	s.exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, s.one, s.alice.id)
	code, body := s.browser(s.alice.cookie, http.MethodGet, base, nil)
	if code != 200 || len(body["notes"].([]any)) != 1 {
		t.Fatalf("rejoined %d %v", code, body)
	}
	code, body = s.browser(s.alice.cookie, http.MethodGet, other, nil)
	if code != 200 || len(body["notes"].([]any)) != 0 {
		t.Fatalf("other workspace %d %v", code, body)
	}
}

func TestReleaseDismissalIsRefusedAfterTheMembershipIsRemoved(t *testing.T) {
	s := newStack(t)
	serveRelease(t, s, "v1.2.3")
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.one, s.alice.id)
	member, err := dismissRelease(context.Background(), s.db, s.alice.id, s.one, "v1.2.3")
	if err != nil || member {
		t.Fatalf("a removed member's dismissal: %v %v", member, err)
	}
	if _, err := s.db.Exec(`INSERT INTO dismissed_releases(user_id, workspace_id, version) VALUES (?, ?, 'v1.2.3')`, s.alice.id, s.one); err == nil {
		t.Fatal("the table took a dismissal of a user who isn't a member")
	}
	var rows int
	if err := s.db.QueryRow(`SELECT COUNT(*) FROM dismissed_releases WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.one).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("rows %d %v", rows, err)
	}
}

func TestReleaseKeepsEachLanguageApart(t *testing.T) {
	note := installedRelease("v1.0.0", []byte(`{"version":"v1.0.0","highlights":{"en":"English","pt-BR":"Português","fr":"Français"}}`))
	if len(note.Highlights) != 2 || note.Highlights["en"] != "English" || note.Highlights["pt-BR"] != "Português" {
		t.Fatalf("%v", note.Highlights)
	}
}
