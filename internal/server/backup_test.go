package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/backup"
)

func writeBackupStatus(t *testing.T, dir string, st backup.Status) {
	t.Helper()
	p := backup.StatusPath(dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	b, err := json.Marshal(st)
	if err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, b, 0o600); err != nil {
		t.Fatal(err)
	}
}

func TestHealthzBackup(t *testing.T) {
	dir := t.TempDir()
	h := newHandler(t, openDB(t), Options{BackupDataDir: dir})
	check := func(name string, wantCode int, wantStatus string) {
		t.Helper()
		rec := get(h, "/healthz/backup")
		body := rec.Body.String()
		if rec.Code != wantCode || !strings.Contains(body, `"status":"`+wantStatus+`"`) {
			t.Fatalf("%s: /healthz/backup = %d %s, want %d and %s", name, rec.Code, body, wantCode, wantStatus)
		}
		if strings.Contains(body, "backup.example.com") || strings.Contains(body, "error") {
			t.Fatalf("%s: /healthz/backup tells the error: %s", name, body)
		}
	}
	check("no schedule", http.StatusServiceUnavailable, "none")

	now := time.Now().UTC()
	failed := backup.Status{LastSuccess: now.Add(-20 * time.Hour), LastErrorAt: now.Add(-time.Hour), DueBy: now.Add(time.Hour),
		LastError: "the repository didn't answer: rest:https://***@backup.example.com:8000/taskto/"}
	writeBackupStatus(t, dir, backup.Status{LastSuccess: now.Add(-time.Hour), DueBy: now.Add(20 * time.Hour)})
	check("on time", http.StatusOK, "ok")
	writeBackupStatus(t, dir, backup.Status{LastSuccess: now.Add(-time.Hour), DueBy: now.Add(20 * time.Hour), RemovalsLogProblem: "removals_log_missing"})
	check("without its removals log", http.StatusOK, "incomplete")
	writeBackupStatus(t, dir, failed)
	check("failing", http.StatusOK, "failing")
	failed.DueBy = now.Add(-time.Minute)
	writeBackupStatus(t, dir, failed)
	check("late", http.StatusServiceUnavailable, "late")
	if err := os.WriteFile(backup.StatusPath(dir), []byte("{"), 0o600); err != nil {
		t.Fatal(err)
	}
	check("unreadable", http.StatusServiceUnavailable, "unknown")

	if rec := get(newHandler(t, openDB(t), Options{}), "/healthz/backup"); rec.Code != http.StatusServiceUnavailable {
		t.Fatalf("without a data directory: %d", rec.Code)
	}
}

func TestBackupStatusIsForAdmins(t *testing.T) {
	s := newStack(t)
	path := func(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/backup", ws) }
	if code, body := s.browser(s.alice.cookie, http.MethodGet, path(s.one), nil); code != http.StatusOK || body["health"] != "none" {
		t.Fatalf("before any backup: %d %v", code, body)
	}

	now := time.Now().UTC()
	seconds, bytes, added := 312.5, int64(5_000_000_000), int64(2_000_000)
	writeBackupStatus(t, s.dir, backup.Status{At: "03:15", Retries: 6, RetryEverySeconds: 3600,
		LastSuccess: now.Add(-20 * time.Hour), LastSnapshot: "0123abcd", LastErrorAt: now.Add(-time.Hour),
		LastDurationSeconds: &seconds, LastBytes: &bytes, LastAddedBytes: &added,
		LastError: "the repository didn't answer", DueBy: now.Add(time.Hour), NextAttempt: now.Add(time.Hour)})
	code, body := s.browser(s.alice.cookie, http.MethodGet, path(s.one), nil)
	if code != http.StatusOK || body["health"] != "failing" || body["last_error"] != "the repository didn't answer" ||
		body["last_snapshot"] != "0123abcd" || body["at"] != "03:15" || body["next_attempt"] == nil {
		t.Fatalf("admin: %d %v", code, body)
	}
	if body["last_duration_seconds"] != seconds || body["last_bytes"] != float64(bytes) || body["last_added_bytes"] != float64(added) {
		t.Fatalf("the figures of the last success: %v", body)
	}
	health := get(newHandler(t, openDB(t), Options{BackupDataDir: s.dir}), "/healthz/backup")
	for _, leaked := range []string{"last_bytes", "last_added_bytes", "last_duration_seconds", "0123abcd"} {
		if strings.Contains(health.Body.String(), leaked) {
			t.Fatalf("/healthz/backup tells %s: %s", leaked, health.Body)
		}
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, path(s.two), nil); code != http.StatusOK {
		t.Fatalf("admin of another workspace: %d", code)
	}

	if code, body := s.browser(s.bob.cookie, http.MethodGet, path(s.one), nil); code != http.StatusForbidden || body["last_error"] != nil || body["last_bytes"] != nil || body["last_duration_seconds"] != nil {
		t.Fatalf("member: %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, path(s.two), nil); code != http.StatusNotFound || body["last_error"] != nil {
		t.Fatalf("outsider: %d %v", code, body)
	}
	if code, _ := s.browser("", http.MethodGet, path(s.one), nil); code != http.StatusUnauthorized {
		t.Fatalf("no login: %d", code)
	}
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	if code, body := s.api(token, http.MethodGet, path(s.one), nil); code == http.StatusOK || body["last_error"] != nil || body["last_bytes"] != nil {
		t.Fatalf("access token: %d %v", code, body)
	}
}

func TestBackupStatusOfAnOldFileHasNoFigures(t *testing.T) {
	s := newStack(t)
	old := `{"at":"03:15","retries":6,"retry_every_seconds":3600,"last_success":"` + time.Now().UTC().Add(-time.Hour).Format(time.RFC3339) + `","last_snapshot":"0123abcd"}`
	p := backup.StatusPath(s.dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(old), 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/backup", s.one), nil)
	if code != http.StatusOK || body["last_success"] == nil || body["health"] != "ok" {
		t.Fatalf("old status: %d %v", code, body)
	}
	for _, key := range []string{"last_duration_seconds", "last_bytes", "last_added_bytes"} {
		if _, there := body[key]; there {
			t.Fatalf("%s is shown for a status that never had it: %v", key, body)
		}
	}
}

func TestAnUnreadableBackupStatusIsNeverShownAsASuccess(t *testing.T) {
	s := newStack(t)
	p := backup.StatusPath(s.dir)
	if err := os.MkdirAll(filepath.Dir(p), 0o700); err != nil {
		t.Fatal(err)
	}
	if err := os.WriteFile(p, []byte(`{"last_success":"2026-03-09T03:16:40Z","last_bytes":`), 0o600); err != nil {
		t.Fatal(err)
	}
	code, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/backup", s.one), nil)
	if code != http.StatusInternalServerError || body["health"] != nil || body["last_bytes"] != nil {
		t.Fatalf("unreadable status: %d %v", code, body)
	}
}
