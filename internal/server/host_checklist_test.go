package server

import (
	"fmt"
	"net/http"
	"testing"
)

func TestHostChecklistOperatorOnly(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	path := func(id int64) string { return fmt.Sprintf("/api/workspaces/%d/host-checklist", id) }
	own := s.createWorkspace(s.bob.cookie, "Other")
	token, _ := s.newToken(s.alice.cookie, s.one, "check")
	for _, method := range []string{http.MethodGet, http.MethodPut, http.MethodDelete} {
		suffix := ""
		if method != http.MethodGet {
			suffix = "/watch"
		}
		for _, tc := range []struct {
			cookie string
			ws     int64
			want   int
		}{
			{"", s.one, 401}, {s.bob.cookie, s.one, 403}, {s.bob.cookie, s.two, 404}, {s.bob.cookie, own, 403},
		} {
			if code, body := s.browser(tc.cookie, method, path(tc.ws)+suffix, map[string]any{}); code != tc.want || body["done"] != nil {
				t.Fatalf("%s %d %v", method, code, body)
			}
		}
		if code, _ := s.api(token, method, path(s.one)+suffix, map[string]any{}); code < 400 {
			t.Fatalf("token: %s %d", method, code)
		}
	}
}
func TestHostChecklistMarksBelongToTheirOperator(t *testing.T) {
	s := newStack(t)
	s.exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, s.one, s.bob.id)
	base := fmt.Sprintf("/api/workspaces/%d/host-checklist", s.one)
	done := func(cookie string) string {
		t.Helper()
		code, body := s.browser(cookie, http.MethodGet, base, nil)
		if code != 200 {
			t.Fatalf("read %d %v", code, body)
		}
		return fmt.Sprint(body["done"])
	}
	for _, step := range []string{"ssh", "backup"} {
		if code, body := s.browser(s.alice.cookie, http.MethodPut, base+"/"+step, map[string]any{}); code != 204 {
			t.Fatalf("alice marks %s %d %v", step, code, body)
		}
	}
	if got := done(s.bob.cookie); got != "[]" {
		t.Fatalf("bob reads alice's marks: %s", got)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPut, base+"/ssh", map[string]any{}); code != 204 {
		t.Fatalf("bob marks ssh %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, base+"/backup", map[string]any{}); code != 204 {
		t.Fatalf("bob clears backup %d %v", code, body)
	}
	if got := done(s.alice.cookie); got != "[backup ssh]" {
		t.Fatalf("alice's marks after bob's changes: %s", got)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, base+"/ssh", map[string]any{}); code != 204 {
		t.Fatalf("bob clears ssh %d %v", code, body)
	}
	if got := done(s.alice.cookie); got != "[backup ssh]" {
		t.Fatalf("bob's clear removed alice's mark: %s", got)
	}
	if got := done(s.bob.cookie); got != "[]" {
		t.Fatalf("bob's own marks: %s", got)
	}
}

func TestHostChecklistProgress(t *testing.T) {
	s := newStack(t)
	base := fmt.Sprintf("/api/workspaces/%d/host-checklist", s.one)
	check := func(want string) {
		t.Helper()
		code, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/host-checklist", s.two), nil)
		if code != 200 || fmt.Sprint(body["done"]) != want {
			t.Fatalf("progress %d %v", code, body)
		}
	}
	check("[]")
	for _, step := range []string{"twoFactor", "console", "ssh", "watch", "backup", "watch"} {
		if code, body := s.browser(s.alice.cookie, http.MethodPut, base+"/"+step, map[string]any{}); code != 204 {
			t.Fatalf("mark %s %d %v", step, code, body)
		}
	}
	check("[backup console ssh twoFactor watch]")
	if code, _ := s.browser(s.alice.cookie, http.MethodPut, base+"/other", map[string]any{}); code != 404 {
		t.Fatal(code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, base+"/console", map[string]any{}); code != 204 {
		t.Fatal(code)
	}
	check("[backup ssh twoFactor watch]")
}
