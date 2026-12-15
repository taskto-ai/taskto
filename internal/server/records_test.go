package server

import (
	"context"
	"encoding/json"
	"fmt"
	"net/http"
	"net/url"
	"reflect"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/access"
	"taskto.ai/taskto/internal/quota"
	"taskto.ai/taskto/internal/recordstore"
)

type recordWire struct {
	s     *stack
	ws    int64
	space int64
	app   int64
	store *recordstore.Service
}

func (s *stack) recordsAt(ws, space, app int64) recordWire {
	return recordWire{s: s, ws: ws, space: space, app: app, store: recordstore.New(s.db, access.New(s.db, nil))}
}

func (rw recordWire) path(tail string) string {
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d", rw.ws, rw.space)
	if rw.app != 0 {
		base += fmt.Sprintf("/apps/%d", rw.app)
	}
	return base + "/collections" + tail
}

func (rw recordWire) place() recordstore.Place {
	return recordstore.Place{Space: access.Space{
		ID: rw.space, WorkspaceID: rw.ws,
		Generation: rw.s.scalar(`SELECT generation FROM spaces WHERE id = ?`, rw.space),
	}, AppID: rw.app}
}

func (rw recordWire) call(cookie, method, tail string, body any, want int) map[string]any {
	rw.s.t.Helper()
	code, got := rw.s.browser(cookie, method, rw.path(tail), body)
	if code != want {
		rw.s.t.Fatalf("%s %s = %d %v, want %d", method, tail, code, got, want)
	}
	return got
}

func (rw recordWire) same(label string, wire map[string]any, goValue any, err error) {
	rw.s.t.Helper()
	if err != nil {
		rw.s.t.Fatalf("%s: Go interface: %v", label, err)
	}
	raw, err := json.Marshal(goValue)
	if err != nil {
		rw.s.t.Fatal(err)
	}
	var want map[string]any
	if err := json.Unmarshal(raw, &want); err != nil {
		rw.s.t.Fatal(err)
	}
	if !reflect.DeepEqual(wire, want) {
		rw.s.t.Fatalf("%s: the route answered %v, the Go interface %v", label, wire, want)
	}
}

func declaration(scope string) map[string]any {
	return map[string]any{
		"scope": scope,
		"fields": map[string]any{
			"title":  map[string]any{"type": "string", "required": true, "max": 100},
			"points": map[string]any{"type": "integer"},
			"note":   map[string]any{"type": "string"},
			"secret": map[string]any{"type": "string", "writeOnly": true},
		},
	}
}

func filtersQuery(filters ...map[string]any) string {
	raw, _ := json.Marshal(filters)
	return "?" + url.Values{"filters": {string(raw)}}.Encode()
}

