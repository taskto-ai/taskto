package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
)

type noLogins struct{}

func (noLogins) EndAgentBrowserLogins(context.Context, int64, []string) (int, error) { return 0, nil }

var actingCalls = map[string]string{
	"browser_open": `{"url":"https://example.com"}`, "browser_navigate": `{"tab":"T1","url":"https://example.com"}`,
	"browser_snapshot": `{"tab":"T1"}`, "browser_click": `{"tab":"T1","ref":"e1"}`,
	"browser_type": `{"tab":"T1","ref":"e1","text":"a"}`, "browser_press": `{"tab":"T1","key":"Enter"}`,
	"browser_close": `{"tab":"T1"}`, "browser_help": `{"tab":"T1","reason":"login","message":"sign in"}`,
}

func loginOf(t *testing.T, c *client) string {
	t.Helper()
	login, ok := browser.LoginOf(c.cookie.Name, c.cookie.Value)
	if !ok {
		t.Fatalf("the server's session cookie %q isn't one the browser reports", c.cookie.Name)
	}
	return login
}

func TestEveryActingToolEndsTheBrowsersOwnLoginBeforeItActs(t *testing.T) {
	for tool, args := range actingCalls {
		e := newEnv(t, newFake(), nil)
		owner, _ := e.setup()
		e.b.logins = []string{loginOf(t, owner)}
		_, err := e.svc.Call(t.Context(), 1, owner.id, 1, tool, json.RawMessage(args))
		if refusalCode(err) != apierr.CodeBrowserOwnLogin || len(e.b.actions) != 0 {
			t.Errorf("%s: %v after %d actions, want a refusal before any", tool, err, len(e.b.actions))
		}
		if rec := owner.do(http.MethodGet, "/api/me", nil); rec.Code != http.StatusUnauthorized {
			t.Errorf("%s: the login still works: %d", tool, rec.Code)
		}
		if _, err := e.svc.Call(t.Context(), 1, owner.id, 1, tool, json.RawMessage(args)); err != nil || len(e.b.actions) != 1 {
			t.Errorf("%s: the next call: %v after %d actions", tool, err, len(e.b.actions))
		}
	}
}

func TestALoginOfAnotherServerIsLeftAlone(t *testing.T) {
	e := newEnv(t, newFake(), nil)
	owner, _ := e.setup()
	e.b.logins = []string{strings.Repeat("ab", 32)}
	if _, err := e.svc.Call(t.Context(), 1, owner.id, 1, "browser_click", json.RawMessage(actingCalls["browser_click"])); err != nil || len(e.b.actions) != 1 {
		t.Fatalf("%v after %d actions", err, len(e.b.actions))
	}
	if rec := owner.do(http.MethodGet, "/api/me", nil); rec.Code != http.StatusOK {
		t.Fatalf("the owner's own login ended: %d", rec.Code)
	}
}

func TestTheTestingBrowserIsLookedAtTooAndTheTabsAreNot(t *testing.T) {
	e := newEnv(t, newFake(), nil)
	owner, _ := e.setup()
	for _, call := range [][2]string{{"browser_tabs", `{}`}, {"browser_open", `{"browser":"testing","url":"https://example.com"}`}} {
		if _, err := e.svc.Call(t.Context(), 1, owner.id, 1, call[0], json.RawMessage(call[1])); err != nil {
			t.Fatal(err)
		}
	}
	if len(e.b.looked) != 1 || e.b.looked[0] != browser.Testing {
		t.Fatalf("looked for logins in %v", e.b.looked)
	}
}

func TestNothingActsWhenTheLoginsCannotBeRead(t *testing.T) {
	for name, c := range map[string]struct {
		arrange func(e *env)
		code    apierr.Code
	}{
		"the browser fails":     {func(e *env) { e.b.loginsErr = errors.New("no cookies") }, ""},
		"an old worker":         {func(e *env) { e.b.loginsErr = &browser.BadAction{} }, apierr.CodeCLIWorkerNotReady},
		"no way to end a login": {func(e *env) { e.svc.logins = nil }, ""},
		"the database is gone":  {func(e *env) { e.b.logins = []string{"x"}; _ = e.db.Close() }, ""},
	} {
		e := newEnv(t, newFake(), nil)
		owner, _ := e.setup()
		c.arrange(e)
		_, err := e.svc.Call(t.Context(), 1, owner.id, 1, "browser_click", json.RawMessage(actingCalls["browser_click"]))
		if err == nil || refusalCode(err) != c.code || len(e.b.actions) != 0 {
			t.Errorf("%s: %v (%q) after %d actions", name, err, refusalCode(err), len(e.b.actions))
		}
	}
}

func TestAComputerThatCannotReportLoginsIsAskedToUpdate(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.loginsErr = &browser.BadAction{}
	_, err := d.call("browser_click", actingCalls["browser_click"])
	if refusalCode(err) != apierr.CodeBrowserNodeOutdated || d.comp.did.Load() != 0 {
		t.Fatalf("%v after %d actions", err, d.comp.did.Load())
	}
	d.comp.loginsErr, d.comp.logins = nil, []string{loginOf(t, d.owner)}
	if _, err = d.call("browser_click", actingCalls["browser_click"]); refusalCode(err) != apierr.CodeBrowserOwnLogin || d.comp.did.Load() != 0 {
		t.Fatalf("a signed-in browser on a computer: %v after %d actions", err, d.comp.did.Load())
	}
	d.serverQuiet(t)
}

func TestTheServersOwnAddressIsRefusedInPlainWords(t *testing.T) {
	d := newDispatchEnv(t)
	d.comp.doErr = browser.ErrOwnServer
	_, err := d.call("browser_open", `{"url":"https://example.com"}`)
	var r *agenttools.Refusal
	if !errors.As(err, &r) || r.Code != apierr.CodeBrowserOwnServer || r.Message != ownServerNote {
		t.Fatalf("%v", err)
	}
}
