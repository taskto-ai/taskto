package server

import (
	"crypto"
	"crypto/hmac"
	"encoding/base32"
	"encoding/binary"
	"fmt"
	"net/http"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit/audittest"
)

func guarded(body map[string]any, extra map[string]any) map[string]any {
	out := map[string]any{}
	for k, v := range body {
		out[k] = v
	}
	for k, v := range extra {
		out[k] = v
	}
	return out
}

func withPassword(body map[string]any, more ...any) map[string]any {
	extra := map[string]any{"password": fakePassword}
	for i := 0; i+1 < len(more); i += 2 {
		extra[more[i].(string)] = more[i+1]
	}
	return guarded(body, extra)
}

func TestAGuardedChangeNeedsThePasswordOfTheOneMakingIt(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	logs := captureSlog(t)
	change := changes("provider_egress_workspace", "public")
	path := settingsPath(s.one)

	refused := []struct {
		name string
		body map[string]any
		code int
		err  string
	}{
		{"no password", change, http.StatusBadRequest, "current_password_required"},
		{"a wrong password", guarded(change, map[string]any{"password": "fake-wrong-password"}), http.StatusForbidden, "wrong_password"},
		{"an empty password", guarded(change, map[string]any{"password": ""}), http.StatusBadRequest, "current_password_required"},
	}
	for _, tt := range refused {
		code, body := s.browser(s.alice.cookie, http.MethodPatch, path, tt.body)
		if code != tt.code || body["code"] != tt.err || body["settings"] != nil {
			t.Errorf("%s: %d %v", tt.name, code, body)
		}
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("refused requests wrote %d rows and %d events", s.settingRows(), s.settingEvents())
	}

	code, body := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(change))
	if got := settingNamed(t, body, "provider_egress_workspace"); code != http.StatusOK || got["value"] != "public" || got["source"] != "screen" || got["pending_restart"] != true {
		t.Fatalf("with the password: %d %v", code, body)
	}
	events := s.savedEvents()
	if len(events) != 1 || events[0].details["widened"] != false || events[0].details["setting"] != "provider_egress_workspace" || events[0].details["sealed"] != false {
		t.Fatalf("events: %+v", events)
	}
	if _, has := events[0].details["from"]; has {
		t.Errorf("a list of hosts and prefixes is not an audit value: %v", events[0].details)
	}

	audittest.NoSecrets(t, s.db, map[string]string{"password": fakePassword, "wrong password": "fake-wrong-password"})
	if strings.Contains(logs.String(), fakePassword) || strings.Contains(logs.String(), "fake-wrong-password") {
		t.Fatalf("the log holds a password: %s", logs)
	}
}

func TestAnUnguardedChangeNeedsNoPassword(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("push_contact", "mailto:ops@example.org")); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
}

func TestTheGuardedGateIsForTheOperatorsSessionAlone(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	body := withPassword(changes("provider_egress_workspace", "public"))
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")

	for name, tt := range map[string]struct {
		do   func() (int, map[string]any)
		code int
		err  string
	}{
		"an admin of a workspace they made": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodPatch, settingsPath(bobs), withPassword(changes("provider_egress_workspace", "public")))
		}, http.StatusForbidden, "operator_only"},
		"a member": {func() (int, map[string]any) {
			return s.browser(s.bob.cookie, http.MethodPatch, settingsPath(s.one), body)
		}, http.StatusForbidden, "admin_only"},
		"an access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodPatch, settingsPath(s.one), body)
		}, http.StatusForbidden, "token_refused"},
		"nobody": {func() (int, map[string]any) {
			return s.browser("", http.MethodPatch, settingsPath(s.one), body)
		}, http.StatusUnauthorized, ""},
	} {
		code, got := tt.do()
		if code != tt.code || (tt.err != "" && got["code"] != tt.err) {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatal("a refused request wrote")
	}
}

func TestAnOperatorWithNoPasswordAndNoProviderSignInIsToldSoAndNothingIsWritten(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	s.exec(`UPDATE users SET password_hash = '' WHERE id = ?`, s.alice.id)
	code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(changes("provider_egress_workspace", "public")))
	if code != http.StatusForbidden || body["code"] != "reauth_sign_in_required" || s.settingRows() != 0 {
		t.Fatalf("%d %v", code, body)
	}
}

