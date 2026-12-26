package server

import (
	"context"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/serversettings"
)

type fakeRestarter struct {
	refuse  error
	checks  int
	started int
}

func (f *fakeRestarter) Check(context.Context) error { f.checks++; return f.refuse }

func (f *fakeRestarter) Restart() { f.started++ }

func TestOnlyTheOperatorRestartsTheServerOnceAndItIsAudited(t *testing.T) {
	s, svc := productionSettingsStack(t, nil)
	if _, err := svc.Overlay(context.Background()); err != nil {
		t.Fatal(err)
	}
	fake := &fakeRestarter{}
	svc.EnableRestart(fake)
	svc.SetRunningTurns(func() int { return 3 })
	list := func(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/server-settings", ws) }
	path := func(ws int64) string { return list(ws) + "/restart" }

	if err := svc.Update(context.Background(), s.alice.id, []serversettings.Change{serversettings.Set("record_page_size", "50")}); err != nil {
		t.Fatal(err)
	}
	_, body := s.browser(s.alice.cookie, http.MethodGet, list(s.one), nil)
	status, _ := body["restart"].(map[string]any)
	if fmt.Sprint(status["pending"]) != "[record_page_size]" || status["running_turns"] != float64(3) || status["providers_pending"] != false {
		t.Fatalf("restart status: %v", status)
	}
	ask := map[string]any{"instance": status["instance"]}

	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	for name, c := range map[string]struct {
		cookie string
		ws     int64
		want   int
	}{
		"an admin of another workspace": {s.bob.cookie, bobs, http.StatusForbidden},
		"a member":                      {s.bob.cookie, s.one, http.StatusForbidden},
		"an outsider":                   {s.bob.cookie, s.two, http.StatusNotFound},
		"nobody":                        {"", s.one, http.StatusUnauthorized},
	} {
		if code, _ := s.browser(c.cookie, http.MethodPost, path(c.ws), ask); code != c.want {
			t.Errorf("%s: %d, want %d", name, code, c.want)
		}
	}
	for name, bad := range map[string]any{"no instance": map[string]any{}, "an extra field": map[string]any{"instance": "x", "force": true}} {
		if code, _ := s.browser(s.alice.cookie, http.MethodPost, path(s.one), bad); code != http.StatusBadRequest {
			t.Errorf("%s: %d", name, code)
		}
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, path(s.one), map[string]any{"instance": "an earlier process"}); code != http.StatusConflict || !strings.Contains(fmt.Sprint(body), "already") {
		t.Errorf("another process's instance: %d %v", code, body)
	}
	fake.refuse = &serversettings.RestartRefusal{Reason: serversettings.RestartHostConfig, Err: errors.New("canary-detail")}
	code, body := s.browser(s.alice.cookie, http.MethodPost, path(s.one), ask)
	if code != http.StatusConflict || body["code"] != "server_restart_refused" || !strings.Contains(fmt.Sprint(body["params"]), "host_config") || strings.Contains(fmt.Sprint(body), "canary") {
		t.Errorf("a start that would fail: %d %v", code, body)
	}
	if fake.started != 0 || s.auditCount("server_restart_requested") != 0 {
		t.Fatalf("a refused request restarted the server (%d) or was audited (%d)", fake.started, s.auditCount("server_restart_requested"))
	}

	fake.refuse = nil
	if code, body := s.browser(s.alice.cookie, http.MethodPost, path(s.one), ask); code != http.StatusAccepted || body["instance"] != status["instance"] {
		t.Fatalf("the operator: %d %v", code, body)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, path(s.one), ask); code != http.StatusConflict {
		t.Errorf("a second request while it restarts: %d", code)
	}
	if fake.started != 1 || s.auditCount("server_restart_requested") != 1 {
		t.Fatalf("restarted %d times, audited %d", fake.started, s.auditCount("server_restart_requested"))
	}
}
