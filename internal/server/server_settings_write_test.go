package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"log/slog"
	"net/http"
	"net/http/httptest"
	"os"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/serversettings"
)

var writableSettings = []string{"test_secret", "push_contact", "smtp_host", "smtp_from", "workspace_creation"}

func settingsPath(ws int64) string { return fmt.Sprintf("/api/workspaces/%d/server-settings", ws) }

func changes(pairs ...any) map[string]any {
	var list []any
	for i := 0; i+1 < len(pairs); i += 2 {
		list = append(list, map[string]any{"name": pairs[i], "value": pairs[i+1]})
	}
	return map[string]any{"changes": list}
}

func (s *stack) patchSettings(cookie string, ws int64, body any) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPatch, settingsPath(ws), body)
}

func (s *stack) rawPatchSettings(cookie string, ws int64, body []byte, with ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(http.MethodPatch, settingsPath(ws), bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	sameOrigin(cookie)(r)
	for _, f := range with {
		f(r)
	}
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec
}

func (s *stack) rawPostSettings(cookie string, ws int64, body []byte) *httptest.ResponseRecorder {
	s.t.Helper()
	r := httptest.NewRequest(http.MethodPost, settingsPath(ws)+"/impact", bytes.NewReader(body))
	r.Header.Set("Content-Type", "application/json")
	sameOrigin(cookie)(r)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	return rec
}

func (s *stack) settingRows() int64 { return s.scalar(`SELECT count(*) FROM server_settings`) }

func (s *stack) settingEvents() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'server_setting_changed'`)
}

func captureSlog(t *testing.T) *bytes.Buffer {
	t.Helper()
	var buf bytes.Buffer
	previous := slog.Default()
	slog.SetDefault(slog.New(slog.NewTextHandler(&buf, nil)))
	t.Cleanup(func() { slog.SetDefault(previous) })
	return &buf
}

func settingNamed(t *testing.T, body map[string]any, name string) map[string]any {
	t.Helper()
	for _, item := range body["settings"].([]any) {
		if m := item.(map[string]any); m["name"] == name {
			return m
		}
	}
	t.Fatalf("%s isn't in the reply %v", name, body)
	return nil
}

func TestOnlyTheOperatorChangesTheServerSettings(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	valid := changes("push_contact", "mailto:ops@example.org")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")

	refused := []struct {
		name string
		do   func() (int, map[string]any)
		code int
		err  string
	}{
		{"an admin of a workspace they made", func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, bobs, valid) }, http.StatusForbidden, "operator_only"},
		{"a member of the setup workspace", func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, s.one, valid) }, http.StatusForbidden, "admin_only"},
		{"an outsider of a workspace", func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, s.two, valid) }, http.StatusNotFound, ""},
		{"nobody logged in", func() (int, map[string]any) { return s.patchSettings("", s.one, valid) }, http.StatusUnauthorized, ""},
		{"the operator's access token", func() (int, map[string]any) { return s.api(token, http.MethodPatch, settingsPath(s.one), valid) }, http.StatusForbidden, "token_refused"},
	}
	for _, tt := range refused {
		code, body := tt.do()
		if code != tt.code || (tt.err != "" && body["code"] != tt.err) || body["settings"] != nil {
			t.Errorf("%s: %d %v", tt.name, code, body)
		}
	}
	raw, _ := json.Marshal(valid)
	if rec := s.rawPatchSettings(s.alice.cookie, s.one, raw, func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); rec.Code != http.StatusForbidden || decode(rec)["code"] != "cross_origin" {
		t.Errorf("a cross-site request: %d %s", rec.Code, rec.Body)
	}
	if rec := s.rawPatchSettings(s.alice.cookie, s.one, raw, func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); rec.Code != http.StatusUnsupportedMediaType || decode(rec)["code"] != "content_type" {
		t.Errorf("a body that isn't JSON: %d %s", rec.Code, rec.Body)
	}
	if rec := s.rawPatchSettings(s.bob.cookie, bobs, []byte(`nope`)); rec.Code != http.StatusForbidden || decode(rec)["code"] != "operator_only" {
		t.Errorf("an admin of another workspace with a body that isn't valid is refused before the body is read: %d %s", rec.Code, rec.Body)
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("refused requests wrote %d rows and %d events", s.settingRows(), s.settingEvents())
	}

	if code, body := s.patchSettings(s.alice.cookie, s.two, valid); code != http.StatusOK || settingNamed(t, body, "push_contact")["value"] != "mailto:ops@example.org" {
		t.Fatalf("the operator through another workspace's path: %d %v", code, body)
	}
}

func TestAnOperatorWhoLostTheRoleWhileTheRequestWaitedChangesNothing(t *testing.T) {
	for name, lose := range map[string]string{
		"disabled":           `UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`,
		"no longer an admin": `UPDATE memberships SET role = 'member' WHERE workspace_id = (SELECT id FROM workspaces WHERE is_setup = 1) AND user_id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := settingsStackWith(t, nil, writableSettings...)
			s.hooks.BeforeBegin(func() { s.exec(lose, s.alice.id) })
			code, body := s.patchSettings(s.alice.cookie, s.one, changes("push_contact", "mailto:ops@example.org"))
			if code != http.StatusForbidden || body["code"] != "operator_only" {
				t.Fatalf("%d %v", code, body)
			}
			if s.settingRows() != 0 || s.settingEvents() != 0 {
				t.Fatalf("wrote %d rows and %d events", s.settingRows(), s.settingEvents())
			}
		})
	}
}

