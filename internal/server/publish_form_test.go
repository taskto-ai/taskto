package server

import (
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"sync"
	"sync/atomic"
	"testing"
)

type formApp struct {
	id      int64
	version int64
}

func formDefinition(screen string, context map[string]any) map[string]any {
	return map[string]any{
		"collection": map[string]any{"fields": []any{
			map[string]any{"name": "name", "type": "string", "required": true, "max_length": 100},
			map[string]any{"name": "message", "type": "string", "max_length": 500},
			map[string]any{"name": "secret", "type": "string"},
		}},
		"actions": map[string]any{"save": map[string]any{"kind": "insert"}},
		"entry":   screen,
		"screens": []any{map[string]any{"name": screen, "root": "layout", "components": []any{
			map[string]any{"id": "layout", "component": "Column", "children": []any{"name", "message", "submit", "label"}},
			map[string]any{"id": "name", "component": "TextField", "label": "Your name", "value": map[string]any{"path": "/draft/name"}},
			map[string]any{"id": "message", "component": "TextField", "label": "Message", "value": map[string]any{"path": "/draft/message"}},
			map[string]any{"id": "label", "component": "Text", "text": "Send"},
			map[string]any{"id": "submit", "component": "Button", "child": "label", "action": map[string]any{"event": map[string]any{"name": "save", "context": context}}},
		}}},
	}
}

func goodContext() map[string]any {
	return map[string]any{"name": map[string]any{"path": "/draft/name"}, "message": map[string]any{"path": "/draft/message"}}
}

func (s *stack) appsAt(ws, space int64, tail string) string {
	return fmt.Sprintf("/api/workspaces/%d/spaces/%d/apps%s", ws, space, tail)
}

func (s *stack) createApp(cookie string, ws, space int64, name string, def map[string]any, publish bool) formApp {
	s.t.Helper()
	code, body := s.browser(cookie, http.MethodPost, s.appsAt(ws, space, ""), map[string]any{"name": name, "definition": def})
	if code != http.StatusCreated {
		s.t.Fatalf("create app = %d %v", code, body)
	}
	app := formApp{id: id(body["id"]), version: id(body["version"])}
	if publish {
		code, body := s.browser(cookie, http.MethodPost, s.appsAt(ws, space, fmt.Sprintf("/%d/publish", app.id)), map[string]any{"version": app.version, "acknowledge": []any{}})
		if code != http.StatusOK {
			s.t.Fatalf("publish app = %d %v", code, body)
		}
		app.version = id(body["version"])
	}
	return app
}

func (s *stack) patchApp(cookie string, ws, space int64, app *formApp, change map[string]any) {
	s.t.Helper()
	change["version"] = app.version
	code, body := s.browser(cookie, http.MethodPatch, s.appsAt(ws, space, fmt.Sprintf("/%d", app.id)), change)
	if code != http.StatusOK {
		s.t.Fatalf("patch app = %d %v", code, body)
	}
	app.version = id(body["version"])
}

func (s *stack) publishForm(cookie string, ws, space int64, app formApp, screen, title string, extra map[string]any) (int, map[string]any) {
	s.t.Helper()
	body := map[string]any{"kind": "app_form", "subject": fmt.Sprintf("%d:%s", app.id, screen), "title": title}
	for k, v := range extra {
		body[k] = v
	}
	return s.browser(cookie, http.MethodPost, s.publications(ws, space, ""), body)
}

func (s *stack) mustPublishForm(cookie string, ws, space int64, app formApp, extra map[string]any) published {
	s.t.Helper()
	code, body := s.publishForm(cookie, ws, space, app, "form", "Contact us", extra)
	if code != http.StatusCreated {
		s.t.Fatalf("publish form = %d %v", code, body)
	}
	url := body["url"].(string)
	formTokenApp.Store(url[strings.LastIndex(url, "/")+1:], app.id)
	return published{id: id(body["publication"].(map[string]any)["id"]), url: url, token: url[strings.LastIndex(url, "/")+1:]}
}

var clientCounter atomic.Int64

func freshClient(r *http.Request) {
	n := clientCounter.Add(1)
	r.RemoteAddr = fmt.Sprintf("198.51.%d.%d:4000", n/250, n%250+1)
}

var formTokenApp sync.Map

func (s *stack) withRevision(token string, body any) any {
	m, ok := body.(map[string]any)
	appID, known := formTokenApp.Load(token)
	if !ok || !known || m["revision"] != nil {
		return body
	}
	next := map[string]any{"revision": s.scalar(`SELECT COALESCE((SELECT live_release FROM apps WHERE id = ?), 0)`, appID)}
	for k, v := range m {
		next[k] = v
	}
	return next
}

