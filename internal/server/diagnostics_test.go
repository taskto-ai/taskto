package server

import (
	"fmt"
	"net/http"
	"testing"
	"time"

	"taskto.ai/taskto/internal/backup"
)

func TestDiagnosticsOperatorOnly(t *testing.T) {
	s := newStackWith(t, func(o *Options) { o.Auth.WorkspaceCreation = "anyone" })
	path := func(id int64) string { return fmt.Sprintf("/api/workspaces/%d/diagnostics", id) }
	own := s.createWorkspace(s.bob.cookie, "Other")
	for _, tc := range []struct {
		cookie string
		ws     int64
		want   int
	}{
		{"", s.one, 401}, {s.bob.cookie, s.one, 403}, {s.bob.cookie, s.two, 404}, {s.bob.cookie, own, 403},
	} {
		if code, body := s.browser(tc.cookie, http.MethodGet, path(tc.ws), nil); code != tc.want || body["agent"] != nil {
			t.Fatalf("%d %v", code, body)
		}
	}
	token, _ := s.newToken(s.alice.cookie, s.one, "check")
	if code, _ := s.api(token, http.MethodGet, path(s.one), nil); code < 400 {
		t.Fatalf("token: %d", code)
	}
}
func TestDiagnosticsExcludesSecrets(t *testing.T) {
	dir := t.TempDir()
	s := newStackWith(t, func(o *Options) {
		o.AgentState = func() string { return "token=fake-agent-secret" }
		o.BackupDataDir = dir
	})
	writeBackupStatus(t, dir, backup.Status{LastErrorAt: time.Now(), LastError: "password=fake-backup-secret", LastSnapshot: "private-key"})
	rec := s.request(http.MethodGet, fmt.Sprintf("/api/workspaces/%d/diagnostics", s.one), nil, sameOrigin(s.alice.cookie))
	body := decode(rec)
	if rec.Code != 200 || rec.Header().Get("Cache-Control") != "no-store" || len(body) != 3 || body["database_reachable"] != true || body["agent"] != "unknown" || body["backup"] != "failing" {
		t.Fatalf("unexpected diagnostics: %d %v", rec.Code, body)
	}
}