func TestWithNoWorkerSocketOnlyTheSwitchedOnSettingsButCLIWorkersAreEditable(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	switchedOn := map[string]bool{}
	for _, d := range serversettings.Registry() {
		switchedOn[d.Name] = d.Editable && d.Name != "cli_workers"
	}
	_, list := s.browser(s.alice.cookie, http.MethodGet, settingsPath(s.one), nil)
	items := list["settings"].([]any)
	if len(items) < 50 {
		t.Fatalf("only %d settings", len(items))
	}
	for _, item := range items {
		m := item.(map[string]any)
		name := m["name"].(string)
		if m["editable"] != switchedOn[name] {
			t.Errorf("%s: editable = %v", name, m["editable"])
		}
		if switchedOn[name] {
			continue
		}
		for _, value := range []any{"x", nil} {
			if code, body := s.patchSettings(s.alice.cookie, s.one, withPassword(changes(name, value))); code != http.StatusConflict || body["code"] != "server_setting_not_editable" {
				t.Errorf("%s = %v: %d %v", name, value, code, body["code"])
			}
		}
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("wrote %d rows and %d events", s.settingRows(), s.settingEvents())
	}
}

func TestARefusedChangeSaysWhyAndWritesNothing(t *testing.T) {
	s, _ := settingsStackWith(t, []string{"-push-contact", "mailto:host@example.org"}, "push_contact", "smtp_host", "smtp_from", "workspace_creation", "test_secret")
	canary := "canary-" + "name-value-1"
	tests := []struct {
		name   string
		body   any
		status int
		code   string
		params map[string]any
	}{
		{"unknown", changes(canary, "x"), http.StatusNotFound, "server_setting_unknown", nil},
		{"bootstrap", changes("addr", ":9"), http.StatusConflict, "server_setting_not_editable", map[string]any{"setting": "addr"}},
		{"not switched on", changes("kb_max_file_size", "1GiB"), http.StatusConflict, "server_setting_not_editable", map[string]any{"setting": "kb_max_file_size"}},
		{"pinned by the host", changes("push_contact", "mailto:x@example.org"), http.StatusConflict, "server_setting_pinned", map[string]any{"setting": "push_contact"}},
		{"a value a start would refuse", changes("workspace_creation", "sometimes"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "workspace_creation", "reason": "rejected"}},
		{"a NUL", changes("smtp_host", "mail\x00.example.org"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "smtp_host", "reason": "nul"}},
		{"a control character", changes("smtp_host", "mail\n.example.org"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "smtp_host", "reason": "control"}},
		{"too long", changes("smtp_host", strings.Repeat("a", 4097)), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "smtp_host", "reason": "too_long"}},
		{"an empty secret", changes("test_secret", ""), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "test_secret", "reason": "secret_unusable"}},
		{"a secret over 1024 bytes", changes("test_secret", strings.Repeat("a", 1025)), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "test_secret", "reason": "secret_unusable"}},
		{"a secret with a line break", changes("test_secret", "pass\nword"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "test_secret", "reason": "secret_unusable"}},
		{"a secret with a carriage return", changes("test_secret", "pass\rword"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "test_secret", "reason": "secret_unusable"}},
		{"the same setting twice", changes("workspace_creation", "anyone", "workspace_creation", "off"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "workspace_creation", "reason": "duplicate"}},
		{"a combination a start would refuse", changes("smtp_host", "mail.example.org"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"reason": "combination"}},
		{"a batch with one bad member", changes("workspace_creation", "anyone", "smtp_host", "mail\n"), http.StatusBadRequest, "server_setting_invalid", map[string]any{"setting": "smtp_host", "reason": "control"}},
	}
	for _, tt := range tests {
		rec := s.request(http.MethodPatch, settingsPath(s.one), tt.body, sameOrigin(s.alice.cookie))
		body := decode(rec)
		if rec.Code != tt.status || body["code"] != tt.code {
			t.Errorf("%s: %d %s", tt.name, rec.Code, rec.Body)
			continue
		}
		got, _ := body["params"].(map[string]any)
		if len(got) != len(tt.params) {
			t.Errorf("%s: params %v, want %v", tt.name, got, tt.params)
		}
		for k, v := range tt.params {
			if got[k] != v {
				t.Errorf("%s: params %v, want %v", tt.name, got, tt.params)
			}
		}
		if strings.Contains(rec.Body.String(), canary) || strings.Contains(rec.Body.String(), "mail.example.org") {
			t.Errorf("%s: the reply repeats the request: %s", tt.name, rec.Body)
		}
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("refused requests wrote %d rows and %d events", s.settingRows(), s.settingEvents())
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("smtp_host", "mail.example.org", "smtp_from", "ops@example.org")); code != http.StatusOK {
		t.Fatalf("a good request after the refusals: %d %v", code, body)
	}
	if s.settingRows() != 2 || s.settingEvents() != 2 {
		t.Fatalf("a batch saved %d rows and %d events", s.settingRows(), s.settingEvents())
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("smtp_from", nil)); code != http.StatusBadRequest || body["params"].(map[string]any)["reason"] != "combination" {
		t.Fatalf("clearing what the other needs: %d %v", code, body)
	}
	if s.settingRows() != 2 || s.settingEvents() != 2 {
		t.Fatal("a refused clear changed something")
	}
}

