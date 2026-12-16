package server

import (
	"encoding/json"
	"fmt"
	"net/http"
	"strings"
	"testing"
)

func (s *stack) publicForms(cookie string, space int64, app formApp) (int, map[string]any) {
	s.t.Helper()
	return s.browser(cookie, http.MethodGet, s.appsAt(s.one, space, fmt.Sprintf("/%d/public-forms", app.id)), nil)
}

func stringList(v any) []string {
	var out []string
	for _, x := range v.([]any) {
		out = append(out, x.(string))
	}
	return out
}

func TestThePublicFormsListNamesScreensAndReasonsToThoseWhoMayViewTheApp(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.team, s.carol.id)
	good := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	bad := s.createApp(s.bob.cookie, s.one, s.team, "Not a form", formDefinition("form", map[string]any{"name": map[string]any{"path": "/draft/name"}}), true)
	draft := s.createApp(s.bob.cookie, s.one, s.team, "Draft", formDefinition("form", goodContext()), false)
	offline := s.createApp(s.bob.cookie, s.one, s.team, "Offline", formDefinition("form", goodContext()), true)
	s.patchApp(s.bob.cookie, s.one, s.team, &offline, map[string]any{"archived": true})
	hidden := s.createApp(s.bob.cookie, s.one, s.team, "Hidden", formDefinition("form", goodContext()), true)
	s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'builder')`, hidden.id, s.bob.id)

	code, body := s.publicForms(s.carol.cookie, s.team, good)
	if code != http.StatusOK || strings.Join(stringList(body["screens"]), ",") != "form" || len(body["problems"].(map[string]any)) != 0 {
		t.Fatalf("a good form: %d %v", code, body)
	}
	code, body = s.publicForms(s.carol.cookie, s.team, bad)
	if code != http.StatusOK || len(stringList(body["screens"])) != 0 || body["problems"].(map[string]any)["form"] != "button_context" {
		t.Fatalf("a screen that is not a form: %d %v", code, body)
	}
	raw, _ := json.Marshal(body)
	for _, leak := range []string{"secret", "Not a form", "name", "Team"} {
		if strings.Contains(string(raw), leak) {
			t.Errorf("the list says %q: %s", leak, raw)
		}
	}
	for name, app := range map[string]formApp{"an unpublished app": draft, "an offline app": offline} {
		code, body := s.publicForms(s.carol.cookie, s.team, app)
		if code != http.StatusOK || len(stringList(body["screens"])) != 0 || len(body["problems"].(map[string]any)) != 0 {
			t.Errorf("%s: %d %v", name, code, body)
		}
	}

	s.patchApp(s.bob.cookie, s.one, s.team, &good, map[string]any{"definition": formDefinition("form", map[string]any{"name": map[string]any{"path": "/draft/name"}})})
	if code, body := s.publicForms(s.bob.cookie, s.team, good); code != http.StatusOK || len(stringList(body["screens"])) != 1 {
		t.Errorf("a draft change shows before it is published: %d %v", code, body)
	}

	missing := s.browser
	codeHidden, bodyHidden := s.publicForms(s.carol.cookie, s.team, hidden)
	codeGone, bodyGone := s.publicForms(s.carol.cookie, s.team, formApp{id: 99999})
	if codeHidden != http.StatusNotFound || codeGone != http.StatusNotFound || bodyHidden["code"] != bodyGone["code"] || bodyHidden["error"] != bodyGone["error"] {
		t.Errorf("an app the caller can't view: %d %v, an absent app: %d %v", codeHidden, bodyHidden, codeGone, bodyGone)
	}
	if code, _ := s.publicForms(s.bob.cookie, s.secret, good); code != http.StatusNotFound {
		t.Errorf("an app of another space through a space bob isn't in: %d", code)
	}
	if code, _ := missing("", http.MethodGet, s.appsAt(s.one, s.team, fmt.Sprintf("/%d/public-forms", good.id)), nil); code != http.StatusUnauthorized {
		t.Errorf("signed out: %d", code)
	}
}

func TestAFormOfAnAppTheCallerCannotViewIsHiddenFromEveryListAndDirectRoute(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'editor')`, s.team, s.carol.id)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Hidden leads", formDefinition("form", goodContext()), true)
	s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'builder'), (?, ?, 'publisher')`, app.id, s.bob.id, app.id, s.bob.id)

	if code, body := s.publishForm(s.carol.cookie, s.one, s.team, app, "form", "Hidden form", nil); code != http.StatusNotFound || body["code"] != "publication_not_found" {
		t.Fatalf("a writer without a role on the app publishes: %d %v", code, body)
	}
	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
	if rec := s.read(p.token); rec.Code != http.StatusOK {
		t.Fatalf("read form = %d", rec.Code)
	}
	doc := s.createApp(s.bob.cookie, s.one, s.team, "Open", formDefinition("form", goodContext()), true)
	open := s.mustPublishForm(s.bob.cookie, s.one, s.team, doc, nil)

	listed := func(cookie string) map[int64]map[string]any {
		code, body := s.browser(cookie, http.MethodGet, s.publications(s.one, s.team, ""), nil)
		if code != http.StatusOK {
			t.Fatalf("list = %d %v", code, body)
		}
		out := map[int64]map[string]any{}
		for _, row := range body["publications"].([]any) {
			out[id(row.(map[string]any)["id"])] = row.(map[string]any)
		}
		return out
	}
	if rows := listed(s.bob.cookie); rows[p.id] == nil || rows[open.id] == nil {
		t.Errorf("the publisher's list lost a form: %v", rows)
	}
	carols := listed(s.carol.cookie)
	if carols[p.id] != nil || carols[open.id] == nil {
		t.Errorf("a writer without the app sees %v", carols)
	}

	code, body := s.browser(s.alice.cookie, http.MethodGet, fmt.Sprintf("/api/workspaces/%d/publications", s.one), nil)
	if code != http.StatusOK {
		t.Fatalf("workspace list = %d %v", code, body)
	}
	found := false
	for _, row := range body["publications"].([]any) {
		row := row.(map[string]any)
		if id(row["id"]) == p.id {
			found = true
			if row["subject"] != "" || row["title"] != "" || row["token_hint"] != "" || row["last_opened_at"] != nil {
				t.Errorf("an admin without the app sees the form's details: %v", row)
			}
		}
		if id(row["id"]) == open.id && row["title"] != "Contact us" {
			t.Errorf("a form the admin may view was redacted: %v", row)
		}
	}
	if !found {
		t.Errorf("the admin can't see a link exists: %v", body)
	}

	direct := s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id))
	if code, body := s.browser(s.bob.cookie, http.MethodGet, direct, nil); code != http.StatusOK || !strings.Contains(fmt.Sprint(body["url"]), p.token) {
		t.Errorf("the publisher reads the link: %d %v", code, body)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, direct, nil); code != http.StatusNotFound {
		t.Errorf("a writer without the app reads the link: %d", code)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodPatch, direct, map[string]any{"access": "team"}); code != http.StatusNotFound && code != http.StatusForbidden {
		t.Errorf("a writer without the app changes the audience: %d", code)
	}
	if code, _ := s.browser(s.alice.cookie, http.MethodPatch, direct, map[string]any{"access": "team"}); code == http.StatusNoContent {
		t.Errorf("an admin outside the space and the app changes the audience")
	}
	if rec := s.read(p.token); rec.Code != http.StatusOK {
		t.Errorf("the link was changed: %d", rec.Code)
	}

	s.exec(`DELETE FROM app_roles WHERE app_id = ? AND role = 'publisher'`, app.id)
	if code, _ := s.browser(s.bob.cookie, http.MethodGet, direct, nil); code != http.StatusNotFound {
		t.Errorf("a publisher who lost the publish role reads the link: %d", code)
	}
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, direct, map[string]any{"access": "team"}); code != http.StatusNotFound {
		t.Errorf("a publisher who lost the publish role changes the audience: %d", code)
	}
	s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, ?, 'publisher')`, app.id, s.bob.id)
	if code, _ := s.browser(s.bob.cookie, http.MethodPatch, direct, map[string]any{"access": "team"}); code != http.StatusNoContent {
		t.Errorf("the publisher with the role changes the audience: %d", code)
	}

	if code, body := s.browser(s.carol.cookie, http.MethodDelete, direct, nil); code != http.StatusNoContent {
		t.Errorf("a space writer can't withdraw a link whose app they can't see: %d %v", code, body)
	}
}

