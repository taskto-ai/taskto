package auth

import (
	"fmt"
	"maps"
	"net/http"
	"net/http/httptest"
	"reflect"
	"testing"

	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/audit"
)

func TestEveryChoiceOfAnAssistantWidensIt(t *testing.T) {
	held := AssistantGrant{Open: "blocked"}
	kind := reflect.TypeFor[AssistantGrant]()
	for i := range kind.NumField() {
		field := kind.Field(i)
		wider := held
		value := reflect.ValueOf(&wider).Elem().Field(i)
		widest, known := map[string]string{"CLI": "ask", "Open": "automatic", "Host": ""}[field.Name]
		switch {
		case field.Type.Kind() == reflect.Bool:
			value.SetBool(true)
		case field.Type.Kind() == reflect.String && known && widest != "":
			value.SetString(widest)
		case known:
			continue
		default:
			t.Fatalf("%s is a %s this test doesn't know: say what widens it", field.Name, field.Type)
		}
		if !wider.widens(&held) {
			t.Errorf("widening %s asks for no password", field.Name)
		}
		if held.widens(&wider) {
			t.Errorf("narrowing %s asks for a password", field.Name)
		}
	}
	opens := []string{"blocked", "ask", "automatic"}
	for i, from := range opens {
		for j, to := range opens {
			if got := (&AssistantGrant{Open: to}).widens(&AssistantGrant{Open: from}); got != (j > i) {
				t.Errorf("open %s to %s widens = %v", from, to, got)
			}
		}
	}
}

type heldToken struct {
	e    *env
	c    *client
	path string
	id   int64
}

func (e *env) tokenToChange(c *client, ws int64, req map[string]any) heldToken {
	e.t.Helper()
	req["name"] = "held"
	rec := c.do(http.MethodPost, e.tokensPath(ws), req)
	expect(e.t, rec, http.StatusCreated)
	id := decode[TokenCreated](e.t, rec).ID
	return heldToken{e: e, c: c, id: id, path: fmt.Sprintf("%s/%d", e.tokensPath(ws), id)}
}

func (h heldToken) change(req map[string]any) *httptest.ResponseRecorder {
	h.e.t.Helper()
	var revision string
	if err := h.e.db.QueryRow(`SELECT scope_revision FROM access_tokens WHERE id = ?`, h.id).Scan(&revision); err != nil {
		h.e.t.Fatal(err)
	}
	body := map[string]any{"read_conversations": false, "scope_revision": revision}
	maps.Copy(body, req)
	return h.c.do(http.MethodPatch, h.path, body)
}

func wantRefusal(t *testing.T, what string, rec *httptest.ResponseRecorder, status int, code apierr.Code) {
	t.Helper()
	if got := decode[struct {
		Code apierr.Code `json:"code"`
	}](t, rec).Code; rec.Code != status || got != code {
		t.Errorf("%s: %d %s, want %d %s", what, rec.Code, got, status, code)
	}
}

func TestWideningATokenAsksForThePasswordAndNarrowingDoesNot(t *testing.T) {
	assistant := func(open string, more ...string) map[string]any {
		grant := map[string]any{"open": open}
		for _, m := range more {
			grant[m] = true
		}
		return map[string]any{"assistant": grant}
	}
	for name, c := range map[string]struct{ made, wider, narrower map[string]any }{
		"conversations": {map[string]any{}, map[string]any{"read_conversations": true}, map[string]any{}},
		"file tools":    {map[string]any{"file_tools": false}, map[string]any{"file_tools": true}, map[string]any{"file_tools": false}},
		"app control":   {map[string]any{}, map[string]any{"app_control": true}, map[string]any{"app_control": false}},
		"an assistant":  {assistant("ask"), assistant("ask", "boards"), assistant("blocked")},
		"coding CLIs":   {assistant("ask"), map[string]any{"assistant": map[string]any{"open": "ask", "cli": "ask"}}, assistant("ask")},
		"to an assistant": {map[string]any{}, assistant("ask"),
			assistant("blocked", "boards", "apps", "write_docs")},
	} {
		t.Run(name, func(t *testing.T) {
			e := newEnv(t, Options{})
			owner, ws := e.setup()
			h := e.tokenToChange(owner, ws, c.made)
			scope := func() string {
				var s string
				if err := e.db.QueryRow(`SELECT scope_revision FROM access_tokens WHERE id = ?`, h.id).Scan(&s); err != nil {
					t.Fatal(err)
				}
				return s
			}
			before := scope()
			wantRefusal(t, "with no password", h.change(c.wider), http.StatusForbidden, apierr.CodeAccessReauth)
			wrong := maps.Clone(c.wider)
			wrong["password"] = "not the password"
			if rec := h.change(wrong); rec.Code < 400 {
				t.Errorf("a wrong password: %d", rec.Code)
			}
			if scope() != before || len(e.events(audit.AccessTokenScopeChanged)) != 0 {
				t.Fatal("a refused change was made or recorded")
			}
			right := maps.Clone(c.wider)
			right["password"] = ownerPassword
			expect(t, h.change(right), http.StatusNoContent)
			if scope() == before || len(e.events(audit.AccessTokenScopeChanged)) != 1 {
				t.Fatal("the proved change wasn't made or recorded")
			}
			if name == "to an assistant" {
				h = e.tokenToChange(owner, ws, map[string]any{})
			}
			expect(t, h.change(c.narrower), http.StatusNoContent)
		})
	}
}

func TestAChangeThatChangesNothingIsNotRecorded(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	grant := map[string]any{"open": "ask", "boards": true}
	for name, c := range map[string]struct{ made, same map[string]any }{
		"a token":         {map[string]any{"app_control": true}, map[string]any{"app_control": true, "file_tools": true}},
		"nothing but the": {map[string]any{}, map[string]any{}},
		"an assistant":    {map[string]any{"assistant": grant}, map[string]any{"assistant": grant}},
	} {
		h := e.tokenToChange(owner, ws, c.made)
		revision := func() string {
			var s string
			if err := e.db.QueryRow(`SELECT scope_revision FROM access_tokens WHERE id = ?`, h.id).Scan(&s); err != nil {
				t.Fatal(err)
			}
			return s
		}
		before := revision()
		expect(t, h.change(c.same), http.StatusNoContent)
		if revision() != before {
			t.Errorf("%s: a change that changes nothing is a new revision", name)
		}
		if n := len(e.events(audit.AccessTokenScopeChanged)); n != 0 {
			t.Fatalf("%s: %d events of a change that changes nothing", name, n)
		}
		expect(t, h.change(map[string]any{"scope_revision": "another"}), http.StatusNotFound)
	}
}

func TestAnAccountWithNoPasswordNarrowsButDoesNotWiden(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	h := e.tokenToChange(owner, ws, map[string]any{})
	e.run(`UPDATE users SET password_hash = ''`)
	wantRefusal(t, "widening", h.change(map[string]any{"app_control": true}), http.StatusForbidden, apierr.CodeReauthUnavailable)
	expect(t, h.change(map[string]any{"file_tools": false}), http.StatusNoContent)
}

func TestWideningAnotherPersonsTokenIsNotFoundWithTheirOwnPassword(t *testing.T) {
	e := newEnv(t, Options{})
	owner, ws := e.setup()
	alice, _ := e.join(e.invite(owner, ws, "alice@example.com", RoleMember), "Alice")
	h := e.tokenToChange(owner, ws, map[string]any{})
	h.c = alice
	if rec := h.change(map[string]any{"app_control": true, "password": otherPassword}); rec.Code != http.StatusNotFound {
		t.Errorf("status = %d, want 404", rec.Code)
	}
}
