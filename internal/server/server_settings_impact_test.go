package server

import (
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/serversettings"
)

type sizedFiles struct {
	by  map[int64][2]int64
	err error
}

func (f sizedFiles) Usage(sp access.Space) (int64, int64, error) {
	if f.err != nil {
		return 0, 0, f.err
	}
	m := f.by[sp.ID]
	return m[0], m[1], nil
}

func impactPath(ws int64) string { return settingsPath(ws) + "/impact" }

func (s *stack) previewSettings(cookie string, ws int64, body any) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPost, impactPath(ws), body)
}

func privateSpaceOf(s *stack, owner int64) []int64 {
	s.t.Helper()
	rs, err := s.db.Query(`SELECT id FROM spaces WHERE kind = 'private' AND owner_id = ? ORDER BY id`, owner)
	if err != nil {
		s.t.Fatal(err)
	}
	defer func() { _ = rs.Close() }()
	var ids []int64
	for rs.Next() {
		var id int64
		if err := rs.Scan(&id); err != nil {
			s.t.Fatal(err)
		}
		ids = append(ids, id)
	}
	return ids
}

func overOf(t *testing.T, body map[string]any, setting string) map[string]any {
	t.Helper()
	for _, item := range body["over"].([]any) {
		if m := item.(map[string]any); m["setting"] == setting {
			return m
		}
	}
	t.Fatalf("%s isn't counted in %v", setting, body)
	return nil
}

func TestOnlyTheOperatorPreviewsAChangeToTheServerSettings(t *testing.T) {
	s, _ := settingsStackFrom(t, nil, func([]serversettings.Descriptor) {})
	valid := changes("storage_quota_user", "1GiB")
	bobs := s.createWorkspace(s.bob.cookie, "Bob's")
	token, _ := s.newToken(s.alice.cookie, s.one, "monitor")
	for name, tt := range map[string]struct {
		do   func() (int, map[string]any)
		code int
		err  string
	}{
		"an admin of a workspace they made": {func() (int, map[string]any) { return s.previewSettings(s.bob.cookie, bobs, valid) }, http.StatusForbidden, "operator_only"},
		"a member of the setup workspace":   {func() (int, map[string]any) { return s.previewSettings(s.bob.cookie, s.one, valid) }, http.StatusForbidden, "admin_only"},
		"an outsider of a workspace":        {func() (int, map[string]any) { return s.previewSettings(s.bob.cookie, s.two, valid) }, http.StatusNotFound, ""},
		"nobody logged in":                  {func() (int, map[string]any) { return s.previewSettings("", s.one, valid) }, http.StatusUnauthorized, ""},
		"the operator's access token": {func() (int, map[string]any) {
			return s.api(token, http.MethodPost, impactPath(s.one), valid)
		}, http.StatusForbidden, "token_refused"},
	} {
		code, body := tt.do()
		if code != tt.code || (tt.err != "" && body["code"] != tt.err) || body["over"] != nil || body["settings"] != nil {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}
	raw, _ := json.Marshal(valid)
	post := func(with ...func(*http.Request)) int {
		return s.request(http.MethodPost, impactPath(s.one), json.RawMessage(raw), with...).Code
	}
	if code := post(sameOrigin(s.alice.cookie), func(r *http.Request) { r.Header.Set("Sec-Fetch-Site", "cross-site") }); code != http.StatusForbidden {
		t.Errorf("a cross-site preview: %d", code)
	}
	if code := post(sameOrigin(s.alice.cookie), func(r *http.Request) { r.Header.Set("Content-Type", "text/plain") }); code != http.StatusUnsupportedMediaType {
		t.Errorf("a preview that isn't JSON: %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, impactPath(s.one), nil); code == http.StatusOK {
		t.Errorf("a GET previewed")
	}
	if code, body := s.previewSettings(s.alice.cookie, s.two, valid); code != http.StatusOK {
		t.Errorf("the operator through another workspace's path: %d %v", code, body)
	}
}

func TestAPreviewCountsTheSpacesAndUsersOverTheNewValueAndWritesNothing(t *testing.T) {
	files := sizedFiles{by: map[int64][2]int64{}}
	s, _ := settingsStackMeasured(t, nil, func([]serversettings.Descriptor) {}, false, files)
	size := map[int64][2]int64{s.alice.id: {200 << 20, 400 << 20}, s.bob.id: {100 << 20, 0}}
	for owner, usage := range size {
		for _, id := range privateSpaceOf(s, owner) {
			files.by[id] = usage
		}
	}
	private := int(s.scalar(`SELECT count(*) FROM spaces WHERE kind = 'private'`))
	rows, events := s.settingRows(), s.settingEvents()
	code, body := s.previewSettings(s.alice.cookie, s.one, changes("storage_quota_user", "300MiB", "kb_max_repo_size", "150MiB", "kb_max_unversioned_size", "300MiB"))
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, body)
	}
	alice := len(privateSpaceOf(s, s.alice.id))
	if got := overOf(t, body, "storage_quota_user"); got["unit"] != "private_spaces" || int(got["count"].(float64)) != alice || int(got["of"].(float64)) != private {
		t.Errorf("per-user quota: %v, want %d over", got, alice)
	}
	if got := overOf(t, body, "kb_max_repo_size"); got["unit"] != "spaces" || int(got["count"].(float64)) != alice {
		t.Errorf("repository cap: %v, want %d over", got, alice)
	}
	if got := overOf(t, body, "kb_max_unversioned_size"); int(got["count"].(float64)) != alice {
		t.Errorf("unversioned cap: %v, want %d over", got, alice)
	}
	if s.settingRows() != rows || s.settingEvents() != events {
		t.Fatalf("a preview wrote %d rows and %d events", s.settingRows()-rows, s.settingEvents()-events)
	}
}