func (s *stack) submit(token string, body any, with ...func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.request(http.MethodPost, "/api/public/p/"+token+"/submit", s.withRevision(token, body), append([]func(*http.Request){freshClient}, with...)...)
}

func (s *stack) submitFrom(token string, body any, from func(*http.Request)) *httptest.ResponseRecorder {
	s.t.Helper()
	return s.request(http.MethodPost, "/api/public/p/"+token+"/submit", s.withRevision(token, body), from)
}

func formAnswers(name, message string) map[string]any {
	return map[string]any{"values": map[string]any{"name": name, "message": message}}
}

func (s *stack) rows(app formApp) int64 {
	s.t.Helper()
	return s.scalar(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.id)
}

func (s *stack) auditRows() int64 { return s.scalar(`SELECT count(*) FROM audit_events`) }

func (s *stack) refusedWith(rec *httptest.ResponseRecorder, status int, code string) {
	s.t.Helper()
	if rec.Code != status || decode(rec)["code"] != code {
		s.t.Errorf("got %d %s, want %d %s", rec.Code, rec.Body, status, code)
	}
}

func TestAPublisherPublishesAFormAndOutsidersSubmitRecordsThroughTheLink(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads CRM", formDefinition("form", goodContext()), true)
	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)

	rec := s.read(p.token)
	page := decode(rec)
	if rec.Code != http.StatusOK || page["kind"] != "app_form" || page["title"] != "Contact us" {
		t.Fatalf("public read = %d %s", rec.Code, rec.Body)
	}
	form := page["form"].(map[string]any)
	var names []string
	for _, f := range form["fields"].([]any) {
		names = append(names, f.(map[string]any)["name"].(string))
	}
	if strings.Join(names, ",") != "message,name" || len(form["components"].([]any)) != 5 {
		t.Errorf("form = %v", form)
	}
	for _, leak := range []string{"secret", "Leads CRM", "Team", "Bob", "records", "roles"} {
		if strings.Contains(rec.Body.String(), leak) {
			t.Errorf("the public form says %q: %s", leak, rec.Body)
		}
	}
	for header, want := range map[string]string{"Cache-Control": "no-store", "X-Robots-Tag": "noindex, nofollow", "Referrer-Policy": "no-referrer"} {
		if got := rec.Header().Get(header); got != want {
			t.Errorf("%s = %q, want %q", header, got, want)
		}
	}
	if rec.Header().Get("Set-Cookie") != "" {
		t.Errorf("a public read sets %q", rec.Header().Get("Set-Cookie"))
	}

	events := s.auditRows()
	sub := s.submit(p.token, formAnswers("Ann", "Hello"))
	if sub.Code != http.StatusCreated || strings.TrimSpace(sub.Body.String()) != "{}" || sub.Header().Get("Cache-Control") != "no-store" || sub.Header().Get("Set-Cookie") != "" {
		t.Fatalf("submit = %d %s", sub.Code, sub.Body)
	}
	if s.rows(app) != 1 || s.auditRows() != events {
		t.Fatalf("rows %d, audit events %d -> %d", s.rows(app), events, s.auditRows())
	}
	var data string
	var by, system any
	var publication int64
	if err := s.db.QueryRow(`SELECT data, created_by, created_system, created_publication FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.id).Scan(&data, &by, &system, &publication); err != nil {
		t.Fatal(err)
	}
	if data != `{"message":"Hello","name":"Ann"}` || by != nil || system != nil || publication != p.id {
		t.Errorf("row = %s by %v system %v publication %d", data, by, system, publication)
	}
	var actor, actorPublication any
	if err := s.db.QueryRow(`SELECT actor, publication FROM record_history WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.id).Scan(&actor, &actorPublication); err != nil || actor != nil || actorPublication == nil {
		t.Errorf("history actor %v publication %v: %v", actor, actorPublication, err)
	}

	again := s.read(p.token)
	if again.Code != http.StatusOK || strings.Contains(again.Body.String(), "Ann") || strings.Contains(again.Body.String(), "Hello") {
		t.Errorf("a visitor sees a record: %s", again.Body)
	}
	for _, path := range []string{"/records", "/records/1", "/submissions", "/surface"} {
		if rec := s.request(http.MethodGet, "/api/public/p/"+p.token+path, nil); rec.Code != http.StatusNotFound {
			t.Errorf("GET %s through the link = %d", path, rec.Code)
		}
	}
}

