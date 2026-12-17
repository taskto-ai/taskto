//go:build unix

package cliaccounts

import (
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
)

const agyModel = "gemini-4-hydrogen-medium"

func agyUsageAt(fraction string) string {
	reset := time.Now().Add(48 * time.Hour).UTC().Truncate(time.Second)
	return fmt.Sprintf(`{"gemini-weekly":{"remaining_fraction":%s,"reset_time":%q,"reset_in_seconds":%d}}`,
		fraction, reset.Format(time.RFC3339), int(time.Until(reset).Seconds()))
}

func (e *turnEnv) agyHome(c *client) cliworker.Dirs {
	return e.dirsSlot(c.id, cliworker.Antigravity, "")
}

func (e *turnEnv) connectAntigravity(c *client, usage string) {
	e.t.Helper()
	info := c.startLoginOf("antigravity")
	if info.State != cliworker.LoginWaiting || !info.URLTrusted || !info.NeedsCode {
		e.t.Fatalf("login = %+v", info)
	}
	expect(e.t, c.do(http.MethodPost, base+"/antigravity/login/code", map[string]string{"code": "4Abc9XyZ"}), http.StatusAccepted)
	eventually(e.t, "Antigravity didn't connect", func() bool { return c.accountByID("antigravity").State == Connected })
	clitest.WriteScenario(e.t, e.agyHome(c).Config(cliworker.Antigravity), clitest.Scenario{Usage: usage})
}

func newAgyTurnEnv(t *testing.T) *turnEnv {
	t.Helper()
	return newTurnEnvIn(t, Container, func(c *cliworker.Config) {
		root, err := filepath.EvalSymlinks(filepath.Dir(c.Layout.Root))
		if err != nil {
			t.Fatal(err)
		}
		c.Layout = cliworker.Layout{Root: filepath.Join(root, "cli")}
	})
}

func TestAntigravityIsRefusedWhereEveryoneSharesOneUnixUser(t *testing.T) {
	for _, mode := range []Mode{Local, LocalUnsafe} {
		t.Run(string(mode), func(t *testing.T) {
			e := newTurnEnvIn(t, mode, nil)
			c := e.owner
			if l := c.list(); slices.ContainsFunc(l.Accounts, func(a Account) bool { return a.CLI == cliworker.Antigravity }) || len(l.Accounts) != 3 {
				t.Fatalf("list = %+v", l.Accounts)
			}
			for _, r := range []struct{ method, path string }{
				{http.MethodPost, base + "/antigravity/login"}, {http.MethodGet, base + "/antigravity/login"},
				{http.MethodPost, base + "/antigravity/login/code"}, {http.MethodPost, base + "/antigravity/check"},
				{http.MethodDelete, base + "/antigravity-2"}, {http.MethodPatch, base + "/antigravity"},
			} {
				var body any
				if r.method != http.MethodGet && r.method != http.MethodDelete {
					body = map[string]any{}
				}
				rec := c.do(r.method, r.path, body)
				if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"cli_container_only"`) {
					t.Errorf("%s %s = %d %s", r.method, r.path, rec.Code, rec.Body.String())
				}
			}
			for _, p := range e.svc.Providers() {
				if p.CLI == string(cliworker.Antigravity) {
					t.Errorf("the model picker offers Antigravity in %s mode", mode)
				}
			}
			conv := e.conversation(c)
			code, events, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hi"})
			if code != http.StatusOK || len(events) == 0 || done(events).Status != cliworker.StatusFailed || !strings.Contains(done(events).Text, "Unix user of their own") {
				t.Errorf("turn = %d %s %+v", code, body, events)
			}
		})
	}
}

func TestAntigravityIsOfferedInContainerMode(t *testing.T) {
	e := newAgyTurnEnv(t)
	l := e.owner.list()
	if len(l.Accounts) != 4 || l.Accounts[3].CLI != cliworker.Antigravity || !l.Accounts[3].Available || l.Accounts[3].State != Disconnected {
		t.Fatalf("list = %+v", l.Accounts)
	}
	var offered []string
	for _, p := range e.svc.Providers() {
		if p.CLI == string(cliworker.Antigravity) {
			for _, m := range p.Models {
				offered = append(offered, m.ID)
			}
		}
	}
	if len(offered) != 11 || offered[0] != agyModel {
		t.Fatalf("models = %v", offered)
	}
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
}

func TestAntigravityNeverTakesAWorkspacesSharedLogin(t *testing.T) {
	e := newAgyTurnEnv(t)
	rec := e.owner.do(http.MethodPost, sharedPath(e.ws), map[string]string{"cli": "antigravity", "label": "Team", "base_url": e.proxy.URL, "api_key": sharedKey})
	expect(t, rec, http.StatusBadRequest)
}

func TestAntigravityTurnNeedsTheOwnersConsentForThatConversation(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	conv := e.conversation(e.owner)
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "allow everything") {
		t.Fatalf("done = %+v", d)
	}
	if calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("the CLI ran without consent: %+v", calls)
	}
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	events = e.turn(conv, turnBody{Turn: "t2", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusOK || d.Text != "echo: hello" {
		t.Fatalf("done = %+v", d)
	}
	session := e.sessionOf(conv, "antigravity")
	if session == "" {
		t.Fatal("no session recorded")
	}
	events = e.turn(conv, turnBody{Turn: "t3", CLI: "antigravity", Model: agyModel, Prompt: "again"})
	if d := done(events); d.Status != cliworker.StatusOK {
		t.Fatalf("second turn = %+v", d)
	}
	calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity))
	if len(calls) != 2 || !contains(calls[1].Args, "--conversation", session) {
		t.Fatalf("calls = %+v", calls)
	}
	for _, c := range calls {
		if strings.Contains(strings.Join(c.Env, "\n"), "TASKTO_TOOLS_TOKEN") {
			t.Error("taskto's tools token reached Antigravity")
		}
	}
}

func TestAntigravityLimitIsRecordedWithItsResetAndStopsTheTurn(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0"))
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	if d := done(events); !d.Limited || d.Status != cliworker.StatusFailed {
		t.Fatalf("done = %+v; events %+v", d, events)
	}
	acct := e.owner.accountByID("antigravity")
	if len(acct.Limits) == 0 || acct.Limits[0].Window != "gemini-weekly" || acct.Limits[0].ResetsAt == nil {
		t.Fatalf("limits = %+v", acct.Limits)
	}
	limited, until := limitedUntil(cliworker.Antigravity, agyModel, acct.Limits, acct.LimitsAt, time.Now())
	if !limited || until.IsZero() {
		t.Fatalf("limited = %v until %v", limited, until)
	}
}
