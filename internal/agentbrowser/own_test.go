package agentbrowser

import (
	"context"
	"encoding/json"
	"errors"
	"net/http"
	"os"
	"os/exec"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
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
		"an old worker":         {func(e *env) { e.b.loginsErr = &browser.BadAction{} }, apierr.CodeBrowserWorkerOutdated},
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

type countingHost struct {
	browser.Host
	starts int
}

func (h *countingHost) Bin(p browser.Program) string { return "/usr/bin/" + string(p) }

func (h *countingHost) Clean(cliowner.Account) error { return nil }

func (h *countingHost) Start(cliowner.Account, browser.ProcSpec, []*os.File) (*exec.Cmd, error) {
	h.starts++
	return nil, errors.New("no browser here")
}

func TestTheServersOwnAddressStartsNoBrowser(t *testing.T) {
	h := &countingHost{}
	m := browser.NewManager(browser.Config{Host: h})
	t.Cleanup(m.Close)
	m.SetOwn(browser.PublicAddress("https://tasks.example.com"))
	s := New(m, nil, testAccount)
	s.logins = noLogins{}
	for _, kind := range []string{"personal", "testing"} {
		for tool, args := range map[string]string{
			"browser_open":     `{"browser":"` + kind + `","url":"https://tasks.example.com/settings"}`,
			"browser_navigate": `{"browser":"` + kind + `","tab":"T1","url":"http://tasks.example.com"}`,
		} {
			if _, err := s.Call(t.Context(), 1, 7, 1, tool, json.RawMessage(args)); refusalCode(err) != apierr.CodeBrowserOwnServer || h.starts != 0 {
				t.Errorf("%s, %s: %v after %d starts", tool, kind, err, h.starts)
			}
		}
	}
	if _, err := s.Call(t.Context(), 1, 7, 1, "browser_open", json.RawMessage(`{"browser":"testing","url":"https://example.com"}`)); err == nil || h.starts == 0 {
		t.Fatalf("another address: %v after %d starts", err, h.starts)
	}
}
