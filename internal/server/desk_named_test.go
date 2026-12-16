package server

import (
	"encoding/json"
	"fmt"
	"io"
	"net/http"
	"strings"
	"testing"
)

func desksPath(workspace int64) string {
	return fmt.Sprintf("/api/workspaces/%d/desks", workspace)
}

func (s *stack) createDesk(cookie string, workspace int64, name string, layout map[string]any) (int, map[string]any) {
	s.t.Helper()
	body := map[string]any{"name": name}
	if layout != nil {
		body["layout"] = layout
	}
	return s.browser(cookie, http.MethodPost, desksPath(workspace), body)
}

func (s *stack) namedDesk(cookie string, workspace int64, name string, layout map[string]any) (string, float64) {
	s.t.Helper()
	code, made := s.createDesk(cookie, workspace, name, layout)
	if code != http.StatusCreated {
		s.t.Fatalf("create %q = %d %v", name, code, made)
	}
	return fmt.Sprint(int64(made["id"].(float64))), made["version"].(float64)
}

func TestNamedDesksAreCreatedRenamedOrderedAndDeleted(t *testing.T) {
	s := newStack(t)
	home := deskLayoutFor(s.one, "boards")
	code, made := s.createDesk(s.alice.cookie, s.one, " Acme ", home)
	if code != http.StatusCreated || made["name"] != "Acme" || made["version"] != float64(1) || deskRoute(made["layout"].(map[string]any)) != deskRoute(home) {
		t.Fatalf("create = %d %v", code, made)
	}
	if code, empty := s.createDesk(s.alice.cookie, s.one, "Launch", nil); code != http.StatusCreated || empty["layout"].(map[string]any)["root"] != nil {
		t.Fatalf("create empty = %d %v", code, empty)
	}
	acme := fmt.Sprint(int64(made["id"].(float64)))
	code, got := s.browser(s.alice.cookie, http.MethodGet, deskPath(s.one, acme, ""), nil)
	if code != http.StatusOK || got["name"] != "Acme" {
		t.Fatalf("read = %d %v", code, got)
	}
	code, renamed := s.browser(s.alice.cookie, http.MethodPatch, deskPath(s.one, acme, ""), map[string]any{"version": 1, "name": "Acme Inc"})
	if code != http.StatusOK || renamed["name"] != "Acme Inc" || renamed["version"] != float64(1) {
		t.Fatalf("rename = %d %v", code, renamed)
	}
	if code, saved := s.saveDesk(s.alice.cookie, s.one, acme, 1, deskLayoutFor(s.one, "apps")); code != http.StatusOK || saved["name"] != "Acme Inc" || saved["version"] != float64(2) {
		t.Fatalf("a layout save after a rename = %d %v", code, saved)
	}
	code, stale := s.browser(s.alice.cookie, http.MethodPatch, deskPath(s.one, acme, ""), map[string]any{"version": 1, "name": "Late"})
	if code != http.StatusConflict || stale["code"] != "desk_changed" || stale["current"].(map[string]any)["name"] != "Acme Inc" {
		t.Fatalf("stale rename = %d %v", code, stale)
	}
	code, list := s.browser(s.alice.cookie, http.MethodGet, desksPath(s.one), nil)
	items := list["desks"].([]any)
	if code != http.StatusOK || len(items) != 3 || items[0].(map[string]any)["id"] != float64(0) || items[1].(map[string]any)["name"] != "Acme Inc" || items[2].(map[string]any)["name"] != "Launch" {
		t.Fatalf("list = %d %v", code, list)
	}
	launch := int64(items[2].(map[string]any)["id"].(float64))
	code, ordered := s.browser(s.alice.cookie, http.MethodPut, desksPath(s.one)+"/order", map[string]any{"ids": []int64{launch, int64(made["id"].(float64))}})
	items = ordered["desks"].([]any)
	if code != http.StatusOK || len(items) != 3 || items[1].(map[string]any)["name"] != "Launch" || items[2].(map[string]any)["name"] != "Acme Inc" {
		t.Fatalf("order = %d %v", code, ordered)
	}
	req := s.request(http.MethodDelete, deskPath(s.one, acme, ""), nil, sameOrigin(s.alice.cookie))
	if req.Code != http.StatusNoContent || req.Body.Len() != 0 {
		t.Fatalf("delete = %d %q", req.Code, req.Body.String())
	}
	if code, body := s.browser(s.alice.cookie, http.MethodGet, deskPath(s.one, acme, ""), nil); code != http.StatusNotFound {
		t.Fatalf("read after delete = %d %v", code, body)
	}
}

