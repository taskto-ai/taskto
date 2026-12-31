package server

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/serversettings"
)

const (
	signInOwnHost    = "tasks.example.org"
	signInSecondHost = "example.com"
)

func (s *stack) settingsAt(host, method string, body any) (int, map[string]any) {
	s.t.Helper()
	rec := s.request(method, settingsPath(s.one), body, sameOrigin(s.alice.cookie), func(r *http.Request) { r.Host = host })
	return rec.Code, decode(rec)
}

func signInHostStack(t *testing.T) *stack {
	t.Helper()
	s, _ := settingsStackBound(t, []string{"-public-url", "https://" + signInOwnHost}, func([]serversettings.Descriptor) {}, true)
	return s
}

func wantThisAddress(t *testing.T, code int, body map[string]any, setting string) {
	t.Helper()
	params, _ := body["params"].(map[string]any)
	if code != http.StatusBadRequest || body["code"] != "server_setting_invalid" || params["reason"] != "this_address" || params["setting"] != setting {
		t.Fatalf("%d %v", code, body)
	}
}

func TestTheOperatorSeesTheOtherNamesAndTurnsTheRefusalOnFromAnOwnOne(t *testing.T) {
	s := signInHostStack(t)
	refuse := withPassword(changes("sign_in_host_check", "refuse"))

	code, body := s.settingsAt(signInSecondHost, http.MethodGet, nil)
	if got := settingNamed(t, body, "sign_in_host_check"); code != http.StatusOK || got["value"] != "warn" || got["restart_required"] != false || fmt.Sprint(got["other_hosts"]) != "["+signInSecondHost+"]" {
		t.Fatalf("%d %v", code, got)
	}
	if code, body := s.settingsAt(signInOwnHost, http.MethodPatch, changes("sign_in_host_check", "refuse")); code != http.StatusBadRequest || body["code"] != "current_password_required" {
		t.Fatalf("without a password: %d %v", code, body)
	}
	code, body = s.settingsAt(signInSecondHost, http.MethodPatch, refuse)
	wantThisAddress(t, code, body, "sign_in_host_check")
	if s.settingRows() != 0 || s.settingEvents() != 0 {
		t.Fatalf("a refused change wrote %d rows and %d events", s.settingRows(), s.settingEvents())
	}

	if code, body := s.settingsAt(signInOwnHost, http.MethodPatch, refuse); code != http.StatusOK {
		t.Fatalf("from the server's own name: %d %v", code, body)
	}
	if code, body := s.settingsAt(signInSecondHost, http.MethodGet, nil); code != http.StatusUnauthorized || body["code"] != "sign_in_address" {
		t.Fatalf("under the second name: %d %v", code, body)
	}
	if code, body := s.settingsAt("localhost:9000", http.MethodPatch, withPassword(changes("sign_in_host_check", "warn"))); code != http.StatusOK {
		t.Fatalf("over a tunnel: %d %v", code, body)
	}
	if code, _ := s.settingsAt(signInSecondHost, http.MethodGet, nil); code != http.StatusOK {
		t.Fatalf("after the refusal was turned off: %d", code)
	}
	events := s.savedEvents()
	if len(events) != 2 || events[0].details["to"] != "refuse" || events[0].details["widened"] != false || events[1].details["to"] != "warn" || events[1].details["widened"] != true {
		t.Fatalf("events: %+v", events)
	}
}

func TestANameJustAddedDoesNotCountBeforeTheRestart(t *testing.T) {
	s := signInHostStack(t)
	if code, body := s.settingsAt(signInSecondHost, http.MethodPatch, withPassword(changes("sign_in_hosts", signInSecondHost))); code != http.StatusOK || settingNamed(t, body, "sign_in_hosts")["pending_restart"] != true {
		t.Fatalf("%d %v", code, body)
	}
	code, body := s.settingsAt(signInSecondHost, http.MethodPatch, withPassword(changes("sign_in_host_check", "refuse")))
	wantThisAddress(t, code, body, "sign_in_host_check")
}

func TestWhileOtherNamesAreRefusedThisOneCannotBeTakenOffTheList(t *testing.T) {
	s, _ := settingsStackBound(t, []string{"-sign-in-host-check", "refuse"}, func([]serversettings.Descriptor) {}, true)
	code, body := s.settingsAt(signInSecondHost, http.MethodPatch, changes("public_url", "https://"+signInOwnHost))
	wantThisAddress(t, code, body, "public_url")
	if code, body := s.settingsAt(signInSecondHost, http.MethodPatch, withPassword(changes("public_url", "https://"+signInOwnHost, "sign_in_hosts", signInSecondHost))); code != http.StatusOK {
		t.Fatalf("with this name on the list: %d %v", code, body)
	}
	code, body = s.settingsAt(signInSecondHost, http.MethodPatch, withPassword(changes("sign_in_hosts", nil)))
	wantThisAddress(t, code, body, "sign_in_hosts")
}
