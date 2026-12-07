package server

import (
	"crypto/sha256"
	"encoding/hex"
	"encoding/json"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/serverkey"
)

const (
	subjectCanary  = "canary-" + "subject" + "-value-7"
	callbackOrigin = "https://taskto.example.com"
)

func (s *stack) bindingOf(id, secret, subject string) string {
	s.t.Helper()
	key, err := serverkey.Load(s.dir)
	if err != nil {
		s.t.Fatal(err)
	}
	acc := auth.New(s.db, auth.Options{Key: key})
	return acc.SignInBinding(auth.SSOProvider{ID: id, Name: "Authentik", Issuer: "https://auth.example.com/application/o/taskto/",
		ClientID: "taskto", ClientSecret: secret, Scopes: []string{"openid", "email", "profile"}, Screen: true}, subject, callbackOrigin)
}

func (s *stack) markSession(cookie, method, binding string, age time.Duration) {
	s.t.Helper()
	sum := sha256.Sum256([]byte(cookie))
	s.exec(`UPDATE sessions SET login_method = ?, sso_binding = ?, created_at = ? WHERE token_hash = ?`,
		method, binding, time.Now().UTC().Add(-age).Format("2006-01-02T15:04:05.000Z"), hex.EncodeToString(sum[:]))
}

func (s *stack) linkIdentity(user int64, subject string) {
	s.t.Helper()
	s.exec(`INSERT INTO user_identities (issuer, subject, user_id) VALUES ('https://auth.example.com/application/o/taskto/', ?, ?)`, subject, user)
}

func TestAnOperatorWithNoPasswordConfirmsAGuardedChangeWithAFreshProviderSignIn(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs, writableSettings...)
	s.exec(`UPDATE users SET password_hash = '' WHERE id = ?`, s.alice.id)
	path := settingsPath(s.one)
	change := changes("provider_egress_workspace", "public")
	noPassword := func(body map[string]any) map[string]any { return guarded(body, map[string]any{}) }

	s.markSession(s.alice.cookie, "sso", "abc", 0)
	code, got := s.browser(s.alice.cookie, http.MethodPatch, path, noPassword(change))
	if code != http.StatusOK || s.settingRows() != 1 || s.settingEvents() != 1 {
		t.Fatalf("a fresh provider sign-in: %d %v", code, got)
	}

	s.markSession(s.alice.cookie, "sso", "abc", 6*time.Minute)
	code, got = s.browser(s.alice.cookie, http.MethodPatch, path, noPassword(changes("provider_egress_workspace", "public,hooks.example.org")))
	if code != http.StatusForbidden || got["code"] != "reauth_sign_in_required" || s.settingEvents() != 1 {
		t.Fatalf("a stale one: %d %v", code, got)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, providersPath(s.one, ""), nil); code != http.StatusOK {
		t.Fatalf("the list needs no proof: %d", code)
	}
	for _, method := range []string{http.MethodPut, http.MethodDelete} {
		body := map[string]any{}
		if method == http.MethodPut {
			body = providerBody(map[string]any{"password": nil})
		}
		code, got := s.browser(s.alice.cookie, method, providersPath(s.one, "idp"), body)
		if code != http.StatusForbidden || got["code"] != "reauth_sign_in_required" {
			t.Errorf("%s with a stale session: %d %v", method, code, got)
		}
	}
	s.markSession(s.alice.cookie, "password", "", 0)
	code, got = s.browser(s.alice.cookie, http.MethodPatch, path, noPassword(change))
	if code != http.StatusForbidden || got["code"] != "reauth_sign_in_required" {
		t.Errorf("a fresh password session: %d %v", code, got)
	}
	s.markSession(s.alice.cookie, "sso", "", 0)
	code, got = s.browser(s.alice.cookie, http.MethodPatch, path, noPassword(change))
	if code != http.StatusForbidden || got["code"] != "reauth_sign_in_required" {
		t.Errorf("a provider session with no binding: %d %v", code, got)
	}
	if s.providerRows() != 0 || s.providerEvents() != 0 || s.settingEvents() != 1 {
		t.Fatal("a refused request wrote")
	}
}