func TestAnOperatorWhoLostTheRoleAfterThePasswordWasCheckedChangesNothing(t *testing.T) {
	for name, lose := range map[string]string{
		"disabled":           `UPDATE users SET disabled_at = '2026-12-05T00:00:00Z' WHERE id = ?`,
		"no longer an admin": `UPDATE memberships SET role = 'member' WHERE workspace_id = (SELECT id FROM workspaces WHERE is_setup = 1) AND user_id = ?`,
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := settingsStackWith(t, nil, writableSettings...)
			s.hooks.BeforeBegin(func() { s.exec(lose, s.alice.id) })
			code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(changes("provider_egress_workspace", "public")))
			if code == http.StatusOK || (body["code"] != "operator_only" && body["code"] != "not_logged_in") || s.settingRows() != 0 || s.settingEvents() != 0 {
				t.Fatalf("%d %v, %d rows, %d events", code, body, s.settingRows(), s.settingEvents())
			}
		})
	}
}

func TestWideningEgressIsConfirmedByTypingAndTheServerChecksIt(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.one)
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(changes("provider_egress_personal", "public"))); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	rows, events := s.settingRows(), s.settingEvents()
	widen := changes("provider_egress_personal", "10.0.0.0/8", "push_contact", "mailto:ops@example.org")

	for _, phrase := range []any{nil, "", "yes", "ALLOW PRIVATE NETWORK", "allow private network "} {
		extra := []any{}
		if phrase != nil {
			extra = append(extra, "confirm", phrase)
		}
		code, body := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(widen, extra...))
		if code != http.StatusBadRequest || body["code"] != "server_setting_confirmation" || body["params"].(map[string]any)["reason"] != "phrase" {
			t.Errorf("phrase %v: %d %v", phrase, code, body)
		}
	}
	if s.settingRows() != rows || s.settingEvents() != events {
		t.Fatal("a refused widening wrote, or the other change of its batch did")
	}
	code, body := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(widen, "confirm", "allow private network"))
	if code != http.StatusOK || settingNamed(t, body, "provider_egress_personal")["value"] != "10.0.0.0/8" {
		t.Fatalf("with the phrase: %d %v", code, body)
	}
	all := s.savedEvents()
	if last := all[len(all)-2]; last.details["widened"] != true || last.details["setting"] != "provider_egress_personal" {
		t.Errorf("the widening event: %v", last.details)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(changes("provider_egress_personal", "public"))); code != http.StatusOK {
		t.Fatal("narrowing needs no phrase")
	}
}

func TestAHostPinnedEgressStaysWhateverIsSent(t *testing.T) {
	s, _ := settingsStackWith(t, []string{"-provider-egress-workspace", "public", "-integration-egress", "public"}, writableSettings...)
	for _, name := range []string{"provider_egress_workspace", "integration_egress"} {
		code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(changes(name, "any"), "confirm", "allow private network"))
		if code != http.StatusConflict || body["code"] != "server_setting_pinned" {
			t.Errorf("%s: %d %v", name, code, body)
		}
		if code, body := s.browser(s.alice.cookie, http.MethodPatch, settingsPath(s.one), withPassword(changes(name, nil))); code != http.StatusConflict || body["code"] != "server_setting_pinned" {
			t.Errorf("%s cleared: %d %v", name, code, body)
		}
	}
	_, list := s.browser(s.alice.cookie, http.MethodGet, settingsPath(s.one), nil)
	if got := settingNamed(t, list, "provider_egress_workspace"); got["value"] != "public" || got["source"] != "host" || got["editable"] != false {
		t.Fatalf("%v", got)
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatal("wrote")
	}
}