type savedEvent struct {
	workspace, actor int64
	details          map[string]any
}

func (s *stack) savedEvents() []savedEvent {
	s.t.Helper()
	rs, err := s.db.Query(`SELECT workspace_id, actor_id, target_type, target_id, details FROM audit_events WHERE action = 'server_setting_changed' ORDER BY id`)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	var out []savedEvent
	for rs.Next() {
		var e savedEvent
		var targetType string
		var target int64
		var raw string
		if err := rs.Scan(&e.workspace, &e.actor, &targetType, &target, &raw); err != nil {
			s.t.Fatal(err)
		}
		if targetType != "workspace" || target != e.workspace {
			s.t.Fatalf("the target is %s %d", targetType, target)
		}
		if err := json.Unmarshal([]byte(raw), &e.details); err != nil {
			s.t.Fatal(err)
		}
		out = append(out, e)
	}
	return out
}

func TestASavedChangeIsAuditedInTheSetupWorkspaceAndClearingGoesBackToTheDefault(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.two)
	code, body := s.browser(s.alice.cookie, http.MethodPatch, path, changes("workspace_creation", "anyone", "push_contact", "mailto:ops@example.org"))
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if wc := settingNamed(t, body, "workspace_creation"); wc["value"] != "anyone" || wc["source"] != "screen" || wc["pending_restart"] != true || wc["editable"] != true {
		t.Fatalf("the reply: %v", wc)
	}
	events := s.savedEvents()
	if len(events) != 2 {
		t.Fatalf("%d events", len(events))
	}
	for _, e := range events {
		if e.workspace != s.one || e.actor != s.alice.id {
			t.Errorf("event in workspace %d by %d, want %d by %d", e.workspace, e.actor, s.one, s.alice.id)
		}
	}
	if d := events[0].details; d["setting"] != "workspace_creation" || d["from"] != "admins" || d["to"] != "anyone" || d["sealed"] != false {
		t.Errorf("a closed setting records old and new: %v", d)
	}
	if d := events[1].details; d["setting"] != "push_contact" || d["sealed"] != false || len(d) != 2 || strings.Contains(fmt.Sprint(d), "ops@example.org") {
		t.Errorf("text a person types records only that it changed: %v", d)
	}

	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, changes("workspace_creation", "anyone", "push_contact", "mailto:ops@example.org")); code != http.StatusOK || s.settingEvents() != 2 {
		t.Fatalf("saving the same values again recorded %d events", s.settingEvents())
	}
	code, body = s.browser(s.alice.cookie, http.MethodPatch, path, changes("workspace_creation", nil))
	if wc := settingNamed(t, body, "workspace_creation"); code != http.StatusOK || wc["value"] != "admins" || wc["source"] != "default" {
		t.Fatalf("cleared: %d %v", code, wc)
	}
	if s.settingRows() != 1 || s.settingEvents() != 3 {
		t.Fatalf("%d rows and %d events after clearing", s.settingRows(), s.settingEvents())
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, changes("workspace_creation", nil, "smtp_host", nil)); code != http.StatusOK || s.settingRows() != 1 || s.settingEvents() != 3 {
		t.Fatalf("clearing what has no saved value recorded %d events and left %d rows", s.settingEvents(), s.settingRows())
	}
	if d := s.savedEvents()[2].details; d["from"] != "anyone" || d["to"] != "admins" {
		t.Errorf("clearing: %v", d)
	}
}

