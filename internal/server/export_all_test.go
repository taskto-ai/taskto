package server

import (
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func TestAllExportOwnDataAndTicket(t *testing.T) {
	s := exportStack(t, map[int64][]string{1: {"alice-one"}, 2: {"alice-two"}, 3: {"other-secret"}}, nil)
	s.conversation(s.one, s.alice.id, 1, "one")
	s.conversation(s.two, s.alice.id, 2, "two")
	s.conversation(s.one, s.bob.id, 3, "other")
	s.put(s.alice.cookie, s.one, s.alice.private, "one.md", "one-private")
	s.put(s.alice.cookie, s.two, s.alicePrivate2, "two.md", "two-private")
	s.put(s.bob.cookie, s.one, s.bob.private, "secret.md", "other-secret")
	start := s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie))
	path := downloadOf(t, start)
	wrong := s.request(http.MethodGet, path, nil, sameOrigin(s.bob.cookie))
	if wrong.Code != http.StatusNotFound {
		t.Fatalf("other user: %d", wrong.Code)
	}
	rec := s.request(http.MethodGet, path, nil, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("download: %d %s", rec.Code, rec.Body)
	}
	files := unzip(t, rec)
	var joined strings.Builder
	for name, data := range files {
		joined.WriteString(name)
		joined.Write(data)
	}
	for _, want := range []string{"one-private", "two-private", "alice-one", "alice-two", "all_workspaces"} {
		if !strings.Contains(joined.String(), want) {
			t.Errorf("missing %q", want)
		}
	}
	if strings.Contains(joined.String(), "other-secret") {
		t.Error("other person's data leaked")
	}
	if again := s.request(http.MethodGet, path, nil, sameOrigin(s.alice.cookie)); again.Code != http.StatusNotFound {
		t.Errorf("reused ticket: %d", again.Code)
	}
}

func TestAllExportOmitsDepartedAndRejoinedWorkspace(t *testing.T) {
	s := exportStack(t, nil, nil)
	s.put(s.alice.cookie, s.two, s.alicePrivate2, "secret.md", "departed-secret")
	path := downloadOf(t, s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie)))
	s.exec(`DELETE FROM memberships WHERE workspace_id=? AND user_id=?`, s.two, s.alice.id)
	s.exec(`INSERT INTO memberships (workspace_id,user_id,role) VALUES (?,?,'member')`, s.two, s.alice.id)
	rec := s.request(http.MethodGet, path, nil, sameOrigin(s.alice.cookie))
	files := unzip(t, rec)
	manifest := string(files["manifest.json"])
	if !strings.Contains(manifest, fmt.Sprintf(`"id": %d`, s.two)) || !strings.Contains(manifest, `"omitted": "access_lost"`) {
		t.Fatalf("manifest: %s", manifest)
	}
	for _, data := range files {
		if strings.Contains(string(data), "departed-secret") {
			t.Fatal("departed workspace data leaked")
		}
	}
}

func TestAllExportDisabledAccountAndIndependentLimit(t *testing.T) {
	s := exportStack(t, nil, func(o *Options) { o.Export.PerPerson = 1 })
	path := downloadOf(t, s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie)))
	if rec := s.startExport(s.alice.cookie, s.one); rec.Code != http.StatusOK {
		t.Fatalf("workspace export shares account limit: %d", rec.Code)
	}
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	rec := s.request(http.MethodGet, path, nil, sameOrigin(s.alice.cookie))
	if rec.Code == http.StatusOK {
		t.Fatal("disabled account downloaded export")
	}
}

func TestAllExportRecordsAuditAndStopsAfterMembershipLost(t *testing.T) {
	s := exportStack(t, nil, nil)
	s.put(s.alice.cookie, s.one, s.alice.private, "private.md", "private-data")
	path := downloadOf(t, s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie)))
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action='all_data_export_started' AND actor_id=? AND target_id=?`, s.alice.id, s.alice.id); n != 2 {
		t.Fatalf("audit events = %d", n)
	}
	calls := 0
	var arm func()
	arm = func() {
		calls++
		if calls == 5 {
			s.exec(`DELETE FROM memberships WHERE workspace_id=? AND user_id=?`, s.one, s.alice.id)
			return
		}
		s.hooks.BeforeQuery("SELECT count(*) FROM memberships m JOIN users u", arm)
	}
	s.hooks.BeforeQuery("SELECT count(*) FROM memberships m JOIN users u", arm)
	defer func() {
		got, _ := recover().(error)
		if !errors.Is(got, http.ErrAbortHandler) {
			t.Error("stream was not aborted on lost membership")
		}
	}()
	s.request(http.MethodGet, path, nil, sameOrigin(s.alice.cookie))
}
