package server

import (
	"bytes"
	"encoding/json"
	"fmt"
	"net/http"
	"os"
	"path/filepath"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
	"taskto.ai/taskto/internal/db"
)

const providerSecret = "canary-" + "client" + "-secret-value"

func providersPath(ws int64, id string) string {
	p := settingsPath(ws) + "/sso-providers"
	if id != "" {
		p += "/" + id
	}
	return p
}

func providerBody(extra map[string]any) map[string]any {
	body := map[string]any{"name": "Authentik", "issuer": "https://auth.example.com/application/o/taskto/", "client_id": "taskto",
		"client_secret": providerSecret, "password": fakePassword}
	for k, v := range extra {
		if v == nil {
			delete(body, k)
			continue
		}
		body[k] = v
	}
	return body
}

var publicURLArgs = []string{"-public-url", "https://taskto.example.com"}

func (s *stack) providerRows() int64 { return s.scalar(`SELECT count(*) FROM sso_providers`) }

func (s *stack) providerEvents() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action IN ('sso_provider_saved', 'sso_provider_removed')`)
}

func TestTheProviderRoutesAreForTheOperatorsFreshPasswordAlone(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	wrong := providerBody(map[string]any{"password": "fake-wrong-password"})
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		body := func(b map[string]any) map[string]any {
			if method == http.MethodDelete {
				return map[string]any{"password": b["password"]}
			}
			return b
		}
		valid := body(providerBody(nil))
		for name, tt := range map[string]struct {
			do   func() (int, map[string]any)
			code int
			err  string
		}{
			"no password": {func() (int, map[string]any) {
				b := body(providerBody(nil))
				delete(b, "password")
				return s.browser(s.alice.cookie, method, providersPath(s.one, "idp"), b)
			}, http.StatusBadRequest, "current_password_required"},
			"a wrong password": {func() (int, map[string]any) {
				return s.browser(s.alice.cookie, method, providersPath(s.one, "idp"), body(wrong))
			}, http.StatusForbidden, "wrong_password"},
			"an access token": {func() (int, map[string]any) {
				return s.api(token, method, providersPath(s.one, "idp"), valid)
			}, http.StatusForbidden, "token_refused"},
			"an admin of another workspace": {func() (int, map[string]any) {
				return s.browser(s.bob.cookie, method, providersPath(bobs, "idp"), valid)
			}, http.StatusForbidden, "operator_only"},
			"a member": {func() (int, map[string]any) {
				return s.browser(s.bob.cookie, method, providersPath(s.one, "idp"), valid)
			}, http.StatusForbidden, "admin_only"},
			"nobody": {func() (int, map[string]any) {
				return s.browser("", method, providersPath(s.one, "idp"), valid)
			}, http.StatusUnauthorized, ""},
		} {
			code, got := tt.do()
			if code != tt.code || (tt.err != "" && got["code"] != tt.err) {
				t.Errorf("%s %s: %d %v", method, name, code, got)
			}
		}
	}
	if code, got := s.browser(s.bob.cookie, http.MethodGet, providersPath(s.one, ""), nil); code == http.StatusOK || got["providers"] != nil {
		t.Errorf("a member reads the providers: %d %v", code, got)
	}
	if s.providerRows() != 0 || s.providerEvents() != 0 {
		t.Fatalf("refused requests wrote %d rows and %d events", s.providerRows(), s.providerEvents())
	}
}

func TestAProviderIsSavedSealedAndItsSecretAppearsNowhere(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	logs := captureSlog(t)
	var replies []string
	do := func(method, path string, body any) (int, map[string]any) {
		code, got := s.browser(s.alice.cookie, method, path, body)
		raw, _ := json.Marshal(got)
		replies = append(replies, string(raw))
		return code, got
	}

	code, got := do(http.MethodPut, providersPath(s.one, "authentik"), providerBody(map[string]any{"scopes": []string{"openid", "email"}, "trust_email": true}))
	list, _ := got["providers"].([]any)
	if code != http.StatusOK || len(list) != 1 || got["pending_restart"] != true || got["public_url_set"] != true || got["public_url"] != "https://taskto.example.com" {
		t.Fatalf("%d %v", code, got)
	}
	p := list[0].(map[string]any)
	if p["id"] != "authentik" || p["client_secret"] != "set" || p["active"] != false || p["trust_email"] != true ||
		p["callback_url"] != "https://taskto.example.com/api/sso/authentik/callback" {
		t.Fatalf("%v", p)
	}
	do(http.MethodGet, providersPath(s.one, ""), nil)
	do(http.MethodPut, providersPath(s.one, "authentik"), providerBody(map[string]any{"client_secret": nil, "name": "Authentik 2"}))
	do(http.MethodPut, providersPath(s.one, "authentik"), providerBody(map[string]any{"issuer": "https://other.example.com/", "client_secret": nil}))
	do(http.MethodPut, providersPath(s.one, "authentik"), providerBody(map[string]any{"client_secret": "bad\nsecret"}))
	do(http.MethodPut, providersPath(s.one, "Bad_ID"), providerBody(nil))

	var events []string
	rows, err := s.db.Query(`SELECT action || details FROM audit_events WHERE action LIKE 'sso_provider_%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var e string
		if err := rows.Scan(&e); err != nil {
			t.Fatal(err)
		}
		events = append(events, e)
	}
	_ = rows.Close()
	if len(events) != 2 || !strings.Contains(events[0], `"created":true`) || !strings.Contains(events[0], `"secret_replaced":true`) ||
		!strings.Contains(events[1], `"created":false`) || !strings.Contains(events[1], `"secret_replaced":false`) {
		t.Fatalf("audit events: %v", events)
	}

	audittest.NoSecrets(t, s.db, map[string]string{"client secret": providerSecret, "password": fakePassword})
	for _, text := range append(replies, logs.String()) {
		if strings.Contains(text, providerSecret) || strings.Contains(text, fakePassword) {
			t.Fatalf("a secret is in %q", text)
		}
	}
	var sealed []byte
	if err := s.db.QueryRow(`SELECT client_secret FROM sso_providers WHERE id = 'authentik'`).Scan(&sealed); err != nil || bytes.Contains(sealed, []byte(providerSecret)) {
		t.Fatalf("the stored secret isn't sealed: %v", err)
	}
	files, _ := filepath.Glob(filepath.Join(s.dir, db.FileName+"*"))
	if len(files) == 0 {
		t.Fatal("no database file to look in")
	}
	for _, f := range files {
		if data, err := os.ReadFile(f); err != nil || bytes.Contains(data, []byte(providerSecret)) {
			t.Fatalf("the secret is in %s (%v)", f, err)
		}
	}
}

