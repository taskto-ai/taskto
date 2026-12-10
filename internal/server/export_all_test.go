package server

import (
	"bytes"
	"errors"
	"fmt"
	"math/rand/v2"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

type afterFirstWrite struct {
	*httptest.ResponseRecorder
	fire  func()
	fired bool
	late  int
}

func (a *afterFirstWrite) Write(p []byte) (int, error) {
	if a.fired {
		a.late += len(p)
	}
	n, err := a.ResponseRecorder.Write(p)
	if !a.fired {
		a.fired = true
		a.fire()
	}
	return n, err
}

func (s *stack) bigMedia(cookie string, ws, space int64, count int) {
	s.t.Helper()
	rnd := rand.NewChaCha8([32]byte{7})
	for i := range count {
		b := make([]byte, 300<<10)
		_, _ = rnd.Read(b)
		s.putFile(cookie, ws, space, fmt.Sprintf("media/%d.mp4", i), b)
	}
}

func abortedBy(rec http.ResponseWriter, s *stack, r *http.Request) (aborted bool) {
	defer func() {
		got, _ := recover().(error)
		aborted = errors.Is(got, http.ErrAbortHandler)
	}()
	s.h.ServeHTTP(rec, r)
	return false
}

func TestAllExportOwnDataAndTicket(t *testing.T) {
	s := exportStack(t, map[int64][]string{1: {"alice-one"}, 2: {"alice-two"}, 3: {"bob-transcript-secret"}}, nil)
	s.conversation(s.one, s.alice.id, 1, "one")
	s.conversation(s.two, s.alice.id, 2, "two")
	bobs := s.conversation(s.one, s.bob.id, 3, "other")
	s.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'viewer', ?)`, bobs, s.alice.id, s.bob.id)
	s.put(s.alice.cookie, s.one, s.alice.private, "one.md", "one-private")
	s.put(s.alice.cookie, s.two, s.alicePrivate2, "two.md", "two-private")
	s.put(s.bob.cookie, s.one, s.bob.private, "secret.md", "bob-document-secret")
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
	for _, secret := range []string{"bob-document-secret", "bob-transcript-secret"} {
		if strings.Contains(joined.String(), secret) {
			t.Errorf("other person's %q leaked", secret)
		}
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

func TestAllExportRecordsAuditBeforeTheTicket(t *testing.T) {
	s := exportStack(t, nil, func(o *Options) { o.Export.PerPerson = 1 })
	rec := s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK {
		t.Fatalf("start: %d %s", rec.Code, rec.Body)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action='all_data_export_started' AND actor_id=? AND target_id=?`, s.alice.id, s.alice.id); n != 2 {
		t.Fatalf("audit events = %d, want one per workspace", n)
	}
}

func TestAllExportAuditFailureLeavesNoTicketAndNoEvents(t *testing.T) {
	s := exportStack(t, nil, func(o *Options) { o.Export.PerPerson = 1 })
	s.exec(fmt.Sprintf(`CREATE TRIGGER refuse_second_export_event BEFORE INSERT ON audit_events
		WHEN NEW.action = 'all_data_export_started' AND NEW.workspace_id = %d
		BEGIN SELECT RAISE(ABORT, 'refused'); END`, s.two))
	rec := s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusInternalServerError {
		t.Fatalf("start with a failing audit log = %d %s, want 500", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "download") {
		t.Fatalf("a download was released: %s", rec.Body)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action='all_data_export_started'`); n != 0 {
		t.Fatalf("a partial set of %d events was kept", n)
	}
	s.exec(`DROP TRIGGER refuse_second_export_event`)
	if again := s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie)); again.Code != http.StatusOK {
		t.Fatalf("start after the failure = %d %s: the slot or the limit was kept", again.Code, again.Body)
	}
}

func TestPersonalAndWorkspaceExportAuditFailureReleasesNoTicket(t *testing.T) {
	s := exportStack(t, nil, nil)
	s.exec(`CREATE TRIGGER refuse_export_events BEFORE INSERT ON audit_events
		WHEN NEW.action IN ('data_export_started', 'workspace_export_started')
		BEGIN SELECT RAISE(ABORT, 'refused'); END`)
	for _, path := range []string{exportPath(s.one), exportPath(s.one) + "/workspace"} {
		rec := s.request(http.MethodPost, path, map[string]any{}, sameOrigin(s.alice.cookie))
		if rec.Code != http.StatusInternalServerError || strings.Contains(rec.Body.String(), "download") {
			t.Errorf("%s with a failing audit log = %d %s", path, rec.Code, rec.Body)
		}
	}
}

func TestAllExportStopsWhenTheSessionEndsAfterOutputStarted(t *testing.T) {
	s := exportStack(t, nil, nil)
	s.bigMedia(s.alice.cookie, s.one, s.alice.private, 4)
	path := downloadOf(t, s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie)))
	r := httptest.NewRequest(http.MethodGet, path, nil)
	sameOrigin(s.alice.cookie)(r)
	out := &afterFirstWrite{ResponseRecorder: httptest.NewRecorder()}
	out.fire = func() {
		if rec := s.request(http.MethodPost, "/api/logout", map[string]any{}, sameOrigin(s.alice.cookie)); rec.Code != http.StatusNoContent {
			t.Errorf("logout: %d", rec.Code)
		}
	}
	if !abortedBy(out, s, r) {
		t.Error("the stream was not cut when the session ended")
	}
	if out.late != 0 {
		t.Errorf("%d bytes were written after the session ended", out.late)
	}
	if bytes.Contains(out.Body.Bytes(), []byte("manifest.json")) {
		t.Error("the archive was finished after the session ended")
	}
}

func TestAllExportStopsAfterMembershipLost(t *testing.T) {
	s := exportStack(t, nil, nil)
	s.bigMedia(s.alice.cookie, s.one, s.alice.private, 4)
	s.put(s.alice.cookie, s.two, s.alicePrivate2, "later.md", "second-workspace-secret")
	path := downloadOf(t, s.request(http.MethodPost, "/api/me/export", map[string]any{}, sameOrigin(s.alice.cookie)))
	r := httptest.NewRequest(http.MethodGet, path, nil)
	sameOrigin(s.alice.cookie)(r)
	out := &afterFirstWrite{ResponseRecorder: httptest.NewRecorder()}
	out.fire = func() { s.exec(`DELETE FROM memberships WHERE workspace_id=? AND user_id=?`, s.one, s.alice.id) }
	if !abortedBy(out, s, r) {
		t.Error("stream was not aborted on lost membership")
	}
	if out.Body.Len() == 0 {
		t.Error("the membership was lost before any archive bytes were observed")
	}
	if bytes.Contains(out.Body.Bytes(), []byte("second-workspace-secret")) {
		t.Error("data after the lost membership was written")
	}
}