func TestASecretIsWriteOnlyAndInNoReplyLogErrorOrAuditRow(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	logs := captureSlog(t)
	secret := "canary-" + "smtp-secret-9"
	check := func(step string, rec *httptest.ResponseRecorder) {
		t.Helper()
		if strings.Contains(rec.Body.String(), secret) {
			t.Fatalf("%s: the reply holds the secret: %s", step, rec.Body)
		}
	}
	rec := s.request(http.MethodPatch, settingsPath(s.one), changes("test_secret", secret), sameOrigin(s.alice.cookie))
	check("set", rec)
	if pw := settingNamed(t, decode(rec), "test_secret"); rec.Code != http.StatusOK || pw["value"] != "set" || pw["source"] != "screen" {
		t.Fatalf("set: %d %v", rec.Code, pw)
	}
	var plain *string
	var sealed []byte
	if err := s.db.QueryRow(`SELECT value, sealed FROM server_settings WHERE name = 'test_secret'`).Scan(&plain, &sealed); err != nil || plain != nil || len(sealed) == 0 || bytes.Contains(sealed, []byte(secret)) {
		t.Fatalf("the row: plain %v, sealed %d bytes, %v", plain, len(sealed), err)
	}
	check("the same secret again", s.request(http.MethodPatch, settingsPath(s.one), changes("test_secret", secret), sameOrigin(s.alice.cookie)))
	if s.settingEvents() != 1 {
		t.Fatalf("saving the same secret again recorded %d events", s.settingEvents())
	}
	check("a list", s.request(http.MethodGet, settingsPath(s.one), nil, sameOrigin(s.alice.cookie)))
	check("a refused secret", s.request(http.MethodPatch, settingsPath(s.one), changes("test_secret", secret+"\n"), sameOrigin(s.alice.cookie)))
	check("an unknown name", s.request(http.MethodPatch, settingsPath(s.one), changes(secret, "x"), sameOrigin(s.alice.cookie)))
	check("a body that isn't valid", s.rawPatchSettings(s.alice.cookie, s.one, []byte(`{"changes":[{"name":"test_secret","value":"`+secret+`","extra":1}]}`)))

	s.exec(`CREATE TRIGGER no_settings BEFORE UPDATE ON server_settings BEGIN SELECT RAISE(ABORT, 'database down'); END`)
	rec = s.request(http.MethodPatch, settingsPath(s.one), changes("test_secret", secret+"-new"), sameOrigin(s.alice.cookie))
	check("a failing database", rec)
	if rec.Code != http.StatusInternalServerError || decode(rec)["code"] != "internal" {
		t.Fatalf("a failing database: %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("the log holds the secret: %s", logs)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"test_secret": secret})
	for _, e := range s.savedEvents() {
		if len(e.details) != 2 || e.details["setting"] != "test_secret" || e.details["sealed"] != true {
			t.Errorf("a secret's event: %v", e.details)
		}
	}

	s.exec(`DROP TRIGGER no_settings`)
	rec = s.request(http.MethodPatch, settingsPath(s.one), changes("test_secret", nil), sameOrigin(s.alice.cookie))
	if pw := settingNamed(t, decode(rec), "test_secret"); rec.Code != http.StatusOK || pw["value"] != "not set" || s.settingRows() != 0 {
		t.Fatalf("cleared: %d %v", rec.Code, pw)
	}
}

func TestTheAuditEventAndTheRowAreOneWriteOverHTTP(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	s.exec(`CREATE TRIGGER second_audit BEFORE INSERT ON audit_events WHEN NEW.action = 'server_setting_changed' AND (SELECT count(*) FROM audit_events WHERE action = 'server_setting_changed') >= 1 BEGIN SELECT RAISE(ABORT, 'audit down'); END`)
	batch := changes("workspace_creation", "anyone", "push_contact", "mailto:ops@example.org")
	code, body := s.patchSettings(s.alice.cookie, s.one, batch)
	if code != http.StatusInternalServerError || body["code"] != "internal" || s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("the second event failed: %d %v, %d rows, %d events", code, body, s.settingRows(), s.settingEvents())
	}
	s.exec(`DROP TRIGGER second_audit`)
	if code, body := s.patchSettings(s.alice.cookie, s.two, batch); code != http.StatusOK {
		t.Fatalf("the retry: %d %v", code, body)
	}
	if s.settingRows() != 2 || s.settingEvents() != 2 {
		t.Fatalf("%d rows and %d events", s.settingRows(), s.settingEvents())
	}
	if code, _ := s.patchSettings(s.alice.cookie, s.one, batch); code != http.StatusOK || s.settingEvents() != 2 {
		t.Fatalf("the same batch again recorded %d events", s.settingEvents())
	}
}

func TestTheReplyIsTheCommittedBatchAndReadsNothingAfterTheCommit(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	reads := s.countStatements("FROM server_settings")
	code, body := s.patchSettings(s.alice.cookie, s.one, changes("push_contact", "mailto:ops@example.org"))
	if code != http.StatusOK || settingNamed(t, body, "push_contact")["source"] != "screen" {
		t.Fatalf("%d %v", code, body)
	}
	if n := reads(); n != 1 {
		t.Fatalf("the request read the settings table %d times", n)
	}
}

func TestTheBodyIsStrictAndBounded(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	good := `{"changes":[{"name":"push_contact","value":"mailto:ops@example.org"}]}`
	bad := map[string]string{
		"not JSON":                        `nope`,
		"no changes member":               `{}`,
		"null changes":                    `{"changes":null}`,
		"an empty batch":                  `{"changes":[]}`,
		"an unknown member":               `{"changes":[{"name":"push_contact","value":"x"}],"also":1}`,
		"an unknown member of one":        `{"changes":[{"name":"push_contact","value":"x","extra":true}]}`,
		"no value":                        `{"changes":[{"name":"push_contact"}]}`,
		"no name":                         `{"changes":[{"value":"x"}]}`,
		"a number for a value":            `{"changes":[{"name":"push_contact","value":5}]}`,
		"a number for a name":             `{"changes":[{"name":5,"value":"x"}]}`,
		"a null entry":                    `{"changes":[null]}`,
		"changes given twice":             `{"changes":[{"name":"push_contact","value":"mailto:a@example.org"}],"changes":[]}`,
		"value given twice":               `{"changes":[{"name":"push_contact","value":"mailto:a@example.org","value":null}]}`,
		"name given twice":                `{"changes":[{"name":"push_contact","name":"smtp_host","value":"x"}]}`,
		"changes given twice, both valid": `{"changes":[{"name":"push_contact","value":"mailto:a@example.org"}],"changes":[{"name":"push_contact","value":"mailto:b@example.org"}]}`,
		"a value that isn't UTF-8":        "{\"changes\":[{\"name\":\"push_contact\",\"value\":\"ab\xffcd\"}]}",
		"a sealed value that isn't UTF-8": "{\"changes\":[{\"name\":\"test_secret\",\"value\":\"ab\xffcd\"}]}",
		"a name that isn't UTF-8":         "{\"changes\":[{\"name\":\"push_contact\xff\",\"value\":\"x\"}]}",
		"a null name":                     `{"changes":[{"name":null,"value":null}]}`,
		"changes in another case":         `{"Changes":[{"name":"push_contact","value":"mailto:a@example.org"}]}`,
		"changes shouted":                 `{"CHANGES":[{"name":"push_contact","value":"mailto:a@example.org"}]}`,
		"name in another case":            `{"changes":[{"Name":"push_contact","value":"mailto:a@example.org"}]}`,
		"value in another case":           `{"changes":[{"name":"push_contact","Value":"mailto:a@example.org"}]}`,
		"a second document":               good + good,
		"trailing text":                   good + ` x`,
	}
	for name, raw := range bad {
		rec := s.rawPatchSettings(s.alice.cookie, s.one, []byte(raw))
		if rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("bad bodies wrote %d rows and %d events", s.settingRows(), s.settingEvents())
	}

	unknownLength := func(r *http.Request) { r.ContentLength = -1 }
	padded := func(extra int) []byte {
		return append([]byte(good), bytes.Repeat([]byte(" "), 512<<10-len(good)+extra)...)
	}
	if rec := s.rawPatchSettings(s.alice.cookie, s.one, padded(0), unknownLength); rec.Code != http.StatusOK {
		t.Errorf("a body of exactly 512 KiB: %d %s", rec.Code, rec.Body)
	}
	if rec := s.rawPatchSettings(s.alice.cookie, s.one, padded(1), unknownLength); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" {
		t.Errorf("a body one byte over: %d %s", rec.Code, rec.Body)
	}

	many := func(n int) []byte {
		var list []string
		for i := 0; i < n; i++ {
			list = append(list, `{"name":"push_contact","value":null}`)
		}
		return []byte(`{"changes":[` + strings.Join(list, ",") + `]}`)
	}
	if rec := s.rawPatchSettings(s.alice.cookie, s.one, many(65)); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" {
		t.Errorf("65 changes: %d %s", rec.Code, rec.Body)
	}
	if rec := s.rawPatchSettings(s.alice.cookie, s.one, many(64)); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "server_setting_invalid" {
		t.Errorf("64 changes of one setting are a duplicate, not a size error: %d %s", rec.Code, rec.Body)
	}
}