func TestASubmissionThatIsNotTheFormsAnswerWritesNothing(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
	events := s.auditRows()

	for name, tc := range map[string]struct {
		body   any
		status int
		code   string
	}{
		"a field the form doesn't have":   {map[string]any{"values": map[string]any{"name": "A", "secret": "x"}}, http.StatusBadRequest, "publication_form_invalid"},
		"a field the app doesn't have":    {map[string]any{"values": map[string]any{"name": "A", "nothing": "x"}}, http.StatusBadRequest, "publication_form_invalid"},
		"a subject":                       {map[string]any{"subject": "999:form", "values": map[string]any{"name": "A"}}, http.StatusBadRequest, "invalid_json"},
		"a publication id":                {map[string]any{"publication": 1, "values": map[string]any{"name": "A"}}, http.StatusBadRequest, "invalid_json"},
		"a missing required field":        {map[string]any{"values": map[string]any{"message": "hi"}}, http.StatusBadRequest, "app_field_required"},
		"no values":                       {map[string]any{"values": map[string]any{}}, http.StatusBadRequest, ""},
		"a value of the wrong type":       {map[string]any{"values": map[string]any{"name": 5}}, http.StatusBadRequest, ""},
		"a value that is too long":        {map[string]any{"values": map[string]any{"name": strings.Repeat("a", 101)}}, http.StatusBadRequest, ""},
		"a body over 64 KiB":              {map[string]any{"values": map[string]any{"name": "A", "message": strings.Repeat("x", 70<<10)}}, http.StatusRequestEntityTooLarge, "publication_form_invalid"},
		"something that isn't a json map": {[]any{1}, http.StatusBadRequest, "invalid_json"},
	} {
		rec := s.submit(p.token, tc.body)
		if rec.Code != tc.status || (tc.code != "" && decode(rec)["code"] != tc.code) {
			t.Errorf("%s: %d %s, want %d %s", name, rec.Code, rec.Body, tc.status, tc.code)
		}
	}
	if s.rows(app) != 0 || s.auditRows() != events {
		t.Fatalf("a refused submission left %d rows, audit %d -> %d", s.rows(app), events, s.auditRows())
	}

	if rec := s.submit(p.token, map[string]any{"values": map[string]any{"name": "Bot"}, "website": "https://spam.example"}); rec.Code != http.StatusCreated || strings.TrimSpace(rec.Body.String()) != "{}" {
		t.Errorf("honeypot = %d %s", rec.Code, rec.Body)
	}
	if s.rows(app) != 0 {
		t.Errorf("a honeypot submission was stored")
	}
	s.refusedWith(s.submit("no-such-token", map[string]any{"values": map[string]any{"name": "Bot"}, "website": "x"}), http.StatusNotFound, "publication_not_found")
	if s.rows(app) != 0 {
		t.Errorf("a submission to a dead token was stored")
	}
	if rec := s.submit(p.token, formAnswers("Ann", "Hi")); rec.Code != http.StatusCreated || s.rows(app) != 1 {
		t.Fatalf("a good answer = %d %s, rows %d", rec.Code, rec.Body, s.rows(app))
	}
}