func TestASubmissionMustCarryTheReleaseTheFormShowed(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)

	view := decode(s.read(p.token))["form"].(map[string]any)
	if view["root"] != "layout" || id(view["revision"]) < 1 {
		t.Fatalf("the form says %v", view)
	}
	shown := view["revision"]
	for name, body := range map[string]map[string]any{
		"no revision":    {"values": map[string]any{"name": "Ann"}},
		"a wrong number": {"revision": id(shown) + 7, "values": map[string]any{"name": "Ann"}},
	} {
		s.refusedWith(s.request(http.MethodPost, "/api/public/p/"+p.token+"/submit", body, freshClient), http.StatusConflict, "publication_form_changed")
		if s.rows(app) != 0 {
			t.Errorf("%s: a record was stored", name)
		}
	}
	changed := formDefinition("form", goodContext())
	changed["collection"].(map[string]any)["fields"] = append(changed["collection"].(map[string]any)["fields"].([]any), map[string]any{"name": "phone", "type": "string"})
	s.patchApp(s.bob.cookie, s.one, s.team, &app, map[string]any{"definition": changed})
	s.createReleaseOf(app)
	if rec := s.submit(p.token, map[string]any{"revision": shown, "values": map[string]any{"name": "Ann"}}); rec.Code != http.StatusConflict || s.rows(app) != 0 {
		t.Errorf("a submission for the earlier release: %d %s, rows %d", rec.Code, rec.Body, s.rows(app))
	}
	now := decode(s.read(p.token))["form"].(map[string]any)["revision"]
	if rec := s.submit(p.token, map[string]any{"revision": now, "values": map[string]any{"name": "Ann"}}); rec.Code != http.StatusCreated || s.rows(app) != 1 {
		t.Errorf("a submission for the current release: %d %s", rec.Code, rec.Body)
	}
	if rec := s.submit(p.token, map[string]any{"revision": 0, "values": map[string]any{"name": "Bot"}, "website": "x"}); rec.Code != http.StatusCreated {
		t.Errorf("a filled honeypot with no revision: %d", rec.Code)
	}
}

func (s *stack) createReleaseOf(app formApp) {
	s.t.Helper()
	code, body := s.browser(s.bob.cookie, http.MethodGet, s.appsAt(s.one, s.team, fmt.Sprintf("/%d", app.id)), nil)
	if code != http.StatusOK {
		s.t.Fatalf("get app = %d %v", code, body)
	}
	code, body = s.browser(s.bob.cookie, http.MethodPost, s.appsAt(s.one, s.team, fmt.Sprintf("/%d/publish", app.id)), map[string]any{"version": id(body["version"]), "acknowledge": []any{}})
	if code != http.StatusOK {
		s.t.Fatalf("publish app = %d %v", code, body)
	}
}