func TestEveryAnswerToAChangeIsNotCached(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	for name, body := range map[string]any{
		"a saved change": changes("push_contact", "mailto:ops@example.org"),
		"a refused one":  changes("addr", ":9"),
	} {
		if rec := s.request(http.MethodPatch, settingsPath(s.one), body, sameOrigin(s.alice.cookie)); rec.Header().Get("Cache-Control") != "no-store" {
			t.Errorf("%s: Cache-Control is %q", name, rec.Header().Get("Cache-Control"))
		}
	}
}

func TestNoAgentOrMCPToolReachesTheServerSettings(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	msg, _ := json.Marshal(map[string]any{"jsonrpc": "2.0", "id": 1, "method": "tools/list"})
	r := httptest.NewRequest(http.MethodPost, "/mcp", bytes.NewReader(msg))
	r.Header.Set("Content-Type", "application/json")
	r.Header.Set("Accept", "application/json, text/event-stream")
	bearer(token)(r)
	rec := httptest.NewRecorder()
	s.h.ServeHTTP(rec, r)
	if rec.Code != http.StatusOK {
		t.Fatalf("tools/list: %d %s", rec.Code, rec.Body)
	}
	tools, err := os.ReadFile("../agenttools/tools.json")
	if err != nil {
		t.Fatal(err)
	}
	for _, word := range []string{"server_setting", "server-setting", "serversetting", "smtp_password", "sso_provider", "sso-provider"} {
		for name, text := range map[string]string{"the MCP tool list": rec.Body.String(), "tools.json": string(tools)} {
			if strings.Contains(strings.ToLower(text), word) {
				t.Errorf("%s mentions %q", name, word)
			}
		}
	}
}