func TestRecordRoutesAnswerAsTheGoInterface(t *testing.T) {
	s := newStack(t)
	for _, app := range []bool{false, true} {
		t.Run(fmt.Sprintf("app=%v", app), func(t *testing.T) {
			s.t = t
			rw := s.recordsAt(s.one, s.team, 0)
			if app {
				rw.app = s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), false).id
			}
			ctx := context.Background()
			at := rw.place()

			declared := rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "answers", "declaration": declaration("own")}, http.StatusCreated)
			col, err := rw.store.Get(ctx, s.bob.id, at, "answers")
			rw.same("declare", declared, col, err)
			rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "answers", "declaration": declaration("own")}, http.StatusConflict)
			rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "questions", "declaration": declaration("all")}, http.StatusCreated)

			list := rw.call(s.alice.cookie, http.MethodGet, "", nil, http.StatusOK)
			cols, err := rw.store.List(ctx, s.alice.id, at)
			rw.same("list collections", list, recordstore.CollectionList{Collections: cols}, err)
			got := rw.call(s.alice.cookie, http.MethodGet, "/answers", nil, http.StatusOK)
			rw.same("get collection", got, col, nil)

			byBob := rw.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "b", "points": 3, "secret": "s"}, "client_key": "k1"}, http.StatusCreated)
			again := rw.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "other"}, "client_key": "k1"}, http.StatusCreated)
			if !reflect.DeepEqual(byBob, again) {
				t.Fatalf("a retried create made another record: %v, %v", byBob, again)
			}
			if _, shown := byBob["data"].(map[string]any)["secret"]; shown != app {
				t.Fatalf("a write-only field for its writer, who manages the app's data only in an app with no roles: %v", byBob)
			}
			bobID := id(byBob["id"])
			rw.call(s.alice.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "a"}}, http.StatusCreated)
			rw.call(s.alice.cookie, http.MethodPost, "/questions/records", map[string]any{"fields": map[string]any{"title": "q"}}, http.StatusCreated)
			rw.call(s.bob.cookie, http.MethodPost, "/questions/records", map[string]any{"fields": map[string]any{"title": "q2"}}, http.StatusCreated)

			page := rw.call(s.bob.cookie, http.MethodGet, "/answers/records", nil, http.StatusOK)
			if page["scope"] != "own" || page["count"] != float64(1) || len(page["records"].([]any)) != 1 {
				t.Fatalf("an own collection's page for bob: %v", page)
			}
			p, err := rw.store.Records().List(ctx, s.bob.id, at, "answers", recordstore.Query{})
			rw.same("list own", page, p, err)
			page = rw.call(s.bob.cookie, http.MethodGet, "/questions/records", nil, http.StatusOK)
			if page["scope"] != "all" || page["count"] != float64(2) {
				t.Fatalf("an all collection's page for bob: %v", page)
			}
			q := recordstore.Query{Filters: []recordstore.Filter{{Field: "points", Op: ">=", Value: 2}}, Sort: "title", Desc: true, Limit: 1}
			page = rw.call(s.bob.cookie, http.MethodGet, "/answers/records"+filtersQuery(map[string]any{"field": "points", "op": ">=", "value": 2})+"&sort=title&desc=true&limit=1", nil, http.StatusOK)
			p, err = rw.store.Records().List(ctx, s.bob.id, at, "answers", q)
			rw.same("list filtered", page, p, err)
			bads := []struct{ query, reason string }{
				{filtersQuery(map[string]any{"field": "nope", "op": "=", "value": 1}), "unknown_field"},
				{"?sort=title&cursor=garbage", "bad_cursor"},
				{"?filters=%5B", "bad_filter"},
			}
			if !app {
				bads = append(bads, struct{ query, reason string }{filtersQuery(map[string]any{"field": "secret", "op": "=", "value": "s"}), "write_only"})
			}
			for _, bad := range bads {
				got := rw.call(s.bob.cookie, http.MethodGet, "/answers/records"+bad.query, nil, http.StatusBadRequest)
				if got["code"] != "record_invalid" || got["params"].(map[string]any)["reason"] != bad.reason {
					t.Fatalf("%s: %v", bad.query, got)
				}
			}

			one := fmt.Sprintf("/answers/records/%d", bobID)
			got = rw.call(s.bob.cookie, http.MethodGet, one, nil, http.StatusOK)
			r, err := rw.store.Records().Get(ctx, s.bob.id, at, "answers", bobID)
			rw.same("get record", got, r, err)
			got = rw.call(s.bob.cookie, http.MethodPatch, one, map[string]any{"version": 1, "fields": map[string]any{"points": 4, "note": "n"}}, http.StatusOK)
			if got["version"] != float64(2) {
				t.Fatalf("update: %v", got)
			}
			r, err = rw.store.Records().Get(ctx, s.bob.id, at, "answers", bobID)
			rw.same("updated record", got, r, err)
			stale := rw.call(s.bob.cookie, http.MethodPatch, one, map[string]any{"version": 1, "fields": map[string]any{"points": 5}}, http.StatusConflict)
			if stale["code"] != "record_conflict" {
				t.Fatalf("stale update: %v", stale)
			}
			rw.same("conflict's current", stale["current"].(map[string]any), r, nil)
			invalid := rw.call(s.bob.cookie, http.MethodPatch, one, map[string]any{"version": 2, "fields": map[string]any{"title": nil}}, http.StatusBadRequest)
			if p := invalid["params"].(map[string]any); invalid["code"] != "record_invalid" || p["reason"] != "missing_field" || p["field"] != "title" {
				t.Fatalf("missing field: %v", invalid)
			}

			history := rw.call(s.bob.cookie, http.MethodGet, one+"/history", nil, http.StatusOK)
			entries, err := rw.store.Records().History(ctx, s.bob.id, at, "answers", bobID)
			rw.same("history", history, recordstore.History{Entries: entries}, err)
			if e := history["entries"].([]any); len(e) != 2 || e[0].(map[string]any)["via"] != map[bool]string{false: "api", true: "app"}[app] {
				t.Fatalf("history: %v", history)
			}

			rw.call(s.bob.cookie, http.MethodDelete, one+"?version=1", nil, http.StatusConflict)
			rw.call(s.bob.cookie, http.MethodDelete, one+"?version=2", nil, http.StatusNoContent)
			gone := rw.call(s.bob.cookie, http.MethodGet, one, nil, http.StatusNotFound)
			if gone["code"] != "record_not_found" {
				t.Fatalf("deleted: %v", gone)
			}
			rw.call(s.alice.cookie, http.MethodGet, one+"/history", nil, http.StatusOK)

			declared = rw.call(s.bob.cookie, http.MethodGet, "/questions", nil, http.StatusOK)
			fewer := declaration("all")
			delete(fewer["fields"].(map[string]any), "note")
			changed := rw.call(s.bob.cookie, http.MethodPut, "/questions", map[string]any{"version": declared["version"], "declaration": fewer}, http.StatusOK)
			col, err = rw.store.Get(ctx, s.bob.id, at, "questions")
			rw.same("change", changed, col, err)
			conflict := rw.call(s.bob.cookie, http.MethodPut, "/questions", map[string]any{"version": declared["version"], "declaration": fewer}, http.StatusConflict)
			if conflict["code"] != "record_collection_changed" {
				t.Fatalf("stale change: %v", conflict)
			}
			rw.same("changed's current", conflict["current"].(map[string]any), col, nil)
			widened := rw.call(s.bob.cookie, http.MethodPut, "/answers", map[string]any{"version": 1, "declaration": declaration("all")}, http.StatusBadRequest)
			if widened["params"].(map[string]any)["reason"] != "scope_widened" {
				t.Fatalf("widened: %v", widened)
			}
			erased := rw.call(s.alice.cookie, http.MethodPost, "/questions/erase", map[string]any{"version": changed["version"], "field": "note"}, http.StatusOK)
			col, err = rw.store.Get(ctx, s.alice.id, at, "questions")
			rw.same("erase", erased, col, err)
		})
	}
	s.t = t
}