func TestAnIssuerOrClientChangeNeedsANewSecretAndANameChangeDoesNot(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	path := providersPath(s.one, "idp")
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(map[string]any{"client_secret": nil})); code != http.StatusBadRequest ||
		got["code"] != "server_setting_invalid" || fmt.Sprint(got["params"]) != "map[reason:secret_required setting:sso_providers]" {
		t.Fatalf("a new provider with no secret: %d %v", code, got)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(nil)); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	for name, change := range map[string]map[string]any{
		"another issuer": {"issuer": "https://other.example.com/", "client_secret": nil},
		"another client": {"client_id": "other", "client_secret": nil},
	} {
		code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(change))
		if code != http.StatusBadRequest || got["code"] != "server_setting_invalid" {
			t.Errorf("%s with no secret: %d %v", name, code, got)
		}
	}
	events := s.providerEvents()
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(map[string]any{"client_secret": nil, "name": "Renamed", "trust_email": true})); code != http.StatusOK {
		t.Fatalf("a name change keeps the secret: %d %v", code, got)
	}
	if s.providerEvents() != events+1 {
		t.Fatal("a saved change records one event")
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(map[string]any{"issuer": "https://other.example.com/"})); code != http.StatusOK {
		t.Fatalf("a new secret with another issuer: %d %v", code, got)
	}
}

