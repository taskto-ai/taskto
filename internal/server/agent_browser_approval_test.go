//go:build unix

package server

import (
	"bytes"
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"io"
	"net/http"
	"net/http/cookiejar"
	"net/url"
	"os"
	"path/filepath"
	"regexp"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/agentbrowser"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/browser"
	"taskto.ai/taskto/internal/cliowner"
)

const signInPage = `<!doctype html><title>page</title>
<button onclick="send('/api/login', {email: 'bob@example.com', password: '` + fakePassword + `'})">Sign in</button>
<button onclick="send(new URLSearchParams(location.search).get('answer'), {allow: true})">Allow</button>
<script>
async function send(path, body) {
  const res = await fetch(path, {method: 'POST', headers: {'Content-Type': 'application/json'}, body: JSON.stringify(body)})
  document.title = 'answered ' + res.status
}
</script>`

func withSignInPage(next http.Handler) http.Handler {
	return http.HandlerFunc(func(w http.ResponseWriter, r *http.Request) {
		if r.URL.Path != "/sign-in-page" {
			next.ServeHTTP(w, r)
			return
		}
		w.Header().Set("Content-Type", "text/html; charset=utf-8")
		_, _ = io.WriteString(w, signInPage)
	})
}

type jarBrowsers struct {
	browser.Browsers
	t    *testing.T
	jar  http.CookieJar
	page *url.URL
}

func (j *jarBrowsers) post(path string, body any) {
	j.t.Helper()
	raw, err := json.Marshal(body)
	if err != nil {
		j.t.Fatal(err)
	}
	req, err := http.NewRequestWithContext(context.Background(), http.MethodPost, j.page.ResolveReference(&url.URL{Path: path}).String(), bytes.NewReader(raw))
	if err != nil {
		j.t.Fatal(err)
	}
	req.Header.Set("Content-Type", "application/json")
	req.Header.Set("Sec-Fetch-Site", "same-origin")
	res, err := (&http.Client{Jar: j.jar}).Do(req)
	if err != nil {
		j.t.Fatal(err)
	}
	_ = res.Body.Close()
}

func (j *jarBrowsers) Do(_ context.Context, _ cliowner.Account, a browser.Action, _ ...browser.StartOption) (browser.Result, error) {
	switch a.Op {
	case browser.OpLogins:
		var res browser.Result
		if j.page != nil {
			for _, c := range j.jar.Cookies(j.page) {
				if login, ok := browser.LoginOf(c.Name, c.Value); ok {
					res.Logins = append(res.Logins, login)
				}
			}
		}
		return res, nil
	case browser.OpOpen:
		page, err := url.Parse(a.URL)
		if err != nil {
			return browser.Result{}, err
		}
		j.page = page
	case browser.OpSnapshot:
		return browser.Result{Snapshot: "[e1] button \"Sign in\"\n[e2] button \"Allow\""}, nil
	case browser.OpClick:
		if a.Ref == "e1" {
			j.post("/api/login", map[string]any{"email": "bob@example.com", "password": fakePassword})
		} else {
			j.post(j.page.Query().Get("answer"), map[string]any{"allow": true})
		}
	}
	return browser.Result{Tab: &browser.Tab{ID: "T1", URL: j.page.String(), Agent: true}}, nil
}

func (j *jarBrowsers) Stop(context.Context, cliowner.Account, browser.Kind) error { return nil }

func realPersonalBrowser(t *testing.T) browser.Browsers {
	t.Helper()
	if os.Getenv("TASKTO_BROWSER_IT") != "1" {
		t.Skip("a real browser test: set TASKTO_BROWSER_IT=1 to run it")
	}
	bins := browser.FindBins(os.Getenv("TASKTO_BROWSER_CHROMIUM"))
	if bins[browser.Chromium] == "" || bins[browser.Xvfb] == "" || bins[browser.X11vnc] == "" {
		t.Fatalf("TASKTO_BROWSER_IT=1 but the programs aren't all installed: %v", bins)
	}
	root, err := os.MkdirTemp("/tmp", "tt")
	if err != nil {
		t.Fatal(err)
	}
	host := &browser.LocalHost{Root: root, Bins: bins, Path: os.Getenv("PATH"),
		Home: func(cliowner.Account) (string, error) { return filepath.Join(root, "h"), nil }}
	m := browser.NewManager(browser.Config{Host: host, NoSandbox: os.Geteuid() == 0, StartTimeout: time.Minute})
	t.Cleanup(func() {
		m.Close()
		_ = os.RemoveAll(root)
	})
	return m
}

func anAccount(_ context.Context, user int64) (cliowner.Account, error) {
	return cliowner.Account{User: user, Identity: fmt.Sprintf("%032x", user)}, nil
}

func buttonRef(t *testing.T, snapshot, name string) string {
	t.Helper()
	m := regexp.MustCompile(`\[(e[0-9]+)\] button "` + name + `"`).FindStringSubmatch(snapshot)
	if m == nil {
		t.Fatalf("no button %q in:\n%s", name, snapshot)
	}
	return m[1]
}