func TestRecordRoutesRefuseOtherPeopleAndWorkspaces(t *testing.T) {
	s := newStack(t)
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	for _, app := range []bool{false, true} {
		t.Run(fmt.Sprintf("app=%v", app), func(t *testing.T) {
			s.t = t
			mine := s.recordsAt(s.one, s.alice.private, 0)
			team := s.recordsAt(s.one, s.team, 0)
			if app {
				mine.app = s.createApp(s.alice.cookie, s.one, s.alice.private, "Mine", formDefinition("form", goodContext()), false).id
				team.app = s.createApp(s.bob.cookie, s.one, s.team, "Team", formDefinition("form", goodContext()), false).id
			}
			mine.call(s.alice.cookie, http.MethodPost, "", map[string]any{"name": "notes", "declaration": declaration("all")}, http.StatusCreated)
			rec := mine.call(s.alice.cookie, http.MethodPost, "/notes/records", map[string]any{"fields": map[string]any{"title": "x"}}, http.StatusCreated)
			team.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "answers", "declaration": declaration("own")}, http.StatusCreated)
			bobs := team.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "b"}}, http.StatusCreated)

			type route struct {
				method, tail string
				body         any
			}
			routes := func(name string, record int64) []route {
				one := fmt.Sprintf("/%s/records/%d", name, record)
				return []route{
					{http.MethodGet, "", nil},
					{http.MethodPost, "", map[string]any{"name": "other", "declaration": declaration("all")}},
					{http.MethodGet, "/" + name, nil},
					{http.MethodPut, "/" + name, map[string]any{"version": 1, "declaration": declaration("all")}},
					{http.MethodPost, "/" + name + "/erase", map[string]any{"version": 1, "field": "note"}},
					{http.MethodGet, "/" + name + "/records", nil},
					{http.MethodPost, "/" + name + "/records", map[string]any{"fields": map[string]any{"title": "y"}}},
					{http.MethodGet, one, nil},
					{http.MethodPatch, one, map[string]any{"version": 1, "fields": map[string]any{"title": "z"}}},
					{http.MethodDelete, one + "?version=1", nil},
					{http.MethodGet, one + "/history", nil},
				}
			}
			other := mine
			other.ws = s.two
			for _, r := range routes("notes", id(rec["id"])) {
				for _, cookie := range []string{s.bob.cookie, s.carol.cookie} {
					if code, body := s.browser(cookie, r.method, mine.path(r.tail), r.body); code != http.StatusNotFound {
						t.Fatalf("another person's %s %s = %d %v", r.method, r.tail, code, body)
					}
				}
				if code, body := s.browser(s.alice.cookie, r.method, other.path(r.tail), r.body); code != http.StatusNotFound {
					t.Fatalf("another workspace's %s %s = %d %v", r.method, r.tail, code, body)
				}
			}
			for _, r := range routes("answers", id(bobs["id"])) {
				code, body := s.browser(s.carol.cookie, r.method, team.path(r.tail), r.body)
				if r.method == http.MethodGet && r.tail == "/answers/records" {
					continue
				}
				if r.method == http.MethodGet && (r.tail == "" || r.tail == "/answers") {
					if code != http.StatusOK {
						t.Fatalf("a viewer reads the declarations: %s %s = %d %v", r.method, r.tail, code, body)
					}
					continue
				}
				if code != http.StatusNotFound && code != http.StatusForbidden {
					t.Fatalf("a viewer's %s %s = %d %v", r.method, r.tail, code, body)
				}
				if r.method != http.MethodGet && (code != http.StatusForbidden || body["code"] != "space_read_only") {
					t.Fatalf("a viewer's write %s %s = %d %v", r.method, r.tail, code, body)
				}
			}
			code, body := s.browser(s.carol.cookie, http.MethodGet, team.path("/answers/records"), nil)
			if app && (code != http.StatusOK || body["scope"] != "own" || body["count"] != float64(0)) {
				t.Fatalf("an app's reader lists an own collection: %d %v", code, body)
			}
			if !app && (code != http.StatusForbidden || body["code"] != "record_forbidden") {
				t.Fatalf("a viewer lists an own collection: %d %v", code, body)
			}
			team.call(s.alice.cookie, http.MethodGet, fmt.Sprintf("/answers/records/%d", id(bobs["id"])), nil, http.StatusNotFound)
			team.call(s.alice.cookie, http.MethodPatch, fmt.Sprintf("/answers/records/%d", id(bobs["id"])), map[string]any{"version": 1, "fields": map[string]any{"title": "z"}}, http.StatusNotFound)
			team.call(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/answers/records/%d?version=1", id(bobs["id"])), nil, http.StatusNotFound)
			if s.scalar(`SELECT count(*) FROM records WHERE id = ?`, id(bobs["id"])) != 1 {
				t.Fatal("another person's record was deleted")
			}
		})
	}
	s.t = t
}