func TestOnlyTheFieldsOfAProviderAreAccepted(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	path := providersPath(s.one, "idp")
	for name, body := range map[string]map[string]any{
		"a secret read from a file":     providerBody(map[string]any{"client_secret": map[string]any{"file": "/etc/hostname"}}),
		"a secret from the environment": providerBody(map[string]any{"client_secret": map[string]any{"env": "HOME"}}),
		"a providers file path":         providerBody(map[string]any{"sso_providers": "/etc/taskto/sso.json"}),
		"an unknown field":              providerBody(map[string]any{"extra": true}),
		"scopes of the wrong type":      providerBody(map[string]any{"scopes": "openid"}),
	} {
		if code, got := s.browser(s.alice.cookie, http.MethodPut, path, body); code != http.StatusBadRequest || got["code"] != "invalid_json" {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPut, providersPath(s.one, "wide"), providerBody(map[string]any{
		"client_id": strings.Repeat("é", 300), "issuer": "https://auth.example.com/" + strings.Repeat("é", 300)})); code != http.StatusOK {
		t.Errorf("fields of 300 characters of 2 bytes each: %d %v", code, got)
	}
	s.exec(`DELETE FROM sso_providers`)
	s.exec(`DELETE FROM audit_events WHERE action LIKE 'sso_provider_%'`)
	for name, body := range map[string]map[string]any{
		"an http issuer":        providerBody(map[string]any{"issuer": "http://localhost:9000/"}),
		"an issuer with a path": providerBody(map[string]any{"issuer": "https://auth.example.com/?x=1"}),
		"no name":               providerBody(map[string]any{"name": ""}),
		"no scope openid":       providerBody(map[string]any{"scopes": []string{"email"}}),
		"an empty secret":       providerBody(map[string]any{"client_secret": ""}),
		"a very long secret":    providerBody(map[string]any{"client_secret": strings.Repeat("x", 2000)}),
		"an issuer over 512":    providerBody(map[string]any{"issuer": "https://auth.example.com/" + strings.Repeat("a", 600)}),
		"a client id over 512":  providerBody(map[string]any{"client_id": strings.Repeat("c", 600)}),
	} {
		if code, got := s.browser(s.alice.cookie, http.MethodPut, path, body); code != http.StatusBadRequest || got["code"] != "server_setting_invalid" {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	for _, id := range []string{"Bad_ID", "-" + "idp"} {
		if code, got := s.browser(s.alice.cookie, http.MethodPut, providersPath(s.one, id), providerBody(nil)); code != http.StatusBadRequest || got["code"] != "server_setting_invalid" {
			t.Errorf("the id %q: %d %v", id, code, got)
		}
	}
	if s.providerRows() != 0 || s.providerEvents() != 0 {
		t.Fatalf("refused requests wrote %d rows and %d events", s.providerRows(), s.providerEvents())
	}
}

func TestThePathOfTheProvidersFileIsNotSettableOnTheScreen(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	body := withPassword(changes("sso_providers", "/etc/taskto/sso.json"))
	code, got := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), body)
	if code != http.StatusConflict || got["code"] != "server_setting_not_editable" {
		t.Fatalf("%d %v", code, got)
	}
	if s.settingRows() != 0 {
		t.Fatal("wrote a row")
	}
}

func TestAHostThatNamesTheProvidersFileKeepsAuthority(t *testing.T) {
	for name, args := range map[string][]string{
		"a file":            {"-public-url", "https://taskto.example.com", "-sso-providers", "/etc/taskto/sso.json"},
		"an empty path pin": {"-public-url", "https://taskto.example.com", "-sso-providers="},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := settingsStackWith(t, args)
			for _, method := range []string{http.MethodPut, http.MethodDelete} {
				body := providerBody(nil)
				if method == http.MethodDelete {
					body = map[string]any{"password": fakePassword}
				}
				code, got := s.browser(s.alice.cookie, method, providersPath(s.one, "idp"), body)
				if code != http.StatusConflict || got["code"] != "server_setting_pinned" {
					t.Errorf("%s: %d %v", method, code, got)
				}
			}
			code, got := s.browser(s.alice.cookie, http.MethodGet, providersPath(s.one, ""), nil)
			if code != http.StatusOK || got["pinned_by"] == "" {
				t.Fatalf("%d %v", code, got)
			}
			if s.providerRows() != 0 || s.providerEvents() != 0 {
				t.Fatal("a pinned host was written to")
			}
		})
	}
}

func TestAProviderNeedsAPublicURLAndCanBeRemoved(t *testing.T) {
	s, _ := settingsStackWith(t, nil)
	if code, got := s.browser(s.alice.cookie, http.MethodPut, providersPath(s.one, "idp"), providerBody(nil)); code != http.StatusBadRequest ||
		got["code"] != "server_setting_invalid" || fmt.Sprint(got["params"]) != "map[reason:public_url setting:public_url]" {
		t.Fatalf("%d %v", code, got)
	}
	s, _ = settingsStackWith(t, publicURLArgs)
	if code, got := s.browser(s.alice.cookie, http.MethodDelete, providersPath(s.one, "idp"), map[string]any{"password": fakePassword}); code != http.StatusNotFound {
		t.Fatalf("removing what isn't there: %d %v", code, got)
	}
	s.browser(s.alice.cookie, http.MethodPut, providersPath(s.one, "idp"), providerBody(nil))
	code, got := s.browser(s.alice.cookie, http.MethodDelete, providersPath(s.one, "idp"), map[string]any{"password": fakePassword})
	if list, _ := got["providers"].([]any); code != http.StatusOK || len(list) != 0 || s.providerRows() != 0 {
		t.Fatalf("%d %v", code, got)
	}
	if s.providerEvents() != 2 {
		t.Fatalf("%d events", s.providerEvents())
	}
}

