package server

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/serversettings"
)

func (s *stack) tokenCapEvents() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'server_setting_changed' AND details LIKE '%access_token_max_days%'`)
}

func (s *stack) tokenRows() int64 { return s.scalar(`SELECT count(*) FROM access_tokens`) }

func (s *stack) ageToken(made map[string]any, days int) {
	s.t.Helper()
	s.exec(`UPDATE access_tokens SET created_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', ?) WHERE id = ?`,
		fmt.Sprintf("-%d days", days), id(made["id"]))
}

func (s *stack) tokenUse(raw string) (api, mcp int) {
	s.t.Helper()
	api, _ = s.api(raw, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/members", s.one), nil)
	mcp, _, _ = s.tool(raw, "list_spaces", nil)
	return api, mcp
}

func TestATokenCapIsEnforcedOnTheAPIAndMCPAndOnlyAfterTheOperatorsConfirmedSave(t *testing.T) {
	s, _ := settingsStackBound(t, nil, func([]serversettings.Descriptor) {}, true)
	old, oldMade := s.newToken(s.alice.cookie, s.one, "old")
	s.ageToken(oldMade, 120)
	young, youngMade := s.newToken(s.alice.cookie, s.one, "young")
	bobs, _ := s.newToken(s.bob.cookie, s.one, "bobs")
	if api, mcp := s.tokenUse(old); api != http.StatusOK || mcp != http.StatusOK {
		t.Fatalf("with no cap an old token got %d on the API and %d on MCP", api, mcp)
	}

	cap90 := changes("access_token_max_days", "90")
	rows, tokens := s.settingRows(), s.tokenRows()
	code, body := s.patchSettings(s.alice.cookie, s.one, cap90)
	if code != http.StatusConflict || body["code"] != "server_setting_confirmation_required" {
		t.Fatalf("a cap without a receipt: %d %v", code, body)
	}
	if s.settingRows() != rows || s.tokenCapEvents() != 0 || s.tokenRows() != tokens {
		t.Fatal("a refused cap wrote")
	}
	code, preview := s.previewSettings(s.alice.cookie, s.one, cap90)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, preview)
	}
	removals, _ := preview["removals"].([]any)
	if len(removals) != 1 || removals[0].(map[string]any)["unit"] != "access_tokens" || removals[0].(map[string]any)["count"] != float64(1) {
		t.Fatalf("the preview: %v", preview)
	}
	if code, saved := s.patchSettings(s.alice.cookie, s.one, withReceipts(cap90, receiptsFrom(t, preview))); code != http.StatusOK {
		t.Fatalf("%d %v", code, saved)
	}
	if s.tokenCapEvents() != 1 || s.tokenRows() != tokens-1 {
		t.Fatalf("%d events, %d tokens of %d", s.tokenCapEvents(), s.tokenRows(), tokens)
	}
	if api, mcp := s.tokenUse(old); api != http.StatusUnauthorized || mcp != http.StatusUnauthorized {
		t.Fatalf("a token older than the cap got %d on the API and %d on MCP", api, mcp)
	}
	for name, raw := range map[string]string{"alice's young one": young, "bob's": bobs} {
		if api, mcp := s.tokenUse(raw); api != http.StatusOK || mcp != http.StatusOK {
			t.Fatalf("%s: %d on the API and %d on MCP", name, api, mcp)
		}
	}

	s.ageToken(youngMade, 95)
	if api, mcp := s.tokenUse(young); api != http.StatusUnauthorized || mcp != http.StatusUnauthorized {
		t.Fatalf("a token that grew past the cap got %d on the API and %d on MCP", api, mcp)
	}

	path := fmt.Sprintf("/api/workspaces/%d/tokens", s.one)
	count := s.tokenRows()
	for name, body := range map[string]map[string]any{
		"no expiry":    {"name": "x"},
		"a far one":    {"name": "x", "expires_at": "2099-01-01T00:00:00Z"},
		"an assistant": {"name": "x", "assistant": map[string]any{"host": "client.example", "open": "blocked"}},
	} {
		code, got := s.browser(s.alice.cookie, http.MethodPost, path, body)
		if code != http.StatusBadRequest || got["code"] != "token_expiry_over_limit" || got["params"].(map[string]any)["max_days"] != float64(90) {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	if s.tokenRows() != count {
		t.Fatal("a refused token was stored")
	}
	code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil)
	if code != http.StatusOK || got["max_days"] != float64(90) {
		t.Fatalf("the list: %d %v", code, got)
	}

	if code, body := s.patchSettings(s.alice.cookie, s.one, changes("access_token_max_days", "off")); code != http.StatusOK {
		t.Fatalf("turning it off needs no receipt: %d %v", code, body)
	}
	if code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || got["max_days"] != nil {
		t.Fatalf("the list with no cap: %d %v", code, got)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPost, path, map[string]any{"name": "forever"}); code != http.StatusCreated {
		t.Fatalf("with the cap off a token with no expiry got %d", code)
	}
}

func TestTheOneWhoIsNotTheOperatorCannotChangeTheTokenCap(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	lower := changes("access_token_max_days", "30")
	_, preview := s.previewSettings(s.alice.cookie, s.one, lower)
	body := withReceipts(lower, receiptsFrom(t, preview))
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	rows, tokens := s.settingRows(), s.tokenRows()
	for name, tt := range map[string]struct {
		do   func() (int, map[string]any)
		code int
	}{
		"an admin of a workspace they made": {func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, bobs, body) }, http.StatusForbidden},
		"a member of the setup workspace":   {func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, s.one, body) }, http.StatusForbidden},
		"an outsider of a workspace":        {func() (int, map[string]any) { return s.patchSettings(s.bob.cookie, s.two, body) }, http.StatusNotFound},
		"nobody logged in":                  {func() (int, map[string]any) { return s.patchSettings("", s.one, body) }, http.StatusUnauthorized},
		"the operator's access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodPatch, settingsPath(s.one), body)
		}, http.StatusForbidden},
	} {
		if code, got := tt.do(); code != tt.code || got["settings"] != nil {
			t.Errorf("%s: %d %v", name, code, got)
		}
	}
	if s.settingRows() != rows || s.tokenCapEvents() != 0 || s.tokenRows() != tokens {
		t.Fatal("a refused request wrote")
	}
}