func TestPasswordsAreTurnedOffOnlyByASessionOfAProviderThatWillStart(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs, writableSettings...)
	logs := captureSlog(t)
	var replies []string
	do := func(method, path string, body any) (int, map[string]any) {
		code, got := s.browser(s.alice.cookie, method, path, body)
		raw, _ := json.Marshal(got)
		replies = append(replies, string(raw))
		return code, got
	}
	if code, got := do(http.MethodPut, providersPath(s.one, "idp"), providerBody(nil)); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	s.linkIdentity(s.alice.id, subjectCanary)
	off := withPassword(changes("disable_password_login", "true"))
	binding := s.bindingOf("idp", providerSecret, subjectCanary)

	code, got := do(http.MethodPatch, settingsPath(s.one), off)
	params, _ := got["params"].(map[string]any)
	if code != http.StatusBadRequest || got["code"] != "server_setting_invalid" || params["reason"] != "provider_sign_in" {
		t.Fatalf("a password session: %d %v", code, got)
	}
	before := s.settingEvents()
	if before != 0 || s.settingRows() != 0 {
		t.Fatal("a refusal wrote")
	}
	s.markSession(s.alice.cookie, "sso", s.bindingOf("idp", "another-"+"secret-value", subjectCanary), 0)
	if code, got := do(http.MethodPatch, settingsPath(s.one), off); code != http.StatusBadRequest || s.settingRows() != 0 {
		t.Fatalf("a session of other credentials: %d %v", code, got)
	}
	s.markSession(s.alice.cookie, "sso", binding, 0)
	code, got = do(http.MethodPatch, settingsPath(s.one), off)
	if code != http.StatusOK || settingNamed(t, got, "disable_password_login")["pending_restart"] != true {
		t.Fatalf("the matching session: %d %v", code, got)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'server_setting_changed' ORDER BY id DESC LIMIT 1`).Scan(&details); err != nil {
		t.Fatal(err)
	}
	if !strings.Contains(details, "disable_password_login") || !strings.Contains(details, `"to":"true"`) {
		t.Fatalf("audit: %s", details)
	}

	s.markSession(s.alice.cookie, "password", "", 0)
	wider := providerBody(map[string]any{"client_secret": nil, "scopes": []string{"openid", "email", "forbidden_scope"}})
	if code, got := do(http.MethodPut, providersPath(s.one, "idp"), wider); code != http.StatusBadRequest {
		t.Fatalf("a password session changes the provider while passwords are off: %d %v", code, got)
	}
	if code, _ := do(http.MethodDelete, providersPath(s.one, "idp"), map[string]any{"password": fakePassword}); code != http.StatusBadRequest {
		t.Fatal("a password session removed the provider while passwords are off")
	}
	if s.providerRows() != 1 {
		t.Fatal("the provider changed")
	}
	back := withPassword(changes("disable_password_login", "false"))
	if code, got := do(http.MethodPatch, settingsPath(s.one), back); code != http.StatusOK {
		t.Fatalf("turning passwords back on: %d %v", code, got)
	}

	everything := strings.Join(replies, "\n") + logs.String() + details
	rows, err := s.db.Query(`SELECT details FROM audit_events`)
	if err != nil {
		t.Fatal(err)
	}
	for rows.Next() {
		var d string
		_ = rows.Scan(&d)
		everything += d
	}
	_ = rows.Close()
	for _, canary := range []string{subjectCanary, providerSecret, binding} {
		if strings.Contains(everything, canary) {
			t.Errorf("%q appears in a reply, a log or an audit event", canary[:12])
		}
	}
}

func TestAProviderReplyIsBuiltBeforeTheCommitSoAFailureChangesNothing(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs, writableSettings...)
	s.exec(`ALTER TABLE user_identities RENAME TO identities_away`)
	code, _ := s.browser(s.alice.cookie, http.MethodPut, providersPath(s.one, "idp"), providerBody(nil))
	s.exec(`ALTER TABLE identities_away RENAME TO user_identities`)
	if code != http.StatusInternalServerError || s.providerRows() != 0 || s.providerEvents() != 0 {
		t.Fatalf("%d, %d rows, %d events", code, s.providerRows(), s.providerEvents())
	}
}

func TestARefusalAfterAValidSecondStepLeavesEverythingAsItWas(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs, writableSettings...)
	recovery := s.turnOnTwoFactor(s.alice)
	if code, got := s.browser(s.alice.cookie, http.MethodPut, providersPath(s.one, "idp"), providerBody(map[string]any{"code": recovery[0]})); code != http.StatusOK {
		t.Fatalf("%d %v", code, got)
	}
	s.linkIdentity(s.alice.id, subjectCanary)
	spent := s.scalar(`SELECT count(*) FROM user_recovery_codes WHERE used_at IS NOT NULL`)
	events := s.scalar(`SELECT count(*) FROM audit_events`)
	revision := s.scalar(`SELECT count(DISTINCT revision) FROM sso_providers`)
	code, got := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(changes("disable_password_login", "true"), "code", recovery[1]))
	params, _ := got["params"].(map[string]any)
	if code != http.StatusBadRequest || params["reason"] != "provider_sign_in" {
		t.Fatalf("%d %v", code, got)
	}
	if s.scalar(`SELECT count(*) FROM user_recovery_codes WHERE used_at IS NOT NULL`) != spent || s.scalar(`SELECT count(*) FROM audit_events`) != events ||
		s.scalar(`SELECT count(DISTINCT revision) FROM sso_providers`) != revision || s.settingRows() != 0 {
		t.Fatal("a refused change spent a code or wrote")
	}
}
