package server

import (
	"fmt"
	"net/http"
	"sync"
	"testing"
)

func expecting(name string, value any, expected string) map[string]any {
	return map[string]any{"changes": []any{map[string]any{"name": name, "value": value, "expected": expected}}}
}

func (s *stack) savedValue(name string) string {
	s.t.Helper()
	var v string
	if err := s.db.QueryRow(`SELECT coalesce(value, '') FROM server_settings WHERE name = ?`, name).Scan(&v); err != nil {
		s.t.Fatal(err)
	}
	return v
}

func TestASaveFromAStaleViewIsRefusedWithTheCurrentValueAndWritesNothing(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	path := settingsPath(s.one)
	_, list := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	opened := settingNamed(t, list, "push_contact")["value"].(string)

	if code, body := s.patchSettings(s.alice.cookie, s.one, expecting("push_contact", "mailto:b@example.org", opened)); code != http.StatusOK {
		t.Fatalf("the first tab's save: %d %v", code, body)
	}
	rows, events := s.settingRows(), s.settingEvents()

	for name, body := range map[string]map[string]any{
		"another value":         expecting("push_contact", "mailto:a@example.org", opened),
		"the value it now has":  expecting("push_contact", "mailto:b@example.org", opened),
		"a clear":               expecting("push_contact", nil, opened),
		"a batch with one move": {"changes": []any{map[string]any{"name": "workspace_creation", "value": "admins"}, expecting("push_contact", "mailto:a@example.org", opened)["changes"].([]any)[0]}},
	} {
		code, got := s.patchSettings(s.alice.cookie, s.one, body)
		if code != http.StatusConflict || got["code"] != "server_setting_changed" ||
			fmt.Sprint(got["params"]) != "map[current:mailto:b@example.org setting:push_contact]" || got["settings"] != nil {
			t.Errorf("%s: %d %v", name, code, got)
		}
		if s.savedValue("push_contact") != "mailto:b@example.org" || s.settingRows() != rows || s.settingEvents() != events {
			t.Fatalf("%s: a refused save wrote", name)
		}
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPost, path+"/impact", expecting("push_contact", "mailto:a@example.org", opened)); code != http.StatusConflict || got["code"] != "server_setting_changed" {
		t.Errorf("the preview of a stale change: %d %v", code, got)
	}

	if code, body := s.patchSettings(s.alice.cookie, s.one, expecting("push_contact", "mailto:a@example.org", "mailto:b@example.org")); code != http.StatusOK ||
		settingNamed(t, body, "push_contact")["value"] != "mailto:a@example.org" {
		t.Fatalf("asked again on the current value: %d %v", code, body)
	}
	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("push_contact", "mailto:c@example.org")); code != http.StatusOK {
		t.Fatalf("a change with no expected value: %d %v", code, body)
	}
}

func TestTwoSavesRacingOnOneSettingSaveOnlyOne(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	_, list := s.browser(s.alice.cookie, http.MethodGet, settingsPath(s.one), nil)
	opened := settingNamed(t, list, "push_contact")["value"].(string)
	values := []string{"mailto:a@example.org", "mailto:b@example.org"}
	codes := make([]int, len(values))
	var wg sync.WaitGroup
	for i, v := range values {
		wg.Go(func() {
			codes[i], _ = s.patchSettings(s.alice.cookie, s.one, expecting("push_contact", v, opened))
		})
	}
	wg.Wait()
	won := ""
	for i, code := range codes {
		switch code {
		case http.StatusOK:
			if won != "" {
				t.Fatalf("both saves were accepted: %v", codes)
			}
			won = values[i]
		case http.StatusConflict:
		default:
			t.Fatalf("codes %v", codes)
		}
	}
	if won == "" || s.savedValue("push_contact") != won || s.settingEvents() != 1 {
		t.Fatalf("codes %v, saved %q, %d events", codes, s.savedValue("push_contact"), s.settingEvents())
	}
}