func TestNamedDeskErrorsHaveTheirCodes(t *testing.T) {
	s := newStack(t)
	if code, body := s.createDesk(s.alice.cookie, s.one, "Acme", nil); code != http.StatusCreated {
		t.Fatalf("create = %d %v", code, body)
	}
	cases := []struct {
		label  string
		name   string
		layout map[string]any
		status int
		code   string
	}{
		{"taken", "acme", nil, http.StatusConflict, "desk_name_taken"},
		{"blank", "  ", nil, http.StatusBadRequest, "desk_name_invalid"},
		{"long", strings.Repeat("x", 61), nil, http.StatusBadRequest, "desk_name_invalid"},
		{"foreign layout", "Other", deskLayoutFor(s.two, "home"), http.StatusBadRequest, "desk_invalid"},
	}
	for _, c := range cases {
		code, body := s.createDesk(s.alice.cookie, s.one, c.name, c.layout)
		if code != c.status || body["code"] != c.code {
			t.Fatalf("%s = %d %v", c.label, code, body)
		}
	}
	if code, body := s.createDesk(s.alice.cookie, s.one, "Other", nil); code != http.StatusCreated {
		t.Fatalf("a refused request blocked the next one: %d %v", code, body)
	}
	for _, body := range []string{`{"name":"x","extra":1}`, `{"name":"x"} {}`, `[`, `{"name":1}`} {
		if code, got := s.deskBody(s.alice.cookie, http.MethodPost, desksPath(s.one), []byte(body)); code != http.StatusBadRequest || got["code"] != "invalid_json" {
			t.Fatalf("body %s = %d %v", body, code, got)
		}
	}
	if code, body := s.deskBody(s.alice.cookie, http.MethodPost, desksPath(s.one), []byte(`{"name":"`+strings.Repeat("x", 80<<10)+`"}`)); code != http.StatusRequestEntityTooLarge || body["code"] != "request_too_large" {
		t.Fatalf("a large body = %d %v", code, body)
	}
	for i := 0; i < 18; i++ {
		s.namedDesk(s.alice.cookie, s.one, fmt.Sprintf("Fill %d", i), nil)
	}
	if code, body := s.createDesk(s.alice.cookie, s.one, "Over", nil); code != http.StatusConflict || body["code"] != "desk_limit" || body["params"].(map[string]any)["max"] != float64(20) {
		t.Fatalf("21st desk = %d %v", code, body)
	}
	if code, body := s.createDesk(s.bob.cookie, s.one, "Acme", nil); code != http.StatusCreated {
		t.Fatalf("bob's own desk named like alice's = %d %v", code, body)
	}
}

func TestTheMainDeskRoutesRefuseARenameAndADelete(t *testing.T) {
	s := newStack(t)
	code, saved := s.saveDesk(s.alice.cookie, s.one, "main", 0, deskLayoutFor(s.one, "home"))
	if code != http.StatusOK {
		t.Fatalf("save = %d %v", code, saved)
	}
	id := fmt.Sprint(int64(saved["id"].(float64)))
	for _, desk := range []string{"main", id} {
		if code, body := s.browser(s.alice.cookie, http.MethodPatch, deskPath(s.one, desk, ""), map[string]any{"version": 1, "name": "Mine"}); code != http.StatusBadRequest || body["code"] != "desk_main" {
			t.Fatalf("rename %s = %d %v", desk, code, body)
		}
		if code, body := s.browser(s.alice.cookie, http.MethodDelete, deskPath(s.one, desk, ""), nil); code != http.StatusBadRequest || body["code"] != "desk_main" {
			t.Fatalf("delete %s = %d %v", desk, code, body)
		}
	}
	if s.scalar(`SELECT count(*) FROM desks WHERE id = ? AND name = '' AND version = 1`, saved["id"]) != 1 {
		t.Fatal("the main desk changed")
	}
}

