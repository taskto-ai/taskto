package server

import (
	"fmt"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/serverkey"
)

func holdsStack(t *testing.T) *stack {
	t.Helper()
	return newStackWith(t, func(o *Options) {
		key, err := serverkey.Load(o.BackupDataDir)
		if err != nil {
			t.Fatal(err)
		}
		o.Auth.Key = key
	})
}

func (s *stack) holdsPath(ws int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/legal-holds%s", ws, tail)
}

func (s *stack) holdRows() int64 { return s.scalar(`SELECT count(*) FROM legal_holds`) }

func (s *stack) holdAudits() int64 {
	return s.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'legal_hold_%'`)
}

func (s *stack) spaceHold(extra map[string]any) map[string]any {
	body := map[string]any{"kind": "space", "space_id": s.team, "space_generation": s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team), "password": fakePassword}
	for k, v := range extra {
		body[k] = v
	}
	return body
}

func TestOnlyAnAdminSessionReadsPlacesOrReleasesAHold(t *testing.T) {
	s := holdsStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	placed := s.spaceHold(nil)
	type call struct {
		method, tail string
		body         any
	}
	calls := []call{
		{http.MethodGet, "", nil},
		{http.MethodPost, "", placed},
		{http.MethodPost, "/1/release", map[string]any{"password": fakePassword}},
		{http.MethodPost, "/1/release-preview", map[string]any{}},
	}
	for _, c := range calls {
		s.refused(s.bob.cookie, c.method, s.holdsPath(s.one, c.tail), c.body, http.StatusForbidden, "admin_only")
		s.refused("", c.method, s.holdsPath(s.one, c.tail), c.body, http.StatusUnauthorized, "not_logged_in")
		s.refused(s.bob.cookie, c.method, s.holdsPath(s.two, c.tail), c.body, http.StatusNotFound, "workspace_not_found")
		if code, reply := s.api(token, c.method, s.holdsPath(s.one, c.tail), c.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
			t.Fatalf("a token reached %s %s: %d %v", c.method, c.tail, code, reply)
		}
	}
	if s.holdRows() != 0 || s.holdAudits() != 0 {
		t.Fatalf("a refused request left %d holds and %d audit rows", s.holdRows(), s.holdAudits())
	}
}

func TestPlacingOrReleasingAHoldNeedsTheAdminsPasswordAgain(t *testing.T) {
	s := holdsStack(t)
	for name, body := range map[string]map[string]any{
		"no password":  s.spaceHold(map[string]any{"password": nil}),
		"a wrong one":  s.spaceHold(map[string]any{"password": "fake-wrong-password"}),
		"an empty one": s.spaceHold(map[string]any{"password": ""}),
	} {
		code, reply := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), body)
		if code < 400 || (reply["code"] != "current_password_required" && reply["code"] != "wrong_password") {
			t.Errorf("%s: %d %v", name, code, reply)
		}
	}
	if s.holdRows() != 0 || s.holdAudits() != 0 {
		t.Fatalf("a request without the password left %d holds and %d audit rows", s.holdRows(), s.holdAudits())
	}
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(nil))
	if code != http.StatusCreated {
		t.Fatalf("place = %d %v", code, held)
	}
	path := s.holdsPath(s.one, fmt.Sprintf("/%d/release", id(held["id"])))
	for _, body := range []map[string]any{{}, {"password": "fake-wrong-password"}} {
		if code, reply := s.browser(s.alice.cookie, http.MethodPost, path, body); code < 400 {
			t.Errorf("release without the password = %d %v", code, reply)
		}
	}
	if s.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 || s.holdAudits() != 1 {
		t.Fatal("a release without the password changed something")
	}
}

func TestAnAdminPlacesListsAndReleasesAHoldAndTheLabelStaysInTheRow(t *testing.T) {
	s := holdsStack(t)
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(map[string]any{"label": "Case 12"}))
	if code != http.StatusCreated || held["kind"] != "space" || held["label"] != "Case 12" || id(held["space_id"]) != s.team {
		t.Fatalf("place = %d %v", code, held)
	}
	if by, _ := held["placed_by"].(map[string]any); id(by["id"]) != s.alice.id || by["name"] != "Alice" || held["released_at"] != nil {
		t.Fatalf("placed = %v", held)
	}
	rec := s.request(http.MethodGet, s.holdsPath(s.one, ""), nil, sameOrigin(s.alice.cookie))
	list := decode(rec)
	if rec.Code != http.StatusOK || rec.Header().Get("Cache-Control") != "no-store" || len(list["holds"].([]any)) != 1 {
		t.Fatalf("list = %d %v", rec.Code, list)
	}
	_, otherList := s.browser(s.alice.cookie, http.MethodGet, s.holdsPath(s.two, ""), nil)
	if len(otherList["holds"].([]any)) != 0 {
		t.Fatalf("workspace two lists workspace one's hold: %v", otherList)
	}

	path := s.holdsPath(s.one, fmt.Sprintf("/%d/release", id(held["id"])))
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.two, fmt.Sprintf("/%d/release", id(held["id"]))), map[string]any{"password": fakePassword}, http.StatusNotFound, "legal_hold_not_found")
	if s.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 {
		t.Fatal("a release through workspace two released workspace one's hold")
	}
	code, released := s.browser(s.alice.cookie, http.MethodPost, path, map[string]any{"password": fakePassword})
	if code != http.StatusOK || released["released_at"] == nil || released["label"] != "Case 12" {
		t.Fatalf("release = %d %v", code, released)
	}
	s.refused(s.alice.cookie, http.MethodPost, path, map[string]any{"password": fakePassword}, http.StatusConflict, "legal_hold_released")
	_, ledger := s.browser(s.alice.cookie, http.MethodGet, s.holdsPath(s.one, ""), nil)
	_, inForce := s.browser(s.alice.cookie, http.MethodGet, s.holdsPath(s.one, "?state=in_force"), nil)
	if len(ledger["holds"].([]any)) != 1 || len(inForce["holds"].([]any)) != 0 {
		t.Fatalf("ledger %v, in force %v", ledger, inForce)
	}

	if s.holdAudits() != 2 {
		t.Fatalf("%d audit rows, want a placement and a release", s.holdAudits())
	}
	var all string
	if err := s.db.QueryRow(`SELECT group_concat(details || action || target_type, '|') FROM audit_events WHERE action LIKE 'legal_hold_%'`).Scan(&all); err != nil {
		t.Fatal(err)
	}
	if strings.Contains(all, "Case") || strings.Contains(all, "Team") {
		t.Fatalf("an audit row holds the label or a name: %s", all)
	}
}

func TestADisabledAdminCannotReadPlaceOrReleaseAHold(t *testing.T) {
	s := holdsStack(t)
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(nil))
	if code != http.StatusCreated {
		t.Fatalf("place = %d %v", code, held)
	}
	s.exec(`UPDATE users SET disabled_at = '2026-01-01T00:00:00.000Z' WHERE id = ?`, s.alice.id)
	release := s.holdsPath(s.one, fmt.Sprintf("/%d/release", id(held["id"])))
	for _, c := range []struct {
		method, path string
		body         any
	}{
		{http.MethodGet, s.holdsPath(s.one, ""), nil},
		{http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(nil)},
		{http.MethodPost, release, map[string]any{"password": fakePassword}},
	} {
		if code, reply := s.browser(s.alice.cookie, c.method, c.path, c.body); code < 400 {
			t.Errorf("a disabled admin reached %s %s: %d %v", c.method, c.path, code, reply)
		}
	}
	if s.holdRows() != 1 || s.holdAudits() != 1 || s.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 {
		t.Fatal("a disabled admin changed something")
	}
}

func TestAnUnknownStateOfTheListIsRefused(t *testing.T) {
	s := holdsStack(t)
	s.refused(s.alice.cookie, http.MethodGet, s.holdsPath(s.one, "?state=bogus"), nil, http.StatusBadRequest, "bad_request")
}

func TestAHoldRefusesASpaceThatIsNotThisWorkspacesSharedSpaceAtThisGeneration(t *testing.T) {
	s := holdsStack(t)
	foreign := s.scalar(`INSERT INTO spaces (workspace_id, kind, name) VALUES (?, 'shared', 'Elsewhere') RETURNING id`, s.two)
	generation := s.scalar(`SELECT generation FROM spaces WHERE id = ?`, s.team)
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(map[string]any{"space_id": foreign}), http.StatusNotFound, "legal_hold_space_not_found")
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(map[string]any{"space_id": s.bob.private}), http.StatusNotFound, "legal_hold_space_not_found")
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(map[string]any{"space_generation": generation + 1}), http.StatusConflict, "legal_hold_space_changed")
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(map[string]any{"kind": "document"}), http.StatusBadRequest, "legal_hold_kind")
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(map[string]any{"label": strings.Repeat("x", 81)}), http.StatusBadRequest, "legal_hold_label")
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), map[string]any{"kind": "audit_range", "from": "yesterday", "password": fakePassword}, http.StatusBadRequest, "legal_hold_range")
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(map[string]any{"nope": 1}), http.StatusBadRequest, "invalid_json")
	if s.holdRows() != 0 || s.holdAudits() != 0 {
		t.Fatalf("refused requests left %d holds and %d audit rows", s.holdRows(), s.holdAudits())
	}
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), map[string]any{"kind": "audit_range", "from": "2026-01-01T00:00:00.000Z", "password": fakePassword})
	if code != http.StatusCreated || held["from"] != "2026-01-01T00:00:00.000Z" || held["to"] != nil || held["space_id"] != nil {
		t.Fatalf("audit range = %d %v", code, held)
	}
}

func TestAPlacedHoldRefusesRemovingHistoryAndAReleaseAllowsItAgain(t *testing.T) {
	s := holdsStack(t)
	docs := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.team)
	code, first := s.browser(s.alice.cookie, http.MethodPut, docs+"/docs/notes.md", map[string]any{"content": "private"})
	if code != http.StatusCreated {
		t.Fatalf("first write = %d %v", code, first)
	}
	version := first["doc"].(map[string]any)["version"].(string)
	code, second := s.browser(s.alice.cookie, http.MethodPut, docs+"/docs/notes.md", map[string]any{"content": "public", "base_version": version})
	if code != http.StatusOK {
		t.Fatalf("second write = %d %v", code, second)
	}
	current := second["doc"].(map[string]any)["version"].(string)

	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""), s.spaceHold(nil))
	if code != http.StatusCreated {
		t.Fatalf("place = %d %v", code, held)
	}
	removal := map[string]any{"base_version": current}
	s.refused(s.alice.cookie, http.MethodDelete, docs+"/history/notes.md", removal, http.StatusConflict, "legal_hold_in_force")
	if s.holdAudits() != 1 {
		t.Fatalf("a refused removal recorded an event: %d legal hold rows", s.holdAudits())
	}
	_, history := s.browser(s.alice.cookie, http.MethodGet, docs+"/history/notes.md", nil)
	for _, c := range history["commits"].([]any) {
		if c.(map[string]any)["versioned"] == false {
			t.Fatalf("a version left history: %v", history)
		}
	}

	path := s.holdsPath(s.one, fmt.Sprintf("/%d/release", id(held["id"])))
	if code, released := s.browser(s.alice.cookie, http.MethodPost, path, map[string]any{"password": fakePassword}); code != http.StatusOK {
		t.Fatalf("release = %d %v", code, released)
	}
	if code, reply := s.browser(s.alice.cookie, http.MethodDelete, docs+"/history/notes.md", removal); code != http.StatusOK {
		t.Fatalf("removal after the release = %d %v", code, reply)
	}
}

func TestReleasingAHoldThatWouldLetEventsGoNeedsTheReceiptOfItsPreview(t *testing.T) {
	s := holdsStack(t)
	for i := 0; i < 3; i++ {
		s.exec(`INSERT INTO audit_events (at, workspace_id, action) VALUES ('2020-06-01T00:00:00.000Z', ?, 'logout')`, s.one)
	}
	code, held := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, ""),
		map[string]any{"kind": "audit_range", "from": "2020-01-01T00:00:00.000Z", "to": "2021-01-01T00:00:00.000Z", "label": "Case 12", "password": fakePassword})
	if code != http.StatusCreated {
		t.Fatalf("place = %d %v", code, held)
	}
	hold := fmt.Sprintf("/%d", id(held["id"]))
	release := s.holdsPath(s.one, hold+"/release")

	code, reply := s.browser(s.alice.cookie, http.MethodPost, release, map[string]any{"password": fakePassword})
	params, _ := reply["params"].(map[string]any)
	if code != http.StatusConflict || reply["code"] != "legal_hold_release_confirmation_required" || id(params["audit_events"]) != 3 {
		t.Fatalf("release without a receipt = %d %v", code, reply)
	}
	if s.scalar(`SELECT count(*) FROM legal_holds WHERE released_at IS NOT NULL`) != 0 || s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'legal_hold_released'`) != 0 {
		t.Fatal("a refused release changed something")
	}

	code, preview := s.browser(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, hold+"/release-preview"), map[string]any{})
	receipt, _ := preview["receipt"].(map[string]any)
	counts, _ := receipt["counts"].(map[string]any)
	if code != http.StatusOK || id(preview["hold_id"]) != id(held["id"]) || id(counts["audit_events"]) != 3 || receipt["receipt"] == "" {
		t.Fatalf("preview = %d %v", code, preview)
	}
	if strings.Contains(fmt.Sprint(preview), "Case") {
		t.Fatalf("the preview names the label: %v", preview)
	}
	s.refused(s.bob.cookie, http.MethodPost, release, map[string]any{"password": fakePassword, "receipt": receipt, "shown": receipt["counts"]}, http.StatusForbidden, "admin_only")

	code, released := s.browser(s.alice.cookie, http.MethodPost, release, map[string]any{"password": fakePassword, "receipt": receipt, "shown": receipt["counts"]})
	if code != http.StatusOK || released["released_at"] == nil {
		t.Fatalf("release with the receipt = %d %v", code, released)
	}
	var details string
	if err := s.db.QueryRow(`SELECT details FROM audit_events WHERE action = 'legal_hold_released'`).Scan(&details); err != nil ||
		details != `{"audit_events":3,"deleted_records":0,"history_rows":0,"kind":"audit_range","publication_copies":0}` {
		t.Fatalf("details = %s, %v", details, err)
	}
	s.refused(s.alice.cookie, http.MethodPost, release, map[string]any{"password": fakePassword, "receipt": receipt, "shown": receipt["counts"]}, http.StatusConflict, "legal_hold_released")
	s.refused(s.alice.cookie, http.MethodPost, s.holdsPath(s.one, hold+"/release-preview"), map[string]any{}, http.StatusConflict, "legal_hold_released")
}
