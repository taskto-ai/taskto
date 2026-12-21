package server

import (
	"context"
	"database/sql"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/loadstats"
)

func loadPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/capacity/load", ws) }

func TestLoadIsForTheOperatorsBrowserSessionOnly(t *testing.T) {
	s := newStackDB(t, func(o *Options, _ *sql.DB) { o.Auth.WorkspaceCreation = "anyone" })
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	cases := map[string]struct {
		call func() (int, map[string]any)
		code int
		want string
	}{
		"the operator": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodGet, loadPath(s.one), nil)
		}, http.StatusOK, ""},
		"the operator in another workspace": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodGet, loadPath(s.two), nil)
		}, http.StatusOK, ""},
		"a member": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, loadPath(s.one), nil)
		}, http.StatusForbidden, "admin_only"},
		"an admin of a workspace they made": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, loadPath(bobs), nil)
		}, http.StatusForbidden, "operator_only"},
		"an outsider": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodGet, loadPath(s.two), nil)
		}, http.StatusNotFound, ""},
		"nobody": {func() (int, map[string]any) {
			return s.browser("", http.MethodGet, loadPath(s.one), nil)
		}, http.StatusUnauthorized, "not_logged_in"},
		"the operator's access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodGet, loadPath(s.one), nil)
		}, http.StatusForbidden, "token_refused"},
		"a write": {func() (int, map[string]any) {
			return s.browser(s.alice.cookie, http.MethodPost, loadPath(s.one), map[string]any{})
		}, http.StatusNotFound, ""},
	}
	for name, c := range cases {
		code, body := c.call()
		if code != c.code {
			t.Errorf("%s: %d %v, want %d", name, code, body, c.code)
			continue
		}
		if c.want != "" && body["code"] != c.want {
			t.Errorf("%s: code %v, want %s", name, body["code"], c.want)
		}
		if code != http.StatusOK && (body["routes"] != nil || body["in_flight"] != nil || body["gauges"] != nil) {
			t.Errorf("%s: figures reached a refused request: %v", name, body)
		}
	}
	rec := s.request(http.MethodGet, loadPath(s.one), nil, sameOrigin(s.alice.cookie))
	if got := rec.Header().Get("Cache-Control"); got != "no-store" {
		t.Errorf("Cache-Control = %q", got)
	}
}

func routeCount(t *testing.T, body map[string]any, pattern string) float64 {
	t.Helper()
	routes, _ := body["routes"].([]any)
	for _, r := range routes {
		m := r.(map[string]any)
		if m["route"] == pattern {
			return m["requests"].(float64)
		}
	}
	return 0
}

