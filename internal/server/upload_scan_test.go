package server

import (
	"bytes"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"
)

func (s *stack) scanPath(ws int64) string {
	return fmt.Sprintf("/api/workspaces/%d/upload-scan", ws)
}

func (s *stack) scanMode(ws int64) string {
	s.t.Helper()
	var mode string
	if err := s.db.QueryRow(`SELECT upload_secret_scan FROM workspaces WHERE id = ?`, ws).Scan(&mode); err != nil {
		s.t.Fatal(err)
	}
	return mode
}

func (s *stack) scanAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'upload_scan_changed'`)
}

func (s *stack) setScan(ws int64, mode string) {
	s.t.Helper()
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.scanPath(ws), map[string]any{"mode": mode}); code != http.StatusOK || reply["mode"] != mode {
		s.t.Fatalf("set %s = %d %v", mode, code, reply)
	}
}

func awsKey() string { return "AK" + "IA" + strings.Repeat("Q7", 8) }

func (s *stack) rawPut(cookie, path string, content []byte) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(http.MethodPut, path, bytes.NewReader(content))
	r.Header.Set("Content-Type", "application/octet-stream")
	sameOrigin(cookie)(r)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec
}

func TestOnlyAnAdminSessionReadsOrSetsTheUploadScan(t *testing.T) {
	s := newStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	for _, method := range []string{http.MethodGet, http.MethodPut} {
		body := any(nil)
		if method == http.MethodPut {
			body = map[string]any{"mode": "block"}
		}
		s.refused(s.bob.cookie, method, s.scanPath(s.one), body, http.StatusForbidden, "admin_only")
		s.refused("", method, s.scanPath(s.one), body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, method, s.scanPath(s.two), body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, method, s.scanPath(s.one), body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s: %d %v", method, code, reply)
		}
	}
	if s.scanMode(s.one) != "off" || s.scanMode(s.two) != "off" || s.scanAudits() != 0 {
		t.Fatalf("a refused request changed %s and %s, or left %d audit rows", s.scanMode(s.one), s.scanMode(s.two), s.scanAudits())
	}
}

func TestTheModeIsOffUntilAnAdminChangesItAndEachChangeIsAudited(t *testing.T) {
	s := newStack(t)
	code, reply := s.browser(s.alice.cookie, http.MethodGet, s.scanPath(s.one), nil)
	kinds, _ := reply["kinds"].([]any)
	if code != http.StatusOK || reply["mode"] != "off" || len(kinds) == 0 {
		t.Fatalf("get = %d %v", code, reply)
	}
	s.setScan(s.one, "warn")
	s.setScan(s.one, "warn")
	s.setScan(s.one, "block")
	if got := s.scanAudits(); got != 2 {
		t.Fatalf("%d audit rows for two changes and one repeat", got)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'upload_scan_changed' ORDER BY id LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, `"from":"off"`) || !strings.Contains(details, `"to":"warn"`) {
		t.Fatalf("details = %s", details)
	}
	for _, bad := range []any{map[string]any{"mode": "on"}, map[string]any{"mode": ""}, map[string]any{}} {
		s.refused(s.alice.cookie, http.MethodPut, s.scanPath(s.one), bad, http.StatusBadRequest, "upload_scan_invalid")
	}
	if s.scanMode(s.one) != "block" || s.scanAudits() != 2 {
		t.Fatalf("a refused mode changed %s or left %d rows", s.scanMode(s.one), s.scanAudits())
	}
	if s.scanMode(s.two) != "off" {
		t.Fatalf("another workspace is %s", s.scanMode(s.two))
	}
}

func TestOffSavesASecretWithNoNotice(t *testing.T) {
	s := newStack(t)
	code, reply := s.browser(s.alice.cookie, http.MethodPut, s.docs(s.one, s.alice.private)+"/notes.md", map[string]any{"content": "key " + awsKey() + "\n"})
	if code != http.StatusCreated {
		t.Fatalf("put = %d %v", code, reply)
	}
	if _, ok := reply["secret_findings"]; ok {
		t.Fatalf("an off workspace reported %v", reply)
	}
}

func TestWarnKeepsTheFileAndReportsOnlyItsKindAndLine(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s := newStack(t)
	s.setScan(s.one, "warn")
	secret := awsKey()
	for _, space := range []int64{s.alice.private, s.team} {
		cookie := s.alice.cookie
		if space == s.team {
			cookie = s.bob.cookie
		}
		code, reply := s.browser(cookie, http.MethodPut, s.docs(s.one, space)+"/notes.md", map[string]any{"content": "one\ntwo " + secret + "\n"})
		found, _ := reply["secret_findings"].([]any)
		if code != http.StatusCreated || len(found) != 1 {
			t.Fatalf("space %d: put = %d %v", space, code, reply)
		}
		first := found[0].(map[string]any)
		if first["kind"] != "aws_access_key" || id(first["line"]) != 2 || len(first) != 2 {
			t.Fatalf("finding = %v", first)
		}
		if strings.Contains(fmt.Sprint(reply), secret) {
			t.Fatalf("the reply holds the value: %v", reply)
		}
		if code, doc := s.browser(cookie, http.MethodGet, s.docs(s.one, space)+"/notes.md", nil); code != http.StatusOK || !strings.Contains(fmt.Sprint(doc), "two") {
			t.Fatalf("the file was not kept: %d %v", code, doc)
		}
	}
	rec := s.rawPut(s.alice.cookie, s.docs(s.one, s.alice.private)+"/data.txt", []byte("x\n"+secret+"\n"))
	if rec.Code != http.StatusCreated || !strings.Contains(rec.Body.String(), `"kind":"aws_access_key"`) || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("raw put = %d %s", rec.Code, rec.Body)
	}
	s.assertNoValue(secret, logs.String())
}

func (s *stack) assertNoValue(secret, logs string) {
	s.t.Helper()
	if strings.Contains(logs, secret) {
		s.t.Fatalf("a log line holds the value")
	}
	var rows int64
	if err := s.db.QueryRow(`SELECT count(*) FROM audit_events WHERE details LIKE ?`, "%"+secret+"%").Scan(&rows); err != nil || rows != 0 {
		s.t.Fatalf("%d audit rows hold the value (%v)", rows, err)
	}
}

func TestBlockRefusesTheUploadWritesNothingAndNamesNoValue(t *testing.T) {
	var logs bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&logs, &slog.HandlerOptions{Level: slog.LevelDebug})))
	t.Cleanup(func() { slog.SetDefault(previous) })
	s := newStack(t)
	s.setScan(s.one, "block")
	secret := awsKey()
	for _, space := range []int64{s.alice.private, s.team} {
		cookie := s.alice.cookie
		if space == s.team {
			cookie = s.bob.cookie
		}
		code, reply := s.browser(cookie, http.MethodPut, s.docs(s.one, space)+"/notes.md", map[string]any{"content": "a\nb\nc " + secret + "\n"})
		params, _ := reply["params"].(map[string]any)
		if code != http.StatusUnprocessableEntity || reply["code"] != "upload_secret_found" || params["kind"] != "aws_access_key" || id(params["line"]) != 3 || params["path"] != "notes.md" {
			t.Fatalf("space %d: put = %d %v", space, code, reply)
		}
		if strings.Contains(fmt.Sprint(reply), secret) {
			t.Fatalf("the refusal holds the value: %v", reply)
		}
		s.refused(cookie, http.MethodGet, s.docs(s.one, space)+"/notes.md", nil, http.StatusNotFound, "doc_not_found")
		rec := s.rawPut(cookie, s.docs(s.one, space)+"/data.txt", []byte(secret))
		if rec.Code != http.StatusUnprocessableEntity || strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("raw put = %d %s", rec.Code, rec.Body)
		}
		s.refused(cookie, http.MethodGet, s.docs(s.one, space)+"/data.txt", nil, http.StatusNotFound, "doc_not_found")
		if code, reply := s.browser(cookie, http.MethodPut, s.docs(s.one, space)+"/clean.md", map[string]any{"content": "nothing here\n"}); code != http.StatusCreated {
			t.Fatalf("a clean file = %d %v", code, reply)
		}
	}
	s.assertNoValue(secret, logs.String())
}

func TestTheModeOfOneWorkspaceNeverReachesAnother(t *testing.T) {
	s := newStack(t)
	s.setScan(s.two, "block")
	if code, reply := s.browser(s.alice.cookie, http.MethodPut, s.docs(s.one, s.alice.private)+"/notes.md", map[string]any{"content": awsKey()}); code != http.StatusCreated {
		t.Fatalf("the other workspace's block reached workspace one: %d %v", code, reply)
	}
	s.refused(s.alice.cookie, http.MethodPut, s.docs(s.two, s.alicePrivate2)+"/notes.md", map[string]any{"content": awsKey()}, http.StatusUnprocessableEntity, "upload_secret_found")
}

func TestABlockedModeLeaksNothingToSomeoneWhoCannotSeeTheSpace(t *testing.T) {
	s := newStack(t)
	s.setScan(s.one, "block")
	s.refused(s.bob.cookie, http.MethodPut, s.docs(s.one, s.secret)+"/notes.md", map[string]any{"content": awsKey()}, http.StatusNotFound, "space_not_found")
}
