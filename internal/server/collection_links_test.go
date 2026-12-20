package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"net/url"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/audit/audittest"
)

func (s *stack) collectionLinks(ws, space int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/collection-links%s", ws, space, tail)
}

type collectionLink struct {
	id    int64
	token string
	url   string
}

func (s *stack) linkCollection(cookie string, space int64, body map[string]any) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodPost, s.collectionLinks(s.one, space, ""), body)
}

func (s *stack) mustLinkCollection(cookie string, space int64, body map[string]any) collectionLink {
	s.t.Helper()
	code, got := s.linkCollection(cookie, space, body)
	if code != http.StatusCreated {
		s.t.Fatalf("link a collection = %d %v", code, got)
	}
	u := got["url"].(string)
	return collectionLink{id: id(got["link"].(map[string]any)["id"]), url: u, token: u[strings.LastIndex(u, "/")+1:]}
}

func (s *stack) readCollection(token, cursor string, with ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	path := "/api/public/c/" + token
	if cursor != "" {
		path += "?" + url.Values{"cursor": {cursor}}.Encode()
	}
	return s.request(http.MethodGet, path, nil, with...)
}

func (s *stack) collectionRows(token string) []map[string]any {
	s.t.Helper()
	rec := s.readCollection(token, "")
	if rec.Code != http.StatusOK {
		s.t.Fatalf("public read of a collection = %d %s", rec.Code, rec.Body)
	}
	var rows []map[string]any
	for _, r := range decode(rec)["rows"].([]any) {
		rows = append(rows, r.(map[string]any))
	}
	return rows
}

func (s *stack) linkGone(token string) {
	s.t.Helper()
	rec := s.readCollection(token, "")
	if rec.Code != http.StatusNotFound || decode(rec)["code"] != "publication_not_found" {
		s.t.Fatalf("public read of a collection link = %d %s, want 404 publication_not_found", rec.Code, rec.Body)
	}
}

func titles(rows []map[string]any) []string {
	var out []string
	for _, r := range rows {
		out = append(out, r["title"].(string))
	}
	slices.Sort(out)
	return out
}

func pointsLink(fields ...string) map[string]any {
	return map[string]any{
		"collection": "answers", "title": "Scores",
		"filters": []any{map[string]any{"field": "points", "op": ">=", "value": 2}},
		"fields":  fields,
	}
}

func newCollectionStack(t *testing.T, scope string) (*stack, recordWire) {
	s := newPublishStack(t, publicOrigin)
	rw := s.recordsAt(s.one, s.team, 0)
	rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "answers", "declaration": declaration(scope)}, http.StatusCreated)
	for _, r := range []struct {
		cookie, title string
		points        int
	}{{s.bob.cookie, "bob high", 3}, {s.bob.cookie, "bob low", 1}, {s.alice.cookie, "alice high", 5}} {
		rw.call(r.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": r.title, "points": r.points, "secret": "hidden " + r.title}}, http.StatusCreated)
	}
	return s, rw
}

func TestALinkToAnOwnCollectionShowsTheMakersRowsThatItsFilterSelectsWithItsFieldsOnly(t *testing.T) {
	s, rw := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title", "points"))
	if !strings.HasPrefix(link.url, publicOrigin+"/api/public/c/") || len(link.token) != 43 {
		t.Fatalf("url = %q", link.url)
	}
	rec := s.readCollection(link.token, "")
	for header, want := range map[string]string{"Cache-Control": "no-store", "X-Robots-Tag": "noindex, nofollow", "Referrer-Policy": "no-referrer"} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	rows := s.collectionRows(link.token)
	if got := titles(rows); !slices.Equal(got, []string{"bob high"}) {
		t.Fatalf("an own collection's link shows %v, want only the maker's rows the filter selects", got)
	}
	if len(rows[0]) != 2 || rows[0]["points"] != float64(3) {
		t.Fatalf("a row shows %v, want only the link's fields", rows[0])
	}
	if strings.Contains(rec.Body.String(), "hidden") || strings.Contains(rec.Body.String(), "Bob") {
		t.Fatalf("the public reply says more than the link's fields: %s", rec.Body)
	}

	rw.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "bob later", "points": 4}}, http.StatusCreated)
	col := rw.call(s.bob.cookie, http.MethodGet, "/answers", nil, http.StatusOK)
	wider := declaration("own")
	wider["fields"].(map[string]any)["extra"] = map[string]any{"type": "string"}
	rw.call(s.bob.cookie, http.MethodPut, "/answers", map[string]any{"version": col["version"], "declaration": wider}, http.StatusOK)
	rw.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "bob extra", "points": 9, "extra": "new field"}}, http.StatusCreated)
	rows = s.collectionRows(link.token)
	if got := titles(rows); !slices.Equal(got, []string{"bob extra", "bob high", "bob later"}) {
		t.Fatalf("a live link shows %v after later records", got)
	}
	for _, r := range rows {
		if _, shown := r["extra"]; shown {
			t.Fatalf("a field added after the link was made is in it: %v", r)
		}
	}

	all := s.mustLinkCollection(s.bob.cookie, s.team, map[string]any{
		"collection": "answers", "filters": []any{map[string]any{"field": "title", "op": "exists", "value": true}}, "fields": []string{"title"},
	})
	if got := titles(s.collectionRows(all.token)); slices.Contains(got, "alice high") {
		t.Fatalf("an own collection's link shows another member's row: %v", got)
	}
}