func TestRecordRoutesTakeJSONOnly(t *testing.T) {
	s := newStack(t)
	rw := s.recordsAt(s.one, s.alice.private, 0)
	rw.call(s.alice.cookie, http.MethodPost, "", map[string]any{"name": "notes", "declaration": declaration("all")}, http.StatusCreated)
	if code, _ := s.browser(s.alice.cookie, http.MethodGet, rw.path("/notes/records?limit=-1"), nil); code != http.StatusBadRequest {
		t.Fatalf("a negative limit: %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodDelete, rw.path("/notes/records/1"), nil); code != http.StatusBadRequest {
		t.Fatalf("a delete without a version: %d", code)
	}
	if code, body := s.browser(s.alice.cookie, http.MethodPost, rw.path("/notes/records"), map[string]any{"fields": []any{1}}); code != http.StatusBadRequest || body["code"] != "invalid_json" {
		t.Fatalf("fields that are no object: %d %v", code, body)
	}
}

func TestRecordRoutesRefuseAnAppOfAnotherSpace(t *testing.T) {
	s := newStack(t)
	mine := s.recordsAt(s.one, s.alice.private, 0)
	mine.app = s.createApp(s.alice.cookie, s.one, s.alice.private, "Mine", formDefinition("form", goodContext()), false).id
	mine.call(s.alice.cookie, http.MethodPost, "", map[string]any{"name": "notes", "declaration": declaration("all")}, http.StatusCreated)
	wrong := mine
	wrong.space = s.team
	s.recordsAt(s.one, s.team, 0).call(s.alice.cookie, http.MethodGet, "", nil, http.StatusOK)
	for _, r := range []struct {
		method, tail string
		body         any
	}{
		{http.MethodGet, "", nil},
		{http.MethodGet, "/notes/records", nil},
		{http.MethodPost, "", map[string]any{"name": "other", "declaration": declaration("all")}},
		{http.MethodPost, "/notes/records", map[string]any{"fields": map[string]any{"title": "x"}}},
	} {
		if code, body := s.browser(s.alice.cookie, r.method, wrong.path(r.tail), r.body); code != http.StatusNotFound {
			t.Fatalf("an app through another space: %s %s = %d %v", r.method, r.tail, code, body)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM record_collections WHERE space_id = ?`, s.team); n != 0 {
		t.Fatalf("a collection was declared in the wrong space: %d", n)
	}
}

func TestRecordRoutesRefuseAccessTokens(t *testing.T) {
	s := newStack(t)
	token, _ := s.newToken(s.alice.cookie, s.one, "agent")
	for _, rw := range []recordWire{s.recordsAt(s.one, s.alice.private, 0), s.recordsAt(s.one, s.team, 0)} {
		for _, r := range []struct {
			method, tail string
			body         any
		}{
			{http.MethodGet, "", nil},
			{http.MethodPost, "", map[string]any{"name": "notes", "declaration": declaration("all")}},
		} {
			if code, reply := s.api(token, r.method, rw.path(r.tail), r.body); code != http.StatusForbidden || reply["code"] != "token_refused" {
				t.Fatalf("a token's %s %s = %d %v", r.method, rw.path(r.tail), code, reply)
			}
		}
	}
}

func TestRecordRoutesAnswerMalformedIDsWithNotFound(t *testing.T) {
	s := newStack(t)
	rw := s.recordsAt(s.one, s.alice.private, 0)
	rw.call(s.alice.cookie, http.MethodPost, "", map[string]any{"name": "notes", "declaration": declaration("all")}, http.StatusCreated)
	base := fmt.Sprintf("/api/workspaces/%d/spaces/%d", s.one, s.alice.private)
	for _, app := range []string{"abc", "0", "-1"} {
		for _, method := range []string{http.MethodGet, http.MethodPost} {
			if code, body := s.browser(s.alice.cookie, method, base+"/apps/"+app+"/collections", map[string]any{}); code != http.StatusNotFound {
				t.Fatalf("app %q, %s = %d %v", app, method, code, body)
			}
		}
	}
	for _, record := range []string{"abc", "0", "-1"} {
		one := "/notes/records/" + record
		for _, r := range []struct {
			method, tail string
			body         any
		}{
			{http.MethodGet, one, nil},
			{http.MethodGet, one + "/history", nil},
			{http.MethodPatch, one, map[string]any{"version": 1, "fields": map[string]any{}}},
			{http.MethodDelete, one + "?version=1", nil},
		} {
			if code, body := s.browser(s.alice.cookie, r.method, rw.path(r.tail), r.body); code != http.StatusNotFound || body["code"] != "record_not_found" {
				t.Fatalf("record %q, %s %s = %d %v", record, r.method, r.tail, code, body)
			}
		}
	}
}

func TestRecordRoutesCountTowardTheStorageQuota(t *testing.T) {
	s := quotaStack(t, quota.Limits{Workspace: 1 << 20})
	rw := s.recordsAt(s.one, s.team, 0)
	rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "notes", "declaration": declaration("all")}, http.StatusCreated)
	big := strings.Repeat("x", 60<<10)
	rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "big", "declaration": map[string]any{
		"scope": "all", "fields": map[string]any{"body": map[string]any{"type": "string"}},
	}}, http.StatusCreated)
	for i := range 8 {
		rw.call(s.bob.cookie, http.MethodPost, "/big/records", map[string]any{"fields": map[string]any{"body": fmt.Sprint(i) + big}}, http.StatusCreated)
	}
	got := rw.call(s.bob.cookie, http.MethodPost, "/big/records", map[string]any{"fields": map[string]any{"body": big}}, http.StatusInsufficientStorage)
	if got["code"] != "quota_workspace" {
		t.Fatalf("a create over the workspace quota: %v", got)
	}
	rw.call(s.bob.cookie, http.MethodPost, "/notes/records", map[string]any{"fields": map[string]any{"title": "small"}}, http.StatusCreated)
}