func TestAFormLinkAnswersNotFoundAndStoresNothingWhenWhatItRestsOnIsGone(t *testing.T) {
	type setup struct {
		s     *stack
		app   *formApp
		p     published
		space int64
	}
	for name, end := range map[string]func(x setup){
		"the link is withdrawn": func(x setup) {
			if code, body := x.s.browser(x.s.bob.cookie, http.MethodDelete, x.s.publications(x.s.one, x.s.team, fmt.Sprintf("/%d", x.p.id)), nil); code != http.StatusNoContent {
				x.s.t.Fatalf("withdraw = %d %v", code, body)
			}
		},
		"public links are turned off": func(x setup) { x.s.setPublicLinks(x.s.alice.cookie, x.s.one, "off") },
		"the space is archived": func(x setup) {
			x.s.exec(`UPDATE spaces SET archived_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, x.space)
		},
		"the publisher is made a viewer": func(x setup) {
			x.s.exec(`UPDATE space_members SET role = 'viewer' WHERE space_id = ? AND user_id = ?`, x.space, x.s.bob.id)
		},
		"the publisher leaves the space": func(x setup) {
			x.s.exec(`DELETE FROM space_members WHERE space_id = ? AND user_id = ?`, x.space, x.s.bob.id)
		},
		"the publisher is disabled": func(x setup) {
			x.s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, x.s.bob.id)
		},
		"the publisher loses the app's publish role": func(x setup) {
			x.s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, NULL, 'user')`, x.app.id)
		},
		"the app goes offline": func(x setup) {
			x.s.patchApp(x.s.bob.cookie, x.s.one, x.space, x.app, map[string]any{"archived": true})
		},
		"the app is deleted": func(x setup) { x.s.exec(`DELETE FROM apps WHERE id = ?`, x.app.id) },
		"a release without the screen goes live": func(x setup) {
			x.s.patchApp(x.s.bob.cookie, x.s.one, x.space, x.app, map[string]any{"definition": formDefinition("other", goodContext())})
			code, body := x.s.browser(x.s.bob.cookie, http.MethodPost, x.s.appsAt(x.s.one, x.space, fmt.Sprintf("/%d/publish", x.app.id)), map[string]any{"version": x.app.version, "acknowledge": []any{}})
			if code != http.StatusOK {
				x.s.t.Fatalf("republish = %d %v", code, body)
			}
		},
		"a release makes the screen no longer a form": func(x setup) {
			x.s.patchApp(x.s.bob.cookie, x.s.one, x.space, x.app, map[string]any{"definition": formDefinition("form", map[string]any{"name": map[string]any{"path": "/draft/name"}})})
			code, body := x.s.browser(x.s.bob.cookie, http.MethodPost, x.s.appsAt(x.s.one, x.space, fmt.Sprintf("/%d/publish", x.app.id)), map[string]any{"version": x.app.version, "acknowledge": []any{}})
			if code != http.StatusOK {
				x.s.t.Fatalf("republish = %d %v", code, body)
			}
		},
		"the space's generation is not the link's": func(x setup) {
			x.s.exec(`DROP TRIGGER IF EXISTS spaces_fixed_generation`)
			x.s.exec(`UPDATE spaces SET generation = generation + 1000 WHERE id = ?`, x.space)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
			p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
			if rec := s.submit(p.token, formAnswers("First", "ok")); rec.Code != http.StatusCreated {
				t.Fatalf("submit before = %d %s", rec.Code, rec.Body)
			}
			before := s.rows(app)
			end(setup{s, &app, p, s.team})
			events := s.auditRows()

			s.refusedWith(s.submit(p.token, formAnswers("Second", "no")), http.StatusNotFound, "publication_not_found")
			s.gone(p.token)
			if s.rows(app) > before {
				t.Errorf("a record was stored after the link ended")
			}
			if s.auditRows() != events {
				t.Errorf("a refused submission or read recorded an audit event")
			}
		})
	}

	t.Run("public links are turned back on", func(t *testing.T) {
		s := newPublishStack(t, publicOrigin)
		app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
		p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
		s.setPublicLinks(s.alice.cookie, s.one, "off")
		s.refusedWith(s.submit(p.token, formAnswers("A", "b")), http.StatusNotFound, "publication_not_found")
		s.setPublicLinks(s.alice.cookie, s.one, "on")
		if rec := s.submit(p.token, formAnswers("A", "b")); rec.Code != http.StatusCreated || s.rows(app) != 1 {
			t.Fatalf("submit = %d %s, rows %d", rec.Code, rec.Body, s.rows(app))
		}
	})

	t.Run("a disabled publisher ends a document link with a not found", func(t *testing.T) {
		s := newPublishStack(t, publicOrigin)
		s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
		p := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
		s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.bob.id)
		s.gone(p.token)
	})
}