func TestTheEmailGroupIsSavedThroughTheRouteWithAWriteOnlyPassword(t *testing.T) {
	s, svc := productionSettingsStack(t, nil)
	logs := captureSlog(t)
	secret := "canary-" + "smtp-route-pw-3"
	var prepared []string
	svc.OnApply(func(r serversettings.Resolved) (func(), error) {
		prepared = append(prepared, r.Config.SMTPHost+" "+r.Secrets["smtp_password"].Reveal())
		return nil, nil
	})
	patch := func(body map[string]any) (int, map[string]any) { return s.patchSettings(s.alice.cookie, s.one, body) }

	if code, body := patch(changes("smtp_host", "mail.example.org")); code != http.StatusBadRequest || body["code"] != "server_setting_invalid" {
		t.Fatalf("a host with no sender: %d %v", code, body)
	}
	if code, body := patch(changes("smtp_password", secret)); code != http.StatusBadRequest || body["code"] != "server_setting_invalid" {
		t.Fatalf("a password with nobody to sign in as: %d %v", code, body)
	}
	if code, body := patch(changes("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org", "smtp_security", "none", "smtp_username", "robot", "smtp_password", secret)); code != http.StatusBadRequest || body["code"] != "server_setting_invalid" {
		t.Fatalf("a password in clear text: %d %v", code, body)
	}
	if code, body := patch(changes("public_url", "http://taskto.example.org")); code != http.StatusBadRequest || body["params"].(map[string]any)["reason"] != "rejected" {
		t.Fatalf("an http address: %d %v", code, body)
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 || len(prepared) != 0 {
		t.Fatalf("refused requests wrote %d rows, %d events, prepared %v", s.settingRows(), s.settingEvents(), prepared)
	}

	rec := s.request(http.MethodPatch, settingsPath(s.one), changes("smtp_host", "mail.example.org", "smtp_from", "taskto@example.org", "smtp_username", "robot", "smtp_password", secret, "public_url", "https://taskto.example.org"), sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK || strings.Contains(rec.Body.String(), secret) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	body := decode(rec)
	if pw := settingNamed(t, body, "smtp_password"); pw["value"] != "set" || pw["source"] != "screen" || pw["pending_restart"] != false {
		t.Fatalf("the password: %v", pw)
	}
	if url := settingNamed(t, body, "public_url"); url["pending_restart"] != true || url["restart_required"] != true {
		t.Fatalf("the public address: %v", url)
	}
	if host := settingNamed(t, body, "smtp_host"); host["pending_restart"] != false || host["restart_required"] != false {
		t.Fatalf("a live setting: %v", host)
	}
	if len(prepared) != 1 || prepared[0] != "mail.example.org "+secret {
		t.Fatalf("the consumer got %v", prepared)
	}
	if strings.Contains(logs.String(), secret) {
		t.Fatalf("the log holds the password: %s", logs)
	}
	audittest.NoSecrets(t, s.db, map[string]string{"smtp password": secret})
	if code, body := patch(changes("smtp_password", nil)); code != http.StatusBadRequest || body["code"] != "server_setting_invalid" {
		t.Fatalf("clearing the password while the account stays: %d %v", code, body)
	}
	if code, _ := patch(changes("smtp_password", nil, "smtp_username", nil)); code != http.StatusOK {
		t.Fatalf("clearing both: %d", code)
	}

	for _, tc := range []struct {
		name   string
		cookie string
		ws     int64
		code   int
	}{{"an admin of a workspace they made", s.bob.cookie, s.createWorkspace(s.bob.cookie, "Bob's"), http.StatusForbidden}, {"a member", s.bob.cookie, s.one, http.StatusForbidden}, {"an outsider", s.bob.cookie, s.two, http.StatusNotFound}} {
		before := s.settingRows()
		if code, _ := s.patchSettings(tc.cookie, tc.ws, changes("smtp_host", "mail.other.example")); code != tc.code || s.settingRows() != before {
			t.Errorf("%s: %d, rows %d to %d", tc.name, code, before, s.settingRows())
		}
	}
	if code, body := s.api(func() string { tok, _ := s.newToken(s.alice.cookie, s.one, "monitor"); return tok }(), http.MethodPatch, settingsPath(s.one), changes("smtp_host", "mail.other.example")); code != http.StatusForbidden || body["code"] != "token_refused" {
		t.Fatalf("an access token: %d %v", code, body)
	}
}
