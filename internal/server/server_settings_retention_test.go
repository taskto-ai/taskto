package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/serversettings"
)

func (s *stack) transitionRows() int64 { return s.scalar(`SELECT count(*) FROM retention_transitions`) }

func receiptsFrom(t *testing.T, preview map[string]any) []any {
	t.Helper()
	list, ok := preview["receipts"].([]any)
	if !ok {
		t.Fatalf("no receipts in %v", preview)
	}
	return list
}

func withReceipts(body map[string]any, receipts any) map[string]any {
	out := map[string]any{"receipts": receipts}
	for k, v := range body {
		out[k] = v
	}
	return out
}

func TestALoweredRetentionNeedsTheReceiptOfItsPreviewThroughTheRoutes(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	lower := changes("audit_retention", "30", "app_deleted_retention", "30", "account_deletion_days", "3")
	rows, events := s.settingRows(), s.settingEvents()

	code, preview := s.previewSettings(s.alice.cookie, s.one, lower)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, preview)
	}
	receipts := receiptsFrom(t, preview)
	if len(receipts) != 3 || len(preview["removals"].([]any)) != 3 {
		t.Fatalf("%v", preview)
	}
	code, body := s.patchSettings(s.alice.cookie, s.one, lower)
	params, _ := body["params"].(map[string]any)
	if code != http.StatusConflict || body["code"] != "server_setting_confirmation_required" || params["setting"] == nil || params["count"] == nil {
		t.Fatalf("a lowering without receipts: %d %v", code, body)
	}
	if code, body = s.patchSettings(s.alice.cookie, s.one, withReceipts(lower, receipts[:2])); code != http.StatusConflict {
		t.Fatalf("a batch with one receipt missing: %d %v", code, body)
	}
	if s.settingRows() != rows || s.settingEvents() != events || s.transitionRows() != 0 {
		t.Fatal("a refused lowering wrote")
	}
	code, saved := s.patchSettings(s.alice.cookie, s.one, withReceipts(lower, receipts))
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, saved)
	}
	for name, want := range map[string]string{"audit_retention": "30", "app_deleted_retention": "30", "account_deletion_days": "3"} {
		if got := settingNamed(t, saved, name); got["value"] != want || got["editable"] != true || got["pending_restart"] != false {
			t.Errorf("%s: %v", name, got)
		}
	}
	if s.transitionRows() != 2 || s.settingEvents() != events+3 {
		t.Fatalf("%d transitions, %d events", s.transitionRows(), s.settingEvents()-events)
	}
	if code, body = s.patchSettings(s.alice.cookie, s.one, changes("audit_retention", "400", "app_deleted_retention", "off", "account_deletion_days", "30")); code != http.StatusOK {
		t.Fatalf("raising needs no receipt: %d %v", code, body)
	}
}

func TestTheOneWhoIsNotTheOperatorCannotSaveARetentionOrItsReceipt(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	lower := changes("audit_retention", "30")
	_, preview := s.previewSettings(s.alice.cookie, s.one, lower)
	body := withReceipts(lower, receiptsFrom(t, preview))
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	rows, events := s.settingRows(), s.settingEvents()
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
	if s.settingRows() != rows || s.settingEvents() != events || s.transitionRows() != 0 {
		t.Fatal("a refused request wrote")
	}
}

func TestAReceiptThatIsNotInTheShapeTheServerIssuedIsABadBody(t *testing.T) {
	s, _ := productionSettingsStack(t, nil)
	lower := changes("audit_retention", "30")
	_, preview := s.previewSettings(s.alice.cookie, s.one, lower)
	good := receiptsFrom(t, preview)[0].(map[string]any)
	with := func(mutate func(map[string]any)) map[string]any {
		m := map[string]any{}
		for k, v := range good {
			m[k] = v
		}
		mutate(m)
		return m
	}
	for name, receipts := range map[string]any{
		"null":                  nil,
		"an object":             good,
		"a duplicate":           []any{good, good},
		"a negative count":      []any{with(func(m map[string]any) { m["count"] = -1 })},
		"a null count":          []any{with(func(m map[string]any) { m["count"] = nil })},
		"a null receipt":        []any{with(func(m map[string]any) { m["receipt"] = nil })},
		"a null setting":        []any{with(func(m map[string]any) { m["setting"] = nil })},
		"a count that is text":  []any{with(func(m map[string]any) { m["count"] = "0" })},
		"a fractional count":    []any{with(func(m map[string]any) { m["count"] = 0.5 })},
		"an extra member":       []any{with(func(m map[string]any) { m["unit"] = "audit_events" })},
		"a missing member":      []any{map[string]any{"setting": "audit_retention", "count": 0}},
		"a receipt of no shape": []any{"x"},
	} {
		raw, _ := json.Marshal(withReceipts(lower, receipts))
		if rec := s.rawPatchSettings(s.alice.cookie, s.one, raw); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	for _, value := range []string{`[]`, `null`, `[{"setting":"audit_retention","count":0,"receipt":"x"}]`} {
		raw := fmt.Sprintf(`{"changes":[{"name":"audit_retention","value":"30"}],"receipts":%s}`, value)
		if rec := s.rawPostSettings(s.alice.cookie, s.one, []byte(raw)); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" {
			t.Errorf("a preview with receipts %s: %d %s", value, rec.Code, rec.Body)
		}
	}
	if s.settingRows() != 0 || s.transitionRows() != 0 {
		t.Fatal("a bad body wrote")
	}
}

func TestASavedGraceIsTheOneTheNextDeletionStatusReports(t *testing.T) {
	s, _ := settingsStackBound(t, nil, func([]serversettings.Descriptor) {}, true)
	lower := changes("account_deletion_days", "3")
	_, preview := s.previewSettings(s.alice.cookie, s.one, lower)
	if code, body := s.patchSettings(s.alice.cookie, s.one, withReceipts(lower, receiptsFrom(t, preview))); code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodGet, "/api/me/deletion", nil); code != http.StatusOK || body["grace_days"] != float64(3) {
		t.Fatalf("%d %v", code, body)
	}
}

func TestARunningServerDatesADeletionByTheGraceSavedInTheSameDatabaseNotByAValuePublishedLater(t *testing.T) {
	s, _ := settingsStackBound(t, nil, func([]serversettings.Descriptor) {}, true)
	if _, err := s.db.Exec(`INSERT INTO server_settings (name, value, updated_at) VALUES ('account_deletion_days', '30', 'x')`); err != nil {
		t.Fatal(err)
	}
	code, body := s.browser(s.bob.cookie, http.MethodPost, "/api/me/deletion", map[string]any{"password": fakePassword})
	if code != http.StatusAccepted {
		t.Fatalf("%d %v", code, body)
	}
	var days int
	if err := s.db.QueryRow(`SELECT CAST(round(julianday(purge_at) - julianday(requested_at)) AS INTEGER) FROM account_deletions`).Scan(&days); err != nil || days != 30 {
		t.Fatalf("the deletion waits %d days, %v: want the 30 saved before it was asked for", days, err)
	}
}