func TestATrustedProxyChangeNeedsTheAddressTheServerReads(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.one)
	via := func(body map[string]any) (int, map[string]any) {
		rec := s.request(http.MethodPatch, path, withPassword(body), sameOrigin(s.alice.cookie), func(r *http.Request) {
			r.RemoteAddr = "192.0.2.10:4444"
			r.Header.Set("X-Forwarded-For", "198.51.100.7")
		})
		return rec.Code, decode(rec)
	}
	set := changes("trusted_proxies", "192.0.2.0/24")

	for name, extra := range map[string]map[string]any{
		"no address":       {"confirm": "trust these addresses"},
		"the proxy's":      {"confirm": "trust these addresses", "confirm_address": "192.0.2.10"},
		"no phrase":        {"confirm_address": "198.51.100.7"},
		"the wrong phrase": {"confirm": "yes", "confirm_address": "198.51.100.7"},
	} {
		code, body := via(guarded(set, extra))
		if code != http.StatusBadRequest || body["code"] != "server_setting_confirmation" {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	if s.settingRows() != 0 {
		t.Fatal("a refused change wrote")
	}
	code, body := via(guarded(set, map[string]any{"confirm": "trust these addresses", "confirm_address": "198.51.100.7"}))
	if code != http.StatusOK || settingNamed(t, body, "trusted_proxies")["value"] != "192.0.2.0/24" {
		t.Fatalf("%d %v", code, body)
	}
	if events := s.savedEvents(); len(events) != 1 || events[0].details["widened"] != true {
		t.Fatalf("%+v", events)
	}
}

func TestThePreviewIsTheOperatorsAndWritesNothing(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.one) + "/preview/trusted-proxies"
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	value := map[string]any{"value": "192.0.2.0/24"}
	from := func(r *http.Request) {
		r.RemoteAddr = "192.0.2.10:4444"
		r.Header.Set("X-Forwarded-For", "198.51.100.7")
	}

	rec := s.request(http.MethodPost, path, value, sameOrigin(s.alice.cookie), from)
	got := decode(rec)
	if rec.Code != http.StatusOK || got["address"] != "198.51.100.7" || got["peer"] != "192.0.2.10" || got["limit_key"] != "198.51.100.7" ||
		got["forwarded"] != "read" || got["widens"] != true || got["current_address"] != "192.0.2.10" || got["phrase"] != "trust these addresses" {
		t.Fatalf("%d %v", rec.Code, got)
	}
	if rec.Header().Get("Cache-Control") != "no-store" {
		t.Errorf("cache: %v", rec.Header())
	}
	rec = s.request(http.MethodPost, path, value, sameOrigin(s.alice.cookie), func(r *http.Request) { r.RemoteAddr = "192.0.2.10:4444" })
	if got := decode(rec); rec.Code != http.StatusOK || got["forwarded"] != "unusable" || got["address"] != "192.0.2.10" {
		t.Errorf("a trusted peer with no chain: %d %v", rec.Code, got)
	}
	if rec := s.request(http.MethodPost, path, map[string]any{"value": "nonsense"}, sameOrigin(s.alice.cookie)); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "server_setting_invalid" {
		t.Errorf("a bad list: %d %s", rec.Code, rec.Body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, settingsPath(bobs)+"/preview/trusted-proxies", value); code != http.StatusForbidden || body["code"] != "operator_only" {
		t.Errorf("an admin of another workspace: %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, path, value); code != http.StatusForbidden || body["code"] != "admin_only" {
		t.Errorf("a member: %d %v", code, body)
	}
	if code, body := s.api(token, http.MethodPost, path, value); code != http.StatusForbidden || body["code"] != "token_refused" {
		t.Errorf("a token: %d %v", code, body)
	}
	if code, _ := s.browser("", http.MethodPost, path, value); code != http.StatusUnauthorized {
		t.Errorf("nobody: %d", code)
	}
	if rec := s.request(http.MethodGet, path, nil, sameOrigin(s.alice.cookie)); rec.Code != http.StatusMethodNotAllowed && rec.Code != http.StatusNotFound {
		t.Errorf("a GET: %d", rec.Code)
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatal("a preview wrote")
	}
}

func TestAMixedBatchIsGuardedAsAWholeAndRollsBackAsAWhole(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.one)
	mixed := changes("push_contact", "mailto:ops@example.org", "provider_egress_workspace", "public")
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, mixed); code != http.StatusBadRequest || body["code"] != "current_password_required" {
		t.Fatalf("%d %v", code, body)
	}
	if s.settingRows() != 0 {
		t.Fatal("the unguarded half was written")
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(mixed)); code != http.StatusOK {
		t.Fatalf("the retry: %d %v", code, body)
	}
	if s.settingRows() != 2 || s.settingEvents() != 2 {
		t.Fatalf("%d rows, %d events", s.settingRows(), s.settingEvents())
	}
}