func TestOnlyAnAppPublisherWhoCanWriteTheSpacePublishesAnEligibleScreenAsAForm(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.exec(`INSERT INTO space_members (space_id, user_id, role) VALUES (?, ?, 'viewer')`, s.team, s.carol.id)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	notAForm := s.createApp(s.bob.cookie, s.one, s.team, "Not a form", formDefinition("form", map[string]any{"name": map[string]any{"path": "/draft/name"}}), true)
	draft := s.createApp(s.bob.cookie, s.one, s.team, "Draft", formDefinition("form", goodContext()), false)
	offline := s.createApp(s.bob.cookie, s.one, s.team, "Offline", formDefinition("form", goodContext()), true)
	s.patchApp(s.bob.cookie, s.one, s.team, &offline, map[string]any{"archived": true})
	restricted := s.createApp(s.bob.cookie, s.one, s.team, "Restricted", formDefinition("form", goodContext()), true)
	s.exec(`INSERT INTO app_roles (app_id, user_id, role) VALUES (?, NULL, 'user')`, restricted.id)
	secretApp := s.createApp(s.carol.cookie, s.one, s.secret, "Secret app", formDefinition("form", goodContext()), true)

	type attempt struct {
		cookie     string
		space      int64
		app        formApp
		screen     string
		title      string
		extra      map[string]any
		status     int
		code       string
		rawSubject string
	}
	for name, tc := range map[string]attempt{
		"a viewer of the space":                    {cookie: s.carol.cookie, space: s.team, app: app, screen: "form", title: "T", status: http.StatusForbidden, code: "space_read_only"},
		"nobody signed in":                         {cookie: "", space: s.team, app: app, screen: "form", title: "T", status: http.StatusUnauthorized, code: "not_logged_in"},
		"a member without the space":               {cookie: s.bob.cookie, space: s.secret, app: secretApp, screen: "form", title: "T", status: http.StatusNotFound, code: "space_not_found"},
		"an app of another space":                  {cookie: s.bob.cookie, space: s.team, app: secretApp, screen: "form", title: "T", status: http.StatusNotFound, code: "publication_not_found"},
		"an app without the publish role":          {cookie: s.bob.cookie, space: s.team, app: restricted, screen: "form", title: "T", status: http.StatusForbidden, code: "app_forbidden"},
		"a screen that isn't a form":               {cookie: s.bob.cookie, space: s.team, app: notAForm, screen: "form", title: "T", status: http.StatusBadRequest, code: "publication_form_not_eligible"},
		"a screen the app doesn't have":            {cookie: s.bob.cookie, space: s.team, app: app, screen: "missing", title: "T", status: http.StatusBadRequest, code: "publication_form_not_eligible"},
		"an app that was never published":          {cookie: s.bob.cookie, space: s.team, app: draft, screen: "form", title: "T", status: http.StatusBadRequest, code: "publication_form_not_eligible"},
		"an app that is offline":                   {cookie: s.bob.cookie, space: s.team, app: offline, screen: "form", title: "T", status: http.StatusBadRequest, code: "publication_form_not_eligible"},
		"an app that doesn't exist":                {cookie: s.bob.cookie, space: s.team, app: formApp{id: 99999}, screen: "form", title: "T", status: http.StatusNotFound, code: "publication_not_found"},
		"a subject that isn't an app and a screen": {cookie: s.bob.cookie, space: s.team, rawSubject: "form", title: "T", status: http.StatusBadRequest, code: "publication_invalid"},
		"an app id written another way":            {cookie: s.bob.cookie, space: s.team, rawSubject: fmt.Sprintf("0%d:form", app.id), title: "T", status: http.StatusBadRequest, code: "publication_invalid"},
		"no title":                                 {cookie: s.bob.cookie, space: s.team, app: app, screen: "form", title: " ", status: http.StatusBadRequest, code: "publication_invalid"},
		"a password link without a password":       {cookie: s.bob.cookie, space: s.team, app: app, screen: "form", title: "T", extra: map[string]any{"access": "password"}, status: http.StatusBadRequest, code: "publication_invalid"},
	} {
		events := s.auditRows()
		var code int
		var body map[string]any
		if tc.rawSubject != "" {
			code, body = s.browser(tc.cookie, http.MethodPost, s.publications(s.one, tc.space, ""), map[string]any{"kind": "app_form", "subject": tc.rawSubject, "title": tc.title})
		} else {
			code, body = s.publishForm(tc.cookie, s.one, tc.space, tc.app, tc.screen, tc.title, tc.extra)
		}
		if code != tc.status || body["code"] != tc.code {
			t.Errorf("%s: %d %v, want %d %s", name, code, body, tc.status, tc.code)
		}
		if s.auditRows() != events {
			t.Errorf("%s: a refused publish recorded an event", name)
		}
	}
	if n := s.scalar(`SELECT count(*) FROM publications`); n != 0 {
		t.Fatalf("refused publishes left %d publications", n)
	}

	s.setPublicLinks(s.alice.cookie, s.one, "off")
	if code, body := s.publishForm(s.bob.cookie, s.one, s.team, app, "form", "T", nil); code != http.StatusForbidden || body["code"] != "publication_public_off" {
		t.Errorf("switch off: %d %v", code, body)
	}
	s.setPublicLinks(s.alice.cookie, s.one, "on")

	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
	if code, body := s.publishForm(s.bob.cookie, s.one, s.team, app, "form", "Again", nil); code != http.StatusConflict || body["code"] != "publication_exists" {
		t.Errorf("a second link for the form: %d %v", code, body)
	}
	if code, body := s.browser(s.bob.cookie, http.MethodPost, s.publications(s.one, s.team, fmt.Sprintf("/%d/update", p.id)), nil); code != http.StatusNotFound || body["code"] != "publication_not_found" {
		t.Errorf("update of a form link: %d %v", code, body)
	}
	if code, _ := s.browser(s.carol.cookie, http.MethodGet, s.publications(s.one, s.team, fmt.Sprintf("/%d", p.id)), nil); code < 400 {
		t.Errorf("a viewer reads the form's link: %d", code)
	}
	if n := s.scalar(`SELECT count(*) FROM audit_events WHERE action = 'publication_created'`); n != 1 {
		t.Errorf("publication_created events = %d", n)
	}
}

