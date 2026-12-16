package server

import (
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
	data := []byte(fmt.Sprintf(`{"version":%q,"highlights":"Approved words","notes":"operator secret","prs":"private title"}`, version))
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
	const visible = `{"notes":[{"version":"v1.2.3","highlights":"Approved words"}]}`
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
	check(s.bob.cookie, base+"?history", `{"notes":[{"version":"v1.2.4","highlights":"Approved words"},{"version":"v1.2.3","highlights":"Approved words"}]}`)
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
		data := []byte(fmt.Sprintf(`{"version":%q,"highlights":"text"}`, version))
		if installedRelease(version, data).Version != "" {
			t.Fatal(version)
		}
	}
	for _, data := range []string{`{}`, `{"version":"v1.0.0","highlights":"   "}`, `{"version":"v2.0.0","highlights":"text"}`, `bad`} {
		if installedRelease("v1.0.0", []byte(data)).Version != "" {
			t.Fatal(data)
		}
	}
}