func TestAPreviewAndTheSaveOfTheSameBodyAgreeThroughTheRoutes(t *testing.T) {
	s, _ := settingsStackFrom(t, nil, func([]serversettings.Descriptor) {})
	body := changes("kb_max_repo_size", nil, "storage_quota_user", "2GiB", "workspace_creation", "admins")
	code, preview := s.previewSettings(s.alice.cookie, s.one, body)
	if code != http.StatusOK {
		t.Fatalf("%d %v", code, preview)
	}
	if code, saved := s.patchSettings(s.alice.cookie, s.one, body); code != http.StatusOK {
		t.Fatalf("%d %v", code, saved)
	} else {
		for _, item := range preview["settings"].([]any) {
			r := item.(map[string]any)
			if got := settingNamed(t, saved, r["name"].(string))["value"]; got != r["value"] {
				t.Errorf("%v: the preview said %v, the save made %v", r["name"], r["value"], got)
			}
		}
	}
	for name, bad := range map[string]any{
		"a value a start would refuse": changes("workspace_creation", "sometimes"),
		"a setting twice":              changes("workspace_creation", "off", "workspace_creation", "anyone"),
		"a setting no one knows":       changes("nope", "x"),
		"a bootstrap setting":          changes("addr", ":9"),
	} {
		pc, pb := s.previewSettings(s.alice.cookie, s.one, bad)
		sc, sb := s.patchSettings(s.alice.cookie, s.one, bad)
		if pc != sc || pb["code"] != sb["code"] || fmt.Sprint(pb["params"]) != fmt.Sprint(sb["params"]) {
			t.Errorf("%s: the preview said %d %v, the save %d %v", name, pc, pb, sc, sb)
		}
	}
	for name, raw := range map[string]string{
		"a password": `{"changes":[{"name":"storage_quota_user","value":"1GiB"}],"password":"x"}`,
		"a code":     `{"changes":[{"name":"storage_quota_user","value":"1GiB"}],"code":"1"}`,
		"a confirm":  `{"changes":[{"name":"storage_quota_user","value":"1GiB"}],"confirm":"x"}`,
		"an address": `{"changes":[{"name":"storage_quota_user","value":"1GiB"}],"confirm_address":"x"}`,
		"no body":    ``, "not JSON": `nope`, "no changes": `{"changes":[]}`, "a member that isn't known": `{"changes":[{"name":"push_contact","value":null}],"x":1}`} {
		if rec := s.rawPostSettings(s.alice.cookie, s.one, []byte(raw)); rec.Code != http.StatusBadRequest || decode(rec)["code"] != "invalid_json" {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestAPreviewIsNoStoreAndItsListsAreNeverNull(t *testing.T) {
	s, _ := settingsStackFrom(t, nil, func([]serversettings.Descriptor) {})
	rec := s.request(http.MethodPost, impactPath(s.one), changes("storage_quota_user", "1GiB"), sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" {
		t.Fatalf("%d %v", rec.Code, rec.Header())
	}
	var reply serversettings.Impact
	if err := json.Unmarshal(rec.Body.Bytes(), &reply); err != nil || reply.Settings == nil || reply.Over == nil || reply.Receipts == nil {
		t.Fatalf("a list that is null: %v %s", err, rec.Body)
	}
}

func TestAPreviewThatCannotMeasureAsksToTryAgainAndNamesNothing(t *testing.T) {
	canary := "canary-" + "dir-name-1"
	s, _ := settingsStackMeasured(t, nil, func([]serversettings.Descriptor) {}, false, sizedFiles{err: errors.New(canary)})
	rec := s.request(http.MethodPost, impactPath(s.one), changes("storage_quota_user", "1GiB"), sameOrigin(s.alice.cookie))
	if rec.Code != http.StatusServiceUnavailable || decode(rec)["code"] != "quota_unavailable" || strings.Contains(rec.Body.String(), canary) {
		t.Fatalf("%d %s", rec.Code, rec.Body)
	}
	if code, body := s.previewSettings(s.alice.cookie, s.one, changes("workspace_creation", "off")); code != http.StatusOK {
		t.Fatalf("a preview that counts nothing: %d %v", code, body)
	}
}