func totpNow(t *testing.T, secret string) string {
	t.Helper()
	key, err := base32.StdEncoding.WithPadding(base32.NoPadding).DecodeString(secret)
	if err != nil {
		t.Fatal(err)
	}
	step := time.Now().Unix() / 30
	msg := make([]byte, 8)
	for i := range msg {
		msg[7-i] = byte(step >> (8 * i) & 0xff)
	}
	mac := hmac.New(crypto.SHA1.New, key)
	mac.Write(msg)
	sum := mac.Sum(nil)
	off := sum[len(sum)-1] & 0x0f
	return fmt.Sprintf("%06d", (binary.BigEndian.Uint32(sum[off:off+4])&0x7fffffff)%1000000)
}

func (s *stack) turnOnTwoFactor(c person) []string {
	s.t.Helper()
	code, enrol := s.browser(c.cookie, http.MethodPost, "/api/me/two-factor/enrol", map[string]any{"password": fakePassword})
	if code != http.StatusOK {
		s.t.Fatalf("enrol: %d %v", code, enrol)
	}
	code, done := s.browser(c.cookie, http.MethodPost, "/api/me/two-factor/confirm", map[string]any{
		"enrolment": enrol["enrolment"], "code": totpNow(s.t, enrol["secret"].(string)),
	})
	if code != http.StatusOK {
		s.t.Fatalf("confirm: %d %v", code, done)
	}
	var recovery []string
	for _, c := range done["recovery_codes"].([]any) {
		recovery = append(recovery, c.(string))
	}
	return recovery
}

func TestAGuardedChangeNeedsTheSecondStepOfAnOperatorWhoHasOne(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	recovery := s.turnOnTwoFactor(s.alice)
	path := settingsPath(s.one)
	change := changes("provider_egress_workspace", "public")

	for name, body := range map[string]map[string]any{
		"no code":      withPassword(change),
		"an empty one": withPassword(change, "code", ""),
		"a wrong one":  withPassword(change, "code", "000000"),
	} {
		code, got := s.browser(s.alice.cookie, http.MethodPatch, path, body)
		if code != http.StatusForbidden || got["code"] != "wrong_two_factor_code" {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("a refused code wrote %d rows and %d events", s.settingRows(), s.settingEvents())
	}
	code, got := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(change, "code", recovery[0]))
	if code != http.StatusOK || settingNamed(t, got, "provider_egress_workspace")["value"] != "public" {
		t.Fatalf("a valid code: %d %v", code, got)
	}
	if s.settingRows() != 1 || s.settingEvents() != 1 {
		t.Fatalf("%d rows, %d events", s.settingRows(), s.settingEvents())
	}
	code, got = s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(changes("provider_egress_workspace", "public,hooks.example.org"), "code", recovery[0]))
	if code != http.StatusForbidden || got["code"] != "wrong_two_factor_code" {
		t.Errorf("a recovery code used twice: %d %v", code, got)
	}
}

func TestThePreviewBodyIsAnObjectWithOneStringValue(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.one) + "/preview/trusted-proxies"
	for name, body := range map[string]any{
		"null":         map[string]any{"value": nil},
		"a number":     map[string]any{"value": 7},
		"a list":       map[string]any{"value": []string{"192.0.2.0/24"}},
		"no value":     map[string]any{},
		"another name": map[string]any{"value": "", "extra": 1},
	} {
		rec := s.request(http.MethodPost, path, body, sameOrigin(s.alice.cookie))
		if got := decode(rec); rec.Code != http.StatusBadRequest || got["code"] != "invalid_json" {
			t.Errorf("%s: %d %v", name, rec.Code, got)
		}
	}
	if rec := s.request(http.MethodPost, path, map[string]any{"value": ""}, sameOrigin(s.alice.cookie)); rec.Code != http.StatusOK {
		t.Errorf("an empty list: %d %s", rec.Code, rec.Body)
	}
}