func TestEachFormLinkWritesOnlyToItsOwnApp(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	a := s.createApp(s.bob.cookie, s.one, s.team, "A", formDefinition("form", goodContext()), true)
	b := s.createApp(s.bob.cookie, s.one, s.team, "B", formDefinition("form", goodContext()), true)
	pa := s.mustPublishForm(s.bob.cookie, s.one, s.team, a, nil)
	pb := s.mustPublishForm(s.bob.cookie, s.one, s.team, b, nil)

	for i := 0; i < 2; i++ {
		if rec := s.submit(pa.token, formAnswers("To A", "x")); rec.Code != http.StatusCreated {
			t.Fatalf("submit A = %d %s", rec.Code, rec.Body)
		}
	}
	if rec := s.submit(pb.token, formAnswers("To B", "y")); rec.Code != http.StatusCreated {
		t.Fatalf("submit B = %d %s", rec.Code, rec.Body)
	}
	if s.rows(a) != 2 || s.rows(b) != 1 {
		t.Fatalf("rows A %d, B %d", s.rows(a), s.rows(b))
	}
	if n := s.scalar(`SELECT count(*) FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records') AND created_publication = ?`, b.id, pa.id); n != 0 {
		t.Errorf("link A wrote %d rows into B", n)
	}
}

func TestAPasswordOrWorkspaceFormChallengesBeforeAnythingIsWritten(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	locked := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, map[string]any{"access": "password", "password": "correct horse battery"})

	s.refusedWith(s.submit(locked.token, formAnswers("A", "b")), http.StatusUnauthorized, "publication_password_required")
	s.refusedWith(s.submit(locked.token, map[string]any{"values": map[string]any{}, "website": "http://x.example"}), http.StatusUnauthorized, "publication_password_required")
	wrong := s.request(http.MethodPost, "/api/public/p/"+locked.token+"/unlock", map[string]any{"password": "not the password"}, freshClient)
	if wrong.Code != http.StatusUnauthorized {
		t.Fatalf("wrong password = %d", wrong.Code)
	}
	unlock := s.request(http.MethodPost, "/api/public/p/"+locked.token+"/unlock", map[string]any{"password": "correct horse battery"}, freshClient)
	if unlock.Code != http.StatusNoContent || len(unlock.Result().Cookies()) != 1 {
		t.Fatalf("unlock = %d %s", unlock.Code, unlock.Body)
	}
	cookie := unlock.Result().Cookies()[0]
	if s.rows(app) != 0 {
		t.Fatalf("a locked form stored %d rows", s.rows(app))
	}
	if rec := s.submit(locked.token, formAnswers("A", "b"), func(r *http.Request) { r.AddCookie(cookie) }); rec.Code != http.StatusCreated || s.rows(app) != 1 {
		t.Fatalf("unlocked submit = %d %s, rows %d", rec.Code, rec.Body, s.rows(app))
	}

	team := s.createApp(s.bob.cookie, s.one, s.team, "Team form", formDefinition("form", goodContext()), true)
	inside := s.mustPublishForm(s.bob.cookie, s.one, s.team, team, map[string]any{"access": "team"})
	s.refusedWith(s.submit(inside.token, formAnswers("A", "b")), http.StatusUnauthorized, "publication_login_required")
	s.refusedWith(s.submit(inside.token, formAnswers("A", "b"), bearer("not-a-session")), http.StatusUnauthorized, "publication_login_required")
	s.refusedWith(s.submit(inside.token, map[string]any{"values": map[string]any{}, "website": "http://x.example"}), http.StatusUnauthorized, "publication_login_required")
	if s.rows(team) != 0 {
		t.Fatalf("a workspace form stored %d rows for a logged-out visitor", s.rows(team))
	}
	if rec := s.submit(inside.token, formAnswers("Carol", "b"), sameOrigin(s.carol.cookie)); rec.Code != http.StatusCreated || s.rows(team) != 1 {
		t.Fatalf("member submit = %d %s, rows %d", rec.Code, rec.Body, s.rows(team))
	}
	s.exec(`UPDATE users SET disabled_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now') WHERE id = ?`, s.carol.id)
	s.refusedWith(s.submit(inside.token, formAnswers("Carol", "again"), sameOrigin(s.carol.cookie)), http.StatusUnauthorized, "publication_login_required")
	if s.rows(team) != 1 {
		t.Errorf("a disabled member stored a record")
	}
	s.exec(`UPDATE users SET disabled_at = NULL WHERE id = ?`, s.carol.id)
	if rec := s.request(http.MethodPost, "/api/logout", nil, sameOrigin(s.carol.cookie)); rec.Code != http.StatusNoContent {
		t.Fatalf("logout = %d %s", rec.Code, rec.Body)
	}
	s.refusedWith(s.submit(inside.token, formAnswers("Carol", "after sign-out"), sameOrigin(s.carol.cookie)), http.StatusUnauthorized, "publication_login_required")
	if s.rows(team) != 1 {
		t.Errorf("a member whose session ended stored a record")
	}
}