func TestNobodyElseSeesOrChangesANamedDesk(t *testing.T) {
	s := newStack(t)
	acme, _ := s.namedDesk(s.alice.cookie, s.one, "Acme", deskLayoutFor(s.one, "boards"))
	mine, _ := s.namedDesk(s.bob.cookie, s.one, "Bobs", nil)
	before := func() string {
		return fmt.Sprint(s.scalar(`SELECT version FROM desks WHERE id = ?`, acme)) + "/" + fmt.Sprint(s.scalar(`SELECT count(*) FROM desks WHERE id = ? AND name = 'Acme' AND position = 0`, acme))
	}
	was := before()
	if code, list := s.browser(s.bob.cookie, http.MethodGet, desksPath(s.one), nil); code != http.StatusOK || len(list["desks"].([]any)) != 2 || list["desks"].([]any)[1].(map[string]any)["name"] != "Bobs" {
		t.Fatalf("bob's list = %d %v", code, list)
	}
	refused := func(label string, code int, body map[string]any) {
		t.Helper()
		if code != http.StatusNotFound || body["code"] != "not_found" {
			t.Fatalf("%s = %d %v", label, code, body)
		}
		if before() != was || s.scalar(`SELECT count(*) FROM desks WHERE id = ?`, acme) != 1 {
			t.Fatalf("%s changed alice's desk", label)
		}
	}
	code, body := s.browser(s.bob.cookie, http.MethodGet, deskPath(s.one, acme, ""), nil)
	refused("read", code, body)
	code, body = s.saveDesk(s.bob.cookie, s.one, acme, 1, deskLayoutFor(s.one, "apps"))
	refused("save layout", code, body)
	code, body = s.browser(s.bob.cookie, http.MethodPatch, deskPath(s.one, acme, ""), map[string]any{"version": 1, "name": "Taken"})
	refused("rename", code, body)
	code, body = s.browser(s.bob.cookie, http.MethodDelete, deskPath(s.one, acme, ""), nil)
	refused("delete", code, body)
	if code, body := s.browser(s.bob.cookie, http.MethodPut, desksPath(s.one)+"/order", map[string]any{"ids": []json.Number{json.Number(mine), json.Number(acme)}}); code != http.StatusBadRequest || body["code"] != "desk_order_invalid" {
		t.Fatalf("order with alice's id = %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPut, desksPath(s.one)+"/order", map[string]any{"ids": []json.Number{json.Number(acme)}}); code != http.StatusBadRequest || body["code"] != "desk_order_invalid" {
		t.Fatalf("order of only alice's id = %d %v", code, body)
	}
	if before() != was {
		t.Fatal("an order changed alice's desk")
	}
}

func TestADeskIDOfOneWorkspaceIsNotFoundUnderAnother(t *testing.T) {
	s := newStack(t)
	acme, _ := s.namedDesk(s.alice.cookie, s.one, "Acme", nil)
	code, body := s.browser(s.alice.cookie, http.MethodGet, deskPath(s.two, acme, ""), nil)
	if code != http.StatusNotFound {
		t.Fatalf("read = %d %v", code, body)
	}
	if code, body = s.browser(s.alice.cookie, http.MethodPatch, deskPath(s.two, acme, ""), map[string]any{"version": 1, "name": "Moved"}); code != http.StatusNotFound {
		t.Fatalf("rename = %d %v", code, body)
	}
	if code, body = s.browser(s.alice.cookie, http.MethodDelete, deskPath(s.two, acme, ""), nil); code != http.StatusNotFound {
		t.Fatalf("delete = %d %v", code, body)
	}
	if code, body = s.browser(s.alice.cookie, http.MethodPut, desksPath(s.two)+"/order", map[string]any{"ids": []json.Number{json.Number(acme)}}); code != http.StatusBadRequest || body["code"] != "desk_order_invalid" {
		t.Fatalf("order = %d %v", code, body)
	}
	if s.scalar(`SELECT count(*) FROM desks WHERE id = ? AND workspace_id = ? AND name = 'Acme' AND version = 1`, acme, s.one) != 1 {
		t.Fatal("the desk changed")
	}
	if code, list := s.browser(s.alice.cookie, http.MethodGet, desksPath(s.two), nil); code != http.StatusOK || len(list["desks"].([]any)) != 1 {
		t.Fatalf("the other workspace's list = %d %v", code, list)
	}
	if code, made := s.createDesk(s.alice.cookie, s.two, "Acme", nil); code != http.StatusCreated || fmt.Sprint(int64(made["id"].(float64))) == acme {
		t.Fatalf("the same name in another workspace = %d %v", code, made)
	}
}

func TestLeavingAWorkspaceRemovesNamedDesksToo(t *testing.T) {
	s := newStack(t)
	s.namedDesk(s.alice.cookie, s.two, "Acme", nil)
	s.namedDesk(s.alice.cookie, s.one, "Launch", nil)
	s.namedDesk(s.bob.cookie, s.one, "Bobs", nil)
	s.exec(`DELETE FROM memberships WHERE workspace_id = ? AND user_id = ?`, s.two, s.alice.id)
	if s.scalar(`SELECT count(*) FROM desks WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.two) != 0 {
		t.Fatal("named desks outlived the membership")
	}
	if s.scalar(`SELECT count(*) FROM desks WHERE (user_id = ? AND workspace_id = ?) OR (user_id = ? AND workspace_id = ?)`, s.alice.id, s.one, s.bob.id, s.one) != 2 {
		t.Fatal("another desk was removed")
	}
	if code, body := s.createDesk(s.alice.cookie, s.two, "Again", nil); code == http.StatusCreated {
		t.Fatalf("a person who left made a desk: %v", body)
	}
	if s.scalar(`SELECT count(*) FROM desks WHERE user_id = ? AND workspace_id = ?`, s.alice.id, s.two) != 0 {
		t.Fatal("a desk was made for a person who left")
	}
}

func TestNamedDeskRoutesRefuseAccessTokens(t *testing.T) {
	s := newStack(t)
	acme, _ := s.namedDesk(s.alice.cookie, s.one, "Acme", nil)
	token, _ := s.newToken(s.alice.cookie, s.one, "named desks")
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, desksPath(s.one), map[string]any{"name": "Token"}},
		{http.MethodPatch, deskPath(s.one, acme, ""), map[string]any{"version": 1, "name": "Token"}},
		{http.MethodDelete, deskPath(s.one, acme, ""), nil},
		{http.MethodPut, desksPath(s.one) + "/order", map[string]any{"ids": []string{acme}}},
	} {
		if code, body := s.api(token, r.method, r.path, r.body); code != http.StatusForbidden || body["code"] != "token_refused" {
			t.Fatalf("%s %s with an access token = %d %v", r.method, r.path, code, body)
		}
	}
	if s.scalar(`SELECT count(*) FROM desks WHERE user_id = ? AND name = 'Acme' AND version = 1`, s.alice.id) != 1 || s.scalar(`SELECT count(*) FROM desks`) != 1 {
		t.Fatal("an access token changed the desks")
	}
}

func TestNamedDeskWritesAreRefusedFromAnotherSite(t *testing.T) {
	s := newStack(t)
	acme, _ := s.namedDesk(s.alice.cookie, s.one, "Acme", nil)
	for _, r := range []struct {
		method, path string
		body         any
	}{
		{http.MethodPost, desksPath(s.one), map[string]any{"name": "Evil"}},
		{http.MethodPatch, deskPath(s.one, acme, ""), map[string]any{"version": 1, "name": "Evil"}},
		{http.MethodDelete, deskPath(s.one, acme, ""), nil},
		{http.MethodPut, desksPath(s.one) + "/order", map[string]any{"ids": []string{acme}}},
	} {
		rec := s.request(r.method, r.path, r.body, func(req *http.Request) {
			req.Header.Set("Sec-Fetch-Site", "cross-site")
			req.Header.Set("Cookie", "taskto_session="+s.alice.cookie)
		})
		if rec.Code != http.StatusForbidden {
			t.Fatalf("%s %s from another site = %d", r.method, r.path, rec.Code)
		}
	}
	if s.scalar(`SELECT count(*) FROM desks WHERE name = 'Acme' AND version = 1`) != 1 || s.scalar(`SELECT count(*) FROM desks`) != 1 {
		t.Fatal("a cross-site request changed the desks")
	}
}

func (s *stack) rawDeskBody(method, path, body string) (int, map[string]any) {
	s.t.Helper()
	rec := s.request(method, path, nil, sameOrigin(s.alice.cookie), func(r *http.Request) {
		r.Body = io.NopCloser(strings.NewReader(body))
		r.ContentLength = int64(len(body))
		r.Header.Set("Content-Type", "application/json")
	})
	return rec.Code, decode(rec)
}

func TestTheOrderNeedsAnIDsArrayEvenWhenThereAreNoDesks(t *testing.T) {
	s := newStack(t)
	path := desksPath(s.one) + "/order"
	for _, body := range []string{`{}`, `null`, `{"ids":null}`} {
		if code, out := s.rawDeskBody(http.MethodPut, path, body); code != http.StatusBadRequest || out["code"] != "desk_order_invalid" {
			t.Fatalf("order %s = %d %v", body, code, out)
		}
	}
	if code, out := s.rawDeskBody(http.MethodPut, path, `{"ids":[]}`); code != http.StatusOK || len(out["desks"].([]any)) != 1 {
		t.Fatalf("an empty order of no desks = %d %v", code, out)
	}
}

func TestAMalformedOrUnknownFieldBodyIs400EvenWhenItIsAlsoOverTheLimit(t *testing.T) {
	s := newStack(t)
	path := desksPath(s.one) + "/order"
	tail := strings.Repeat(" ", 4096)
	for _, body := range []string{
		`{"ids":[],"unexpected":true}` + tail,
		`{"ids":[]} null` + tail,
		`{"ids":x}` + tail,
	} {
		if code, out := s.rawDeskBody(http.MethodPut, path, body); code != http.StatusBadRequest || out["code"] != "invalid_json" {
			t.Fatalf("order %.40q with a long tail = %d %v", body, code, out)
		}
	}
	for _, body := range []string{`{"ids":[]}` + tail, `{"ids":[` + tail} {
		if code, out := s.rawDeskBody(http.MethodPut, path, body); code != http.StatusRequestEntityTooLarge || out["code"] != "request_too_large" {
			t.Fatalf("order %.40q with a long tail = %d %v", body, code, out)
		}
	}
}

func TestABodyOverTheLimitIs413EvenWhenOnlyWhitespaceFollowsAValueThatFits(t *testing.T) {
	s := newStack(t)
	acme, _ := s.namedDesk(s.alice.cookie, s.one, "Acme", nil)
	for _, r := range []struct {
		method, path, body string
	}{
		{http.MethodPut, desksPath(s.one) + "/order", `{"ids":[` + acme + `]}`},
		{http.MethodPatch, deskPath(s.one, acme, ""), `{"version":1,"name":"Moved"}`},
		{http.MethodPost, desksPath(s.one), `{"name":"Another"}`},
	} {
		if code, out := s.rawDeskBody(r.method, r.path, r.body+strings.Repeat(" ", 1<<16)); code != http.StatusRequestEntityTooLarge || out["code"] != "request_too_large" {
			t.Fatalf("%s %s with a long tail = %d %v", r.method, r.path, code, out)
		}
	}
	if s.scalar(`SELECT count(*) FROM desks WHERE name = 'Acme' AND version = 1`) != 1 || s.scalar(`SELECT count(*) FROM desks`) != 1 {
		t.Fatal("a refused body changed the desks")
	}
}

func TestDeskItemsRoutesArePrivate(t *testing.T) {
	s := newStack(t)
	id, _ := s.namedDesk(s.alice.cookie, s.one, "Launch", nil)
	path := deskPath(s.one, id, "/items")
	body := map[string]any{"color": "green"}
	for _, c := range []struct{ cookie, path string }{{s.bob.cookie, path}, {s.alice.cookie, deskPath(s.two, id, "/items")}} {
		if code, _ := s.browser(c.cookie, http.MethodGet, c.path, nil); code != http.StatusNotFound {
			t.Fatalf("foreign read = %d", code)
		}
		if code, _ := s.browser(c.cookie, http.MethodPost, c.path, body); code != http.StatusNotFound {
			t.Fatalf("foreign write = %d", code)
		}
	}
	if r := s.request(http.MethodPost, path, body, sameOrigin(s.alice.cookie)); r.Code != http.StatusNoContent {
		t.Fatalf("edit %d %s", r.Code, r.Body.String())
	}
	if code, got := s.browser(s.alice.cookie, http.MethodGet, path, nil); code != http.StatusOK || got["color"] != "green" || got["items"] == nil {
		t.Fatalf("read %d %v", code, got)
	}
}