func TestASecretAndAGuardedSettingAreComparedAsTheListShowsThem(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	if code, body := s.patchSettings(s.alice.cookie, s.one, expecting("test_secret", "first-value", "not set")); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	code, got := s.patchSettings(s.alice.cookie, s.one, expecting("test_secret", "second-value", "not set"))
	if code != http.StatusConflict || fmt.Sprint(got["params"]) != "map[current:set setting:test_secret]" {
		t.Fatalf("a secret saved meanwhile: %d %v", code, got)
	}

	path := settingsPath(s.one)
	if code, body := s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(expecting("provider_egress_workspace", "public", "any"))); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	events := s.settingEvents()
	code, got = s.browser(s.alice.cookie, http.MethodPatch, path, withPassword(expecting("provider_egress_workspace", "public", "any")))
	if code != http.StatusConflict || got["code"] != "server_setting_changed" || s.settingEvents() != events {
		t.Fatalf("a guarded change from a stale view: %d %v", code, got)
	}
}

func TestTheExpectedValueIsAString(t *testing.T) {
	s, _ := settingsStackWith(t, nil, writableSettings...)
	for name, raw := range map[string]string{
		"null":             `{"changes":[{"name":"push_contact","value":"mailto:a@example.org","expected":null}]}`,
		"a number":         `{"changes":[{"name":"push_contact","value":"mailto:a@example.org","expected":5}]}`,
		"given twice":      `{"changes":[{"name":"push_contact","value":"mailto:a@example.org","expected":"","expected":""}]}`,
		"in another case":  `{"changes":[{"name":"push_contact","value":"mailto:a@example.org","Expected":""}]}`,
		"at the top level": `{"changes":[{"name":"push_contact","value":"mailto:a@example.org"}],"expected":""}`,
	} {
		if rec := s.rawPatchSettings(s.alice.cookie, s.one, []byte(raw)); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatal("a bad body wrote")
	}
}

func TestAProviderChangedInAnotherTabIsRefusedAndNotSavedOver(t *testing.T) {
	s, _ := settingsStackWith(t, publicURLArgs)
	path := providersPath(s.one, "idp")
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(map[string]any{"revision": ""})); code != http.StatusOK {
		t.Fatalf("a new provider: %d %v", code, got)
	}
	_, list := s.browser(s.alice.cookie, http.MethodGet, providersPath(s.one, ""), nil)
	opened, _ := list["providers"].([]any)[0].(map[string]any)["revision"].(string)
	if opened == "" {
		t.Fatalf("the list has no revision: %v", list)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, providerBody(map[string]any{"name": "Second tab", "client_secret": nil, "revision": opened})); code != http.StatusOK {
		t.Fatalf("the other tab's save: %d %v", code, got)
	}
	events := s.providerEvents()
	stale := map[string]struct {
		method string
		body   map[string]any
	}{
		"a save from the old form":      {http.MethodPut, providerBody(map[string]any{"name": "First tab", "client_secret": nil, "revision": opened})},
		"a removal from the old view":   {http.MethodDelete, map[string]any{"password": fakePassword, "revision": opened}},
		"a new provider with a used id": {http.MethodPut, providerBody(map[string]any{"name": "First tab", "revision": ""})},
		"a removal of one never opened": {http.MethodDelete, map[string]any{"password": fakePassword, "revision": ""}},
	}
	for name, tt := range stale {
		code, got := s.browser(s.alice.cookie, tt.method, path, tt.body)
		if code != http.StatusConflict || got["code"] != "server_setting_changed" || fmt.Sprint(got["params"]) != "map[setting:sso_providers]" {
			t.Errorf("%s: %d %v", name, code, got)
		}
		if s.providerRows() != 1 || s.providerEvents() != events || s.scalar(`SELECT count(*) FROM sso_providers WHERE name = 'Second tab'`) != 1 {
			t.Fatalf("%s: a refused change wrote", name)
		}
	}
	withNull := providerBody(nil)
	withNull["revision"] = nil
	if code, got := s.browser(s.alice.cookie, http.MethodPut, path, withNull); code != http.StatusBadRequest || got["code"] != "invalid_json" {
		t.Errorf("a null revision: %d %v", code, got)
	}
	_, list = s.browser(s.alice.cookie, http.MethodGet, providersPath(s.one, ""), nil)
	current := list["providers"].([]any)[0].(map[string]any)["revision"].(string)
	if code, got := s.browser(s.alice.cookie, http.MethodDelete, path, map[string]any{"password": fakePassword, "revision": current}); code != http.StatusOK || s.providerRows() != 0 {
		t.Fatalf("a removal on the current revision: %d %v", code, got)
	}
}