func TestLoadCountsRequestsByPatternAndKeepsNothingOfTheRequest(t *testing.T) {
	s := newStackDB(t, nil)
	secret := "needle-4417"
	for range 3 {
		s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/tokens?q=%s", s.one, secret), nil)
	}
	s.browser(s.alice.cookie, http.MethodGet, "/api/not-a-route/"+secret+"?token="+secret, nil)
	rec := s.request(http.MethodGet, loadPath(s.one), nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	raw := rec.Body.String()
	for _, trace := range []string{secret, "alice", "Alice", "example.com", fmt.Sprintf("/workspaces/%d/", s.one), s.alice.cookie} {
		if strings.Contains(raw, trace) {
			t.Errorf("%q of a request is in the report: %s", trace, raw)
		}
	}
	body := decode(rec)
	if got := routeCount(t, body, "GET /api/workspaces/{workspace}/tokens"); got != 3 {
		t.Errorf("token list counted %v times: %s", got, raw)
	}
	if routeCount(t, body, "/api/") < 1 {
		t.Errorf("the catch-all API pattern counted no request: %s", raw)
	}
	if body["in_flight"] != float64(1) {
		t.Errorf("in flight = %v, want the request itself", body["in_flight"])
	}
	sqlite, _ := body["sqlite"].(map[string]any)
	if sqlite["busy_returns"] != float64(0) {
		t.Errorf("sqlite = %v", sqlite)
	}
}

func TestLoadReplyHoldsOnlyTheAllowedFields(t *testing.T) {
	s := newStackDB(t, nil)
	s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/tokens", s.one), nil)
	_, body := s.browser(s.alice.cookie, http.MethodGet, loadPath(s.one), nil)
	allowed := map[string]bool{
		"since": true, "now": true, "in_flight": true, "requests": true, "classes": true, "routes": true, "sqlite": true,
		"informational": true, "success": true, "redirect": true, "client_error": true, "server_error": true,
		"route": true, "total_millis": true, "latency_millis": true, "up_to_millis": true, "count": true, "busy_returns": true,
		"gauges": true, "queues": true, "turns": true, "cli_turns": true, "streams": true, "conversation_streams": true, "browsers": true, "backup": true, "host": true,
		"jobs": true, "jobs_truncated": true, "app_effects": true, "integration_events": true, "integration_messages": true,
		"kind": true, "truncated": true, "pending": true, "running": true, "overdue": true, "oldest_due_seconds": true,
		"queued": true, "waiting": true, "max_turns": true, "max_turns_per_person": true, "busiest_person": true,
		"open": true, "topics": true, "refused": true, "max_per_person": true, "max": true,
		"health": true, "interval_seconds": true, "retry_window_seconds": true, "last_success_age_seconds": true, "due_in_seconds": true,
		"last_duration_seconds": true, "last_bytes": true, "last_added_bytes": true, "worst_case_loss_seconds": true,
		"samples": true, "at": true, "cpu_percent": true, "mem_used_bytes": true, "mem_total_bytes": true, "load1": true,
	}
	var walk func(path string, v any)
	walk = func(path string, v any) {
		switch x := v.(type) {
		case map[string]any:
			for k, child := range x {
				if !allowed[k] {
					t.Errorf("%s.%s is not an allowed field", path, k)
				}
				walk(path+"."+k, child)
			}
		case []any:
			for _, child := range x {
				walk(path, child)
			}
		}
	}
	walk("", body)
	if len(body) != 8 {
		t.Errorf("fields = %v", body)
	}
}

func TestLoadGaugesReachOnlyTheOperatorsBrowserSession(t *testing.T) {
	load := loadstats.New(nil)
	load.SetSources(loadstats.Sources{
		Turns: func(context.Context, time.Time) (loadstats.Turns, error) {
			return loadstats.Turns{Running: 3, Queued: 2}, nil
		},
		Streams: func(context.Context, time.Time) (loadstats.Streams, error) {
			return loadstats.Streams{}, fmt.Errorf("the hub is gone")
		},
	})
	s := newStackDB(t, func(o *Options, _ *sql.DB) { o.Load = load })
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	code, body := s.browser(s.alice.cookie, http.MethodGet, loadPath(s.one), nil)
	if code != http.StatusOK {
		t.Fatalf("operator = %d %v", code, body)
	}
	gauges, _ := body["gauges"].(map[string]any)
	turns, _ := gauges["turns"].(map[string]any)
	if turns["running"] != float64(3) || turns["queued"] != float64(2) {
		t.Errorf("turns = %v", gauges["turns"])
	}
	for _, unavailable := range []string{"streams", "conversation_streams", "queues", "cli_turns", "browsers", "backup", "host"} {
		if v, present := gauges[unavailable]; !present || v != nil {
			t.Errorf("%s = %v, want null (unavailable), never zero", unavailable, v)
		}
	}
	for name, call := range map[string]func() (int, map[string]any){
		"a member":   func() (int, map[string]any) { return s.browser(s.bob.cookie, http.MethodGet, loadPath(s.one), nil) },
		"nobody":     func() (int, map[string]any) { return s.browser("", http.MethodGet, loadPath(s.one), nil) },
		"the token":  func() (int, map[string]any) { return s.api(token, http.MethodGet, loadPath(s.one), nil) },
		"an outside": func() (int, map[string]any) { return s.browser(s.bob.cookie, http.MethodGet, loadPath(s.two), nil) },
	} {
		if code, body := call(); code == http.StatusOK || body["gauges"] != nil {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
}