func TestFormSubmissionsAreLimitedPerClientAndPerLinkAndPerDay(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)

	sameClient := func(r *http.Request) { r.RemoteAddr = "203.0.113.9:4000" }
	for i := 0; i < 10; i++ {
		if rec := s.submitFrom(p.token, formAnswers("N", "m"), sameClient); rec.Code != http.StatusCreated {
			t.Fatalf("submit %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	rec := s.submitFrom(p.token, formAnswers("N", "m"), sameClient)
	s.refusedWith(rec, http.StatusTooManyRequests, "publication_rate_limited")
	if rec.Header().Get("Retry-After") == "" || s.rows(app) != 10 {
		t.Errorf("Retry-After %q, rows %d", rec.Header().Get("Retry-After"), s.rows(app))
	}
	neighbour := func(r *http.Request) { r.RemoteAddr = "[2001:db8:1:2::7]:4000" }
	sameNetwork := func(r *http.Request) { r.RemoteAddr = "[2001:db8:1:2::8]:4000" }
	if rec := s.submitFrom(p.token, formAnswers("N", "m"), neighbour); rec.Code != http.StatusCreated {
		t.Fatalf("another client = %d %s", rec.Code, rec.Body)
	}
	for i := 0; i < 9; i++ {
		s.submitFrom(p.token, formAnswers("N", "m"), sameNetwork)
	}
	s.refusedWith(s.submitFrom(p.token, formAnswers("N", "m"), sameNetwork), http.StatusTooManyRequests, "publication_rate_limited")

	other := s.mustPublishForm(s.bob.cookie, s.one, s.team, s.createApp(s.bob.cookie, s.one, s.team, "Other", formDefinition("form", goodContext()), true), nil)
	for i := 0; i < 120; i++ {
		if rec := s.submit(other.token, map[string]any{"values": map[string]any{"name": "x"}, "website": "bot"}); rec.Code != http.StatusCreated {
			t.Fatalf("honeypot %d = %d %s", i, rec.Code, rec.Body)
		}
	}
	s.refusedWith(s.submit(other.token, formAnswers("N", "m")), http.StatusTooManyRequests, "publication_rate_limited")

	day := s.createApp(s.bob.cookie, s.one, s.team, "Daily", formDefinition("form", goodContext()), true)
	capped := s.mustPublishForm(s.bob.cookie, s.one, s.team, day, nil)
	s.exec(`WITH RECURSIVE n(i) AS (SELECT 1 UNION ALL SELECT i + 1 FROM n WHERE i < 500)
		INSERT INTO records (collection_id, data, declared, created_publication) SELECT c.id, '{"name":"x"}', c.version, ?2 FROM n, record_collections c WHERE c.app_id = ?1 AND c.name = 'records'`, day.id, capped.id)
	s.refusedWith(s.submit(capped.token, formAnswers("N", "m")), http.StatusTooManyRequests, "publication_form_limit")
	if s.rows(day) != 500 {
		t.Errorf("rows = %d", s.rows(day))
	}
	s.exec(`UPDATE records SET created_at = strftime('%Y-%m-%dT%H:%M:%fZ', 'now', '-2 days') WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, day.id)
	if rec := s.submit(capped.token, formAnswers("N", "m")); rec.Code != http.StatusCreated {
		t.Errorf("after a day: %d %s", rec.Code, rec.Body)
	}
}

func TestADocumentLinkTakesNoSubmissions(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	s.put(s.bob.cookie, s.one, s.team, "a.md", "text")
	doc := s.mustPublish(s.bob.cookie, s.one, s.team, "a.md")
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	events := s.auditRows()
	s.refusedWith(s.submit(doc.token, formAnswers("A", "b")), http.StatusNotFound, "publication_not_found")
	if s.rows(app) != 0 || s.auditRows() != events {
		t.Errorf("a document link took a submission: rows %d", s.rows(app))
	}
	if got := s.content(doc.token); got != "text" {
		t.Errorf("the document changed: %q", got)
	}
}

func TestAFormAnswerIsStoredAsTheAppsOwnActionsStoreIt(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
	p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)

	for name, values := range map[string]map[string]any{
		"a required field with only spaces": {"name": "   ", "message": "hi"},
		"a required field left empty":       {"name": "", "message": "hi"},
		"a required field null":             {"name": nil, "message": "hi"},
		"only empty answers":                {"message": ""},
	} {
		if rec := s.submit(p.token, map[string]any{"values": values}); rec.Code != http.StatusBadRequest {
			t.Errorf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
	if s.rows(app) != 0 {
		t.Fatalf("a blank answer was stored: %d rows", s.rows(app))
	}
	if rec := s.submit(p.token, map[string]any{"values": map[string]any{"name": "  Ann  ", "message": " "}}); rec.Code != http.StatusCreated {
		t.Fatalf("submit = %d %s", rec.Code, rec.Body)
	}
	var data string
	if err := s.db.QueryRow(`SELECT data FROM records WHERE collection_id = (SELECT id FROM record_collections WHERE app_id = ? AND name = 'records')`, app.id).Scan(&data); err != nil || data != `{"name":"Ann"}` {
		t.Errorf("stored %s, %v", data, err)
	}
}

func TestAFormThatLeavesOutARequiredFieldIsNotPublished(t *testing.T) {
	s := newPublishStack(t, publicOrigin)
	def := formDefinition("form", goodContext())
	def["collection"].(map[string]any)["fields"].([]any)[2].(map[string]any)["required"] = true
	app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", def, true)
	events, links := s.auditRows(), s.scalar(`SELECT count(*) FROM publications`)

	code, body := s.publishForm(s.bob.cookie, s.one, s.team, app, "form", "Contact us", nil)
	if code != http.StatusBadRequest || body["code"] != "publication_form_not_eligible" {
		t.Fatalf("publish = %d %v", code, body)
	}
	if s.auditRows() != events || s.scalar(`SELECT count(*) FROM publications`) != links {
		t.Errorf("a refused publish left a row")
	}
	if strings.Contains(fmt.Sprint(body), "secret") {
		t.Errorf("the refusal names the field: %v", body)
	}
}

func TestAFormLinkDoesNotReachAnAppThatCameAfterItsAppWasRemoved(t *testing.T) {
	for name, remove := range map[string]func(s *stack, app formApp){
		"the app is deleted": func(s *stack, app formApp) { s.exec(`DELETE FROM apps WHERE id = ?`, app.id) },
		"the app is moved to a space that is then deleted": func(s *stack, app formApp) {
			s.exec(`UPDATE apps SET space_id = ? WHERE id = ?`, s.secret, app.id)
			s.exec(`DELETE FROM spaces WHERE id = ?`, s.secret)
		},
	} {
		t.Run(name, func(t *testing.T) {
			s := newPublishStack(t, publicOrigin)
			app := s.createApp(s.bob.cookie, s.one, s.team, "Leads", formDefinition("form", goodContext()), true)
			p := s.mustPublishForm(s.bob.cookie, s.one, s.team, app, nil)
			remove(s, app)
			replacement := s.createApp(s.bob.cookie, s.one, s.team, "Replacement", formDefinition("form", goodContext()), true)
			if replacement.id <= app.id {
				t.Fatalf("the replacement app is %d and the removed one was %d", replacement.id, app.id)
			}
			s.refusedWith(s.submit(p.token, formAnswers("Ann", "hi")), http.StatusNotFound, "publication_not_found")
			s.refusedWith(s.read(p.token), http.StatusNotFound, "publication_not_found")
			if s.rows(replacement) != 0 {
				t.Errorf("the old link wrote %d rows to the replacement app", s.rows(replacement))
			}
			fresh := s.mustPublishForm(s.bob.cookie, s.one, s.team, replacement, nil)
			if rec := s.submit(fresh.token, formAnswers("Ann", "hi")); rec.Code != http.StatusCreated || s.rows(replacement) != 1 {
				t.Errorf("a new link to the replacement app = %d %s, rows %d", rec.Code, rec.Body, s.rows(replacement))
			}
		})
	}
}

func TestAWorkspaceFormRefusesAMemberWhoseSessionEndsAfterTheRequestWasAdmitted(t *testing.T) {
	signOut := func(s *stack) {
		if rec := s.request(http.MethodPost, "/api/logout", nil, sameOrigin(s.carol.cookie)); rec.Code != http.StatusNoContent {
			t.Errorf("logout = %d %s", rec.Code, rec.Body)
		}
	}
	setup := func() (*stack, published, formApp) {
		s := newPublishStack(t, publicOrigin)
		app := s.createApp(s.bob.cookie, s.one, s.team, "Team form", formDefinition("form", goodContext()), true)
		return s, s.mustPublishForm(s.bob.cookie, s.one, s.team, app, map[string]any{"access": "team"}), app
	}
	t.Run("submit", func(t *testing.T) {
		s, p, app := setup()
		s.hooks.BeforeBegin(s.once(func() { signOut(s) }))
		s.refusedWith(s.submit(p.token, formAnswers("Carol", "hi"), sameOrigin(s.carol.cookie)), http.StatusUnauthorized, "publication_login_required")
		if s.rows(app) != 0 {
			t.Errorf("a member whose session ended stored %d rows", s.rows(app))
		}
	})
	t.Run("read", func(t *testing.T) {
		s, p, _ := setup()
		s.hooks.BeforeQuery("p.revoked_at IS NULL AND p.created_by IS NOT NULL", s.once(func() { signOut(s) }))
		s.refusedWith(s.request(http.MethodGet, "/api/public/p/"+p.token, nil, freshClient, sameOrigin(s.carol.cookie)), http.StatusUnauthorized, "publication_login_required")
	})
}