func TestALinkOfAnAllCollectionShowsWhatItsMakerReads(t *testing.T) {
	s, _ := newCollectionStack(t, "all")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	if got := titles(s.collectionRows(link.token)); !slices.Equal(got, []string{"alice high", "bob high"}) {
		t.Fatalf("an all collection's link shows %v", got)
	}
}

func TestACollectionLinkNeverShowsADeletedRecord(t *testing.T) {
	s, rw := newCollectionStack(t, "all")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	page := rw.call(s.bob.cookie, http.MethodGet, "/answers/records", nil, http.StatusOK)
	for _, r := range page["records"].([]any) {
		rec := r.(map[string]any)
		if rec["data"].(map[string]any)["title"] == "alice high" {
			rw.call(s.alice.cookie, http.MethodDelete, fmt.Sprintf("/answers/records/%d?version=1", id(rec["id"])), nil, http.StatusNoContent)
		}
	}
	if got := titles(s.collectionRows(link.token)); !slices.Equal(got, []string{"bob high"}) {
		t.Fatalf("a link shows %v after a delete", got)
	}
}

func TestACollectionLinkNeverListsOrFiltersAWriteOnlyFieldAndNeedsAFilter(t *testing.T) {
	s, _ := newCollectionStack(t, "own")
	for name, tc := range map[string]struct {
		body   map[string]any
		reason string
	}{
		"a write-only field listed":     {pointsLink("title", "secret"), "write_only"},
		"a write-only field filtered":   {map[string]any{"collection": "answers", "filters": []any{map[string]any{"field": "secret", "op": "=", "value": "x"}}, "fields": []string{"title"}}, "write_only"},
		"no filter":                     {map[string]any{"collection": "answers", "fields": []string{"title"}}, "no_link_filter"},
		"no field":                      {pointsLink(), "bad_link_fields"},
		"a field twice":                 {pointsLink("title", "title"), "bad_link_fields"},
		"a field the collection lacks":  {pointsLink("nope"), "unknown_field"},
		"a filter the collection lacks": {map[string]any{"collection": "answers", "filters": []any{map[string]any{"field": "nope", "op": "=", "value": 1}}, "fields": []string{"title"}}, "unknown_field"},
	} {
		code, body := s.linkCollection(s.bob.cookie, s.team, tc.body)
		if code != http.StatusBadRequest || body["code"] != "record_invalid" || body["params"].(map[string]any)["reason"] != tc.reason {
			t.Errorf("%s = %d %v, want 400 record_invalid %s", name, code, body, tc.reason)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM collection_links`) + s.scalar(`SELECT count(*) FROM audit_events WHERE action LIKE 'collection_link_%'`); n != 0 {
		t.Fatalf("refused links left %d rows or audit events", n)
	}
}

func TestACollectionLinkAnswersAsRevokedOnceItsMakerLeavesTheSpace(t *testing.T) {
	s, _ := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	s.collectionRows(link.token)
	s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
	s.linkGone(link.token)
}

func TestACollectionLinkNeedsTheWorkspacesSwitchToBeMadeAndRead(t *testing.T) {
	s, _ := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	s.setPublicLinks(s.alice.cookie, s.one, "off")
	s.linkGone(link.token)
	if code, body := s.linkCollection(s.bob.cookie, s.team, pointsLink("title")); code != http.StatusForbidden || body["code"] != "publication_public_off" {
		t.Fatalf("a link with the switch off = %d %v", code, body)
	}
	s.setPublicLinks(s.alice.cookie, s.one, "on")
	s.collectionRows(link.token)
}

func TestACollectionLinkIsRateLimitedPerTokenAndPerAddress(t *testing.T) {
	s, _ := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	other := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("points"))
	from := func(i int) func(*http.Request) {
		return func(r *http.Request) { r.RemoteAddr = fmt.Sprintf("198.51.%d.%d:1234", i/250, i%250+1) }
	}
	for i := range 120 {
		if rec := s.readCollection(link.token, "", from(i)); rec.Code != http.StatusOK {
			t.Fatalf("read %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := s.readCollection(link.token, "", from(500))
	if rec.Code != http.StatusTooManyRequests || rec.Header().Get("Retry-After") == "" || decode(rec)["code"] != "publication_rate_limited" {
		t.Fatalf("a token's 121st read in a minute = %d %s", rec.Code, rec.Body)
	}
	for range 119 {
		s.readCollection(other.token, "", from(600))
	}
	if rec := s.readCollection(other.token, "", from(600)); rec.Code != http.StatusOK {
		t.Fatalf("an address's 120th read = %d %s", rec.Code, rec.Body)
	}
	if rec := s.readCollection(link.token+"x", "", from(600)); rec.Code != http.StatusTooManyRequests {
		t.Fatalf("an address's 121st read in a minute = %d %s", rec.Code, rec.Body)
	}
}

func TestACollectionLinkPagesWithACursor(t *testing.T) {
	s, rw := newCollectionStack(t, "own")
	for i := range 55 {
		rw.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": fmt.Sprintf("row %02d", i), "points": 2}}, http.StatusCreated)
	}
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	first := decode(s.readCollection(link.token, ""))
	next, _ := first["next"].(string)
	if len(first["rows"].([]any)) != 50 || next == "" {
		t.Fatalf("the first page has %d rows, next %q", len(first["rows"].([]any)), next)
	}
	second := decode(s.readCollection(link.token, next))
	if len(second["rows"].([]any)) != 6 || second["next"] != nil {
		t.Fatalf("the second page = %v", second)
	}
	if rec := s.readCollection(link.token, "not-a-cursor"); rec.Code != http.StatusBadRequest {
		t.Fatalf("a bad cursor = %d %s", rec.Code, rec.Body)
	}
}

func TestOnlyAWriterMakesACollectionLinkAndOnlyItsMakerOrAnAdminRevokesIt(t *testing.T) {
	s, _ := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))

	if code, body := s.linkCollection(s.carol.cookie, s.team, pointsLink("title")); code != http.StatusNotFound || body["code"] != "space_not_found" {
		t.Fatalf("a non-member makes a link = %d %v", code, body)
	}
	for _, method := range []string{http.MethodDelete, http.MethodGet} {
		if code, body := s.browser(s.carol.cookie, method, s.collectionLinks(s.one, s.team, fmt.Sprintf("/%d", link.id)), nil); code != http.StatusNotFound {
			t.Fatalf("a non-member's %s of another's link = %d %v", method, code, body)
		}
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.collectionLinks(s.one, s.secret, fmt.Sprintf("/%d", link.id)), nil); code != http.StatusNotFound {
		t.Fatalf("a revoke through another space = %d %v", code, body)
	}

	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	if code, body := s.linkCollection(s.carol.cookie, s.team, pointsLink("title")); code != http.StatusForbidden || body["code"] != "space_read_only" {
		t.Fatalf("a viewer makes a link = %d %v", code, body)
	}
	s.exec(`UPDATE space_members SET role = 'editor' WHERE space_id = ? AND user_id = ?`, s.team, s.carol.id)
	if code, body := s.browser(s.carol.cookie, http.MethodDelete, s.collectionLinks(s.one, s.team, fmt.Sprintf("/%d", link.id)), nil); code != http.StatusForbidden || body["code"] != "publication_not_publisher" {
		t.Fatalf("another writer revokes the maker's link = %d %v", code, body)
	}
	if code, body := s.browser(s.carol.cookie, http.MethodGet, s.collectionLinks(s.one, s.team, fmt.Sprintf("/%d", link.id)), nil); code != http.StatusNotFound {
		t.Fatalf("another writer copies the maker's link = %d %v", code, body)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'collection_link_revoked'`); n != 0 {
		t.Fatalf("refused revokes recorded %d events", n)
	}

	code, detail := s.browser(s.bob.cookie, http.MethodGet, s.collectionLinks(s.one, s.team, fmt.Sprintf("/%d", link.id)), nil)
	if code != http.StatusOK || detail["url"] != link.url {
		t.Fatalf("the maker copies the link again = %d %v", code, detail)
	}
	code, list := s.browser(s.carol.cookie, http.MethodGet, s.collectionLinks(s.one, s.team, ""), nil)
	if code != http.StatusOK || len(list["links"].([]any)) != 1 || list["enabled"] != true || strings.Contains(fmt.Sprint(list), link.token) {
		t.Fatalf("a writer's list = %d %v", code, list)
	}

	if code, body := s.browser(s.alice.cookie, http.MethodDelete, s.collectionLinks(s.one, s.team, fmt.Sprintf("/%d", link.id)), nil); code != http.StatusNoContent {
		t.Fatalf("an admin revokes = %d %v", code, body)
	}
	s.linkGone(link.token)
	var actor, target int64
	var details string
	for action, who := range map[string]int64{"collection_link_created": s.bob.id, "collection_link_revoked": s.alice.id} {
		if err := s.db.QueryRow(`SELECT actor_id, target_id, details FROM audit_events WHERE action = ? AND target_type = 'collection_link' AND workspace_id = ?`, action, s.one).Scan(&actor, &target, &details); err != nil {
			t.Fatalf("%s: %v", action, err)
		}
		if actor != who || target != link.id || details != fmt.Sprintf(`{"app":false,"space_id":%d}`, s.team) {
			t.Fatalf("%s: actor %d target %d details %s", action, actor, target, details)
		}
	}
	audittest.NoSecrets(t, s.db, map[string]string{"collection link": link.token})
}

func TestARevokedCollectionLinkKeepsItsRowButNotItsSealedToken(t *testing.T) {
	s, _ := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	if n := s.scalar(fmt.Sprintf(`SELECT count(*) FROM collection_links WHERE id = %d AND token_sealed IS NOT NULL AND revoked_at IS NULL`, link.id)); n != 1 {
		t.Fatalf("a live link's row = %d, want 1", n)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodDelete, s.collectionLinks(s.one, s.team, fmt.Sprintf("/%d", link.id)), nil); code != http.StatusNoContent {
		t.Fatalf("the maker revokes = %d %v", code, body)
	}
	if n := s.scalar(fmt.Sprintf(`SELECT count(*) FROM collection_links WHERE id = %d`, link.id)); n != 1 {
		t.Fatalf("rows of the revoked link = %d, want it kept", n)
	}
	if n := s.scalar(fmt.Sprintf(`SELECT count(*) FROM collection_links WHERE id = %d AND revoked_at IS NOT NULL AND revoked_by = %d AND token_sealed IS NULL`, link.id, s.bob.id)); n != 1 {
		t.Fatal("the revoked link keeps its sealed token or lacks who revoked it and when")
	}
	s.linkGone(link.token)
}

func TestAnAppsCollectionLinkNeedsThePublishCapabilityToBeMadeAndRead(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), false)
	rw := s.recordsAt(s.one, s.team, app.id)
	rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "answers", "declaration": declaration("all")}, http.StatusCreated)
	rw.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "lead", "points": 3}}, http.StatusCreated)
	body := pointsLink("title")
	body["app_id"] = app.id
	link := s.mustLinkCollection(s.bob.cookie, s.team, body)
	if got := titles(s.collectionRows(link.token)); !slices.Equal(got, []string{"lead"}) {
		t.Fatalf("an app's collection link shows %v", got)
	}
	s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, NULL, 'user')`, app.id)
	s.linkGone(link.token)
	if code, got := s.linkCollection(s.bob.cookie, s.team, body); code != http.StatusForbidden || got["code"] != "app_forbidden" {
		t.Fatalf("a link without the publish capability = %d %v", code, got)
	}
}

func (rw recordWire) redeclare(cookie string, change func(fields map[string]any)) {
	rw.s.t.Helper()
	col := rw.call(cookie, http.MethodGet, "/answers", nil, http.StatusOK)
	d := col["declaration"].(map[string]any)
	change(d["fields"].(map[string]any))
	rw.call(cookie, http.MethodPut, "/answers", map[string]any{"version": col["version"], "declaration": d}, http.StatusOK)
}

func TestNoLinkReachesTheRecordsAnAppKeepsInItsOwnCollection(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), false)
	var made int
	if err := s.db.QueryRow(`SELECT count(*) FROM record_collections WHERE app_id = ? AND name = 'records'`, app.id).Scan(&made); err != nil || made != 1 {
		t.Fatalf("the app's collection: %d %v", made, err)
	}
	body := pointsLink("title")
	body["app_id"] = app.id
	body["collection"] = "records"
	body["filters"] = []any{map[string]any{"field": "name", "op": "exists", "value": true}}
	body["fields"] = []string{"name"}
	if code, got := s.linkCollection(s.bob.cookie, s.team, body); code != http.StatusNotFound || got["code"] != "record_collection_not_found" {
		t.Fatalf("a link to an app's own records = %d %v", code, got)
	}
}

func TestADeadCollectionLinkAnswersTheSame404WhateverItsCursor(t *testing.T) {
	s, _ := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
	if rec := s.readCollection(link.token, "not-a-cursor"); rec.Code != http.StatusBadRequest {
		t.Fatalf("a live link's bad cursor = %d %s", rec.Code, rec.Body)
	}
	s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, s.team, s.bob.id)
	for _, cursor := range []string{"", "not-a-cursor"} {
		if rec := s.readCollection(link.token, cursor); rec.Code != http.StatusNotFound || decode(rec)["code"] != "publication_not_found" {
			t.Fatalf("a dead link read with cursor %q = %d %s", cursor, rec.Code, rec.Body)
		}
	}
}

func TestThePublicFieldListDropsAFieldMadeWriteOnlyOrRemoved(t *testing.T) {
	s, rw := newCollectionStack(t, "own")
	link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title", "points", "note"))
	rw.redeclare(s.bob.cookie, func(f map[string]any) { f["note"].(map[string]any)["writeOnly"] = true })
	rec := s.readCollection(link.token, "")
	if got := fmt.Sprint(decode(rec)["fields"]); got != "[title points]" {
		t.Fatalf("after a field became write-only the link lists %s", got)
	}
	rw.redeclare(s.bob.cookie, func(f map[string]any) { delete(f, "title") })
	rec = s.readCollection(link.token, "")
	if got := fmt.Sprint(decode(rec)["fields"]); got != "[points]" || fmt.Sprint(decode(rec)["rows"]) != "[map[points:3]]" {
		t.Fatalf("after a field was removed the link answers %s", rec.Body)
	}
}

func TestACollectionLinkAnswersAsRevokedWhenItsFilterNoLongerFits(t *testing.T) {
	for name, change := range map[string]func(map[string]any){
		"made write-only": func(f map[string]any) { f["points"].(map[string]any)["writeOnly"] = true },
		"removed":         func(f map[string]any) { delete(f, "points") },
	} {
		t.Run(name, func(t *testing.T) {
			s, rw := newCollectionStack(t, "own")
			link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
			rw.redeclare(s.bob.cookie, change)
			s.linkGone(link.token)
		})
	}
}

func TestACollectionLinkAnswersAsRevokedWhenItsSpaceOrMakerIsGone(t *testing.T) {
	for name, gone := range map[string]func(s *stack){
		"the space archived": func(s *stack) {
			s.exec(`UPDATE spaces SET archived_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.team)
		},
		"the maker disabled": func(s *stack) {
			s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.bob.id)
		},
		"the space replaced under its id": func(s *stack) {
			s.exec(`DELETE FROM spaces WHERE id = ?`, s.team)
			s.exec(`INSERT INTO spaces (id, workspace_id, kind, name) VALUES (?, ?, 'shared', 'Team')`, s.team, s.one)
			s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.team, s.bob.id)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s, _ := newCollectionStack(t, "all")
			link := s.mustLinkCollection(s.bob.cookie, s.team, pointsLink("title"))
			s.collectionRows(link.token)
			gone(s)
			s.linkGone(link.token)
		})
	}
}

func TestAnAppMakerWhoKeepsPublishButLosesTheRecordsLinksNothing(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), false)
	rw := s.recordsAt(s.one, s.team, app.id)
	rw.call(s.bob.cookie, http.MethodPost, "", map[string]any{"name": "answers", "declaration": declaration("all")}, http.StatusCreated)
	rw.call(s.bob.cookie, http.MethodPost, "/answers/records", map[string]any{"fields": map[string]any{"title": "lead", "points": 3}}, http.StatusCreated)
	body := pointsLink("title")
	body["app_id"] = app.id
	link := s.mustLinkCollection(s.bob.cookie, s.team, body)
	s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'publisher')`, app.id, s.bob.id)
	if code, got := s.linkCollection(s.bob.cookie, s.team, body); code != http.StatusForbidden || got["code"] != "record_forbidden" {
		t.Fatalf("a publisher who can't list the records makes a link = %d %v", code, got)
	}
	s.linkGone(link.token)
}