func TestTheAgentsBrowserCannotAnswerTheAgentsQuestion(t *testing.T) {
	for name, newBrowser := range map[string]func(*testing.T) browser.Browsers{
		"a cookie jar": func(t *testing.T) browser.Browsers {
			jar, err := cookiejar.New(nil)
			if err != nil {
				t.Fatal(err)
			}
			return &jarBrowsers{t: t, jar: jar}
		},
		"a real Chromium": realPersonalBrowser,
	} {
		t.Run(name, func(t *testing.T) {
			ctx := context.Background()
			b := newBrowser(t)
			svc := agentbrowser.New(b, nil, anAccount)
			a := newApprovalStackWith(t, func(o *Options) { o.Browser = svc }, withSignInPage)
			conversation := a.chat(a.one, a.bob.id)
			row := a.ask(a.one, a.bob.id, conversation, "plan")
			page := strings.TrimSuffix(a.mcpURL, "/mcp") + "/sign-in-page?answer=" + url.QueryEscape(a.path(a.one, conversation, row))
			acct, _ := anAccount(ctx, a.bob.id)

			opened, err := b.Do(ctx, acct, browser.Action{Op: browser.OpOpen, Browser: browser.Personal, URL: page})
			if err != nil {
				t.Fatal(err)
			}
			seen, err := b.Do(ctx, acct, browser.Action{Op: browser.OpSnapshot, Browser: browser.Personal, Tab: opened.Tab.ID})
			if err != nil {
				t.Fatal(err)
			}
			if _, err := b.Do(ctx, acct, browser.Action{Op: browser.OpClick, Browser: browser.Personal, Tab: opened.Tab.ID, Ref: buttonRef(t, seen.Snapshot, "Sign in")}); err != nil {
				t.Fatal(err)
			}
			if err := b.Stop(ctx, acct, browser.Personal); err != nil {
				t.Fatal(err)
			}

			call := func(tool string, args map[string]any) (map[string]any, error) {
				raw, _ := json.Marshal(args)
				out, err := svc.Call(ctx, a.one, a.bob.id, conversation, tool, raw)
				if err != nil {
					return nil, err
				}
				return out.(map[string]any), nil
			}
			answer := func(signIn bool) error {
				out, err := call("browser_open", map[string]any{"url": page})
				if err != nil {
					return err
				}
				tab := out["tab"].(*browser.Tab).ID
				if out, err = call("browser_snapshot", map[string]any{"tab": tab}); err != nil {
					return err
				}
				if signIn {
					_, _ = call("browser_click", map[string]any{"tab": tab, "ref": buttonRef(t, out["snapshot"].(string), "Sign in")})
				}
				_, err = call("browser_click", map[string]any{"tab": tab, "ref": buttonRef(t, out["snapshot"].(string), "Allow")})
				return err
			}
			logins := `SELECT count(*) FROM sessions WHERE user_id = ?`
			before := a.scalar(logins, a.bob.id)
			err = answer(false)
			if got := a.state(row); got != "pending" {
				t.Fatalf("the agent's browser answered the agent's question: the row is %s", got)
			}
			var refused *agenttools.Refusal
			if !errors.As(err, &refused) || refused.Code != apierr.CodeBrowserOwnLogin {
				t.Fatalf("the first action of a signed-in browser = %v", err)
			}
			if after := a.scalar(logins, a.bob.id); after != before-1 {
				t.Fatalf("%d logins before and %d after, want only the browser's to end", before, after)
			}
			if n := a.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_browser_login_ended' AND actor_id = ? AND target_id = ?`, a.bob.id, a.bob.id); n != 1 {
				t.Fatalf("%d audit events, want 1", n)
			}
			if err := answer(false); err != nil {
				t.Fatalf("a browser with no login of this server can't go on: %v", err)
			}
			if got := a.state(row); got != "pending" {
				t.Fatalf("the ended login still answered the question: the row is %s", got)
			}
			if err := answer(true); err != nil && (!errors.As(err, &refused) || refused.Code != apierr.CodeBrowserOwnLogin) {
				t.Fatalf("a sign-in of the agent's own: %v", err)
			}
			ended := a.scalar(`SELECT count(*) FROM audit_events WHERE action = 'agent_browser_login_ended'`)
			if got, left := a.state(row), a.scalar(logins, a.bob.id); got != "pending" || left != before-1 || ended != 2 {
				t.Fatalf("after the agent signed in itself the row is %s, with %d logins of %d and %d ended", got, left, before-1, ended)
			}
			if code := a.answer(a.bob, a.one, conversation, row, true); code != http.StatusNoContent || a.state(row) != "allowed" {
				t.Fatalf("the owner's own browser answers with %d and the row is %s", code, a.state(row))
			}
		})
	}
}