func TestEachProviderEventNamesItsActorWorkspaceAndTarget(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	id := "0-" + "idp"
	if code, got := s.browser(s.alice.cookie, http.MethodPut, providersPath(s.one, id), providerBody(nil)); code != http.StatusOK {
		t.Fatalf("an id that ends in a dash form: %d %v", code, got)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodDelete, providersPath(s.one, id), map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	rows, err := s.db.Query(`SELECT action, actor_id, workspace_id, target_type, target_id, details FROM audit_events WHERE action LIKE 'sso_provider_%' ORDER BY id`)
	if err != nil {
		t.Fatal(err)
	}
	defer func() { _ = rows.Close() }()
	want := []struct{ action, details string }{
		{"sso_provider_saved", `{"created":true,"provider":"0-idp","secret_replaced":true}`},
		{"sso_provider_removed", `{"provider":"0-idp"}`},
	}
	n := 0
	for rows.Next() {
		var action, targetType, details string
		var actor, workspace, target int64
		if err := rows.Scan(&action, &actor, &workspace, &targetType, &target, &details); err != nil {
			t.Fatal(err)
		}
		if n >= len(want) || action != want[n].action || details != want[n].details || actor != s.alice.id ||
			workspace != s.one || targetType != "workspace" || target != s.one {
			t.Errorf("event %d: %s actor %d workspace %d target %s/%d %s", n, action, actor, workspace, targetType, target, details)
		}
		n++
	}
	if n != len(want) {
		t.Fatalf("%d events", n)
	}
}

func TestChangingThePublicURLTakesThePasswordOnceProvidersAreConfigured(t *testing.T) {
	s, _ := settingsStackWith(t, nil, "public_url")
	change := changes("public_url", "https://taskto.example.com")
	if code, got := s.patchSettings(s.alice.cookie, s.one, change); code != http.StatusOK {
		t.Fatalf("with no providers it needs no password: %d %v", code, got)
	}
	s.exec(`DELETE FROM server_settings`)
	s.exec(`INSERT INTO sso_providers (id, name, issuer, client_id, client_secret, scopes, trust_email, revision, updated_at)
		VALUES ('idp', 'Idp', 'https://idp.example.com', 'c', x'00', '["openid"]', 0, '00000000000000000000000000000000', 'x')`)
	rows, events := s.settingRows(), s.settingEvents()
	if code, got := s.patchSettings(s.alice.cookie, s.one, change); code != http.StatusBadRequest || got["code"] != "current_password_required" {
		t.Fatalf("%d %v", code, got)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(change, "password", "fake-wrong-password")); code != http.StatusForbidden || got["code"] != "wrong_password" {
		t.Fatalf("%d %v", code, got)
	}
	if s.settingRows() != rows || s.settingEvents() != events {
		t.Fatal("a refused change wrote")
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(change)); code != http.StatusOK {
		t.Fatalf("with the password: %d %v", code, got)
	}
}

func TestProviderChangesNeedTheSecondStepOfAnOperatorWhoHasOne(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	recovery := s.turnOnTwoFactor(s.alice)
	path := providersPath(s.one, "idp")
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		for name, code := range map[string]any{"no code": nil, "an empty one": "", "a wrong one": "000000"} {
			body := providerBody(nil)
			if method == http.MethodDelete {
				body = map[string]any{"password": fakePassword}
			}
			if code != nil {
				body["code"] = code
			}
			if status, got := s.browser(s.alice.cookie, method, path, body); status != http.StatusForbidden || got["code"] != "wrong_two_factor_code" {
				t.Errorf("%s with %s: %d %v", method, name, status, got)
			}
		}
	}
	if s.providerRows() != 0 || s.providerEvents() != 0 {
		t.Fatalf("a refused code wrote %d rows and %d events", s.providerRows(), s.providerEvents())
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(map[string]any{"code": recovery[0]})); code != http.StatusOK {
		t.Fatalf("a valid code: %d %v", code, got)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword, "code": recovery[1]}); code != http.StatusOK {
		t.Fatalf("a valid code to remove: %d %v", code, got)
	}
}
