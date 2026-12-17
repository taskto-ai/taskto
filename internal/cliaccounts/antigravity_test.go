//go:build unix

package cliaccounts

import (
	"context"
	"fmt"
	"net/http"
	"path/filepath"
	"slices"
	"strings"
	"testing"
	"time"

	"taskto.ai/taskto/internal/audit"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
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
	if len(offered) != 12 || offered[0] != "default" || offered[1] != agyModel {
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

func TestAntigravityUnreadableUsageClearsAStoredExhaustedLimit(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0"))
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})); !d.Limited {
		t.Fatalf("done = %+v", d)
	}
	acct := e.owner.accountByID("antigravity")
	if limited, _ := limitedUntil(cliworker.Antigravity, agyModel, acct.Limits, acct.LimitsAt, time.Now()); !limited {
		t.Fatalf("the exhausted reading was not stored: %+v", acct.Limits)
	}
	clitest.WriteScenario(t, e.agyHome(e.owner).Config(cliworker.Antigravity), clitest.Scenario{Usage: "quota: 12%"})
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "antigravity", Model: agyModel, Prompt: "hello"})); d.Limited || d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	acct = e.owner.accountByID("antigravity")
	if limited, _ := limitedUntil(cliworker.Antigravity, agyModel, acct.Limits, acct.LimitsAt, time.Now()); limited {
		t.Fatalf("an unreadable reading left the old exhausted window in force: %+v", acct.Limits)
	}
}

func TestSwitchingIntoAntigravityNamesItsOwnDefaultModel(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	clitest.WriteScenario(t, e.dirs(e.owner.id).Config(cliworker.Claude), clitest.Scenario{Fail: "You've hit your usage limit · resets 3pm"})
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	clitest.WriteScenario(t, e.agyHome(e.owner).Config(cliworker.Antigravity), clitest.Scenario{Usage: agyUsageAt("0.5"), Models: "gemini-4-neon-high  Neon\ngemini-pro-orchestrator  Orchestrator\ngemini-4-hydrogen-medium  Hydrogen\n"})
	e.owner.setSwitching(map[string]any{"enabled": true, "queue": []map[string]any{{"account": "claude"}, {"account": "antigravity"}}})
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	d := done(e.turn(conv, limitedBody))
	if d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity))
	if len(calls) != 1 || !contains(calls[0].Args, "--model", "gemini-4-neon-high") {
		t.Fatalf("Antigravity did not run on the first model its own catalog offers: %+v", calls)
	}
}

func TestAModelSwitchIntoAnotherCLIWritesThatCLIsOwnDefault(t *testing.T) {
	e := newAgyTurnEnv(t)
	models := &modelCalls{revision: startRevision}
	e.svc.SetModelWriter(models.writer())
	for _, to := range []cliworker.CLI{cliworker.Antigravity, cliworker.Codex} {
		rev := models.revision
		if _, switched, err := e.svc.switchModel(context.Background(), conversations.Principal{}, cliworker.Claude, to, rev); err != nil || !switched {
			t.Fatalf("switch to %s: %v %v", to, switched, err)
		}
	}
	if want := []string{"cli-antigravity/default", "cli-codex/default"}; !slices.Equal(models.refs, want) {
		t.Fatalf("model writes = %v, want %v", models.refs, want)
	}
}

func TestASavedEffortNeverReachesAnAntigravityTurn(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all', effort = 'high' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity)); len(calls) != 1 || effortFlags(calls[0].Args) != "" {
		t.Fatalf("calls = %+v", calls)
	}
}

func TestAntigravityConnectAndDisconnectAreAudited(t *testing.T) {
	e := newAgyTurnEnv(t)
	c := e.owner
	c.startLoginOf("antigravity")
	if rec := c.do(http.MethodPost, base+"/antigravity/login/code", map[string]string{"code": "bad code!"}); rec.Code != http.StatusBadRequest {
		t.Fatalf("a malformed code = %d %s", rec.Code, rec.Body.String())
	}
	if n := e.auditCount(audit.CLIAccountConnected); n != 0 {
		t.Fatalf("a refused code recorded %d connections", n)
	}
	e.connectAntigravity(c, agyUsageAt("0.5"))
	rows := e.events(0, audit.CLIAccountConnected)
	if len(rows) != 1 || rows[0].Details["cli"] != "antigravity" || rows[0].Details["slot"] != float64(1) || strings.Contains(fmt.Sprint(rows[0].Details), "4Abc9XyZ") {
		t.Fatalf("connected events = %+v", rows)
	}
	expect(t, c.do(http.MethodDelete, base+"/antigravity", nil), http.StatusNoContent)
	rows = e.events(0, audit.CLIAccountDisconnected)
	if len(rows) != 1 || rows[0].Details["cli"] != "antigravity" {
		t.Fatalf("disconnected events = %+v", rows)
	}
	expect(t, c.do(http.MethodDelete, base+"/antigravity", nil), http.StatusNoContent)
	if n := e.auditCount(audit.CLIAccountDisconnected); n != 1 {
		t.Fatalf("disconnecting an account that was not connected recorded another event: %d", n)
	}
}

func TestAntigravityIsOneAccountOnTheServerOnly(t *testing.T) {
	e := newAgyTurnEnv(t)
	c := e.owner
	e.connectAntigravity(c, agyUsageAt("0.5"))
	for _, r := range []struct{ method, path string }{
		{http.MethodPost, base + "/antigravity-2/login"}, {http.MethodGet, base + "/antigravity-2/login"},
		{http.MethodPost, base + "/antigravity-9/login/code"}, {http.MethodDelete, base + "/antigravity-3"},
		{http.MethodPatch, base + "/antigravity-2"},
	} {
		var body any
		if r.method == http.MethodPost || r.method == http.MethodPatch {
			body = map[string]any{"label": "x"}
		}
		rec := c.do(r.method, r.path, body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"cli_one_account"`) {
			t.Errorf("%s %s = %d %s", r.method, r.path, rec.Code, rec.Body.String())
		}
	}
	if l := c.list(); len(l.Accounts) != 4 || l.Accounts[3].ID != "antigravity" {
		t.Fatalf("accounts = %+v", l.Accounts)
	}
	rec := c.do(http.MethodPatch, base+"/antigravity", map[string]any{"node_id": 7})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"cli_server_only"`) {
		t.Fatalf("moving it to a computer = %d %s", rec.Code, rec.Body.String())
	}
	if acct := c.accountByID("antigravity"); acct.NodeID != nil || acct.State != Connected {
		t.Fatalf("the refused move changed the account: %+v", acct)
	}
	expect(t, c.do(http.MethodPatch, base+"/antigravity", map[string]any{"label": "Work"}), http.StatusOK)
}

func TestACheckThatReconnectsAnAntigravityAccountIsAudited(t *testing.T) {
	e := newAgyTurnEnv(t)
	c := e.owner
	e.connectAntigravity(c, agyUsageAt("0.5"))
	if n := e.auditCount(audit.CLIAccountConnected); n != 1 {
		t.Fatalf("connected events = %d", n)
	}
	expect(t, c.do(http.MethodPost, base+"/antigravity/check", map[string]any{}), http.StatusOK)
	if n := e.auditCount(audit.CLIAccountConnected); n != 1 {
		t.Fatalf("a check of an account that was already connected recorded %d events", n)
	}
	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'reconnect' WHERE user_id = ? AND cli = 'antigravity'`, c.id); err != nil {
		t.Fatal(err)
	}
	expect(t, c.do(http.MethodPost, base+"/antigravity/check", map[string]any{}), http.StatusOK)
	if acct := c.accountByID("antigravity"); acct.State != Connected {
		t.Fatalf("the check left the account %s", acct.State)
	}
	if n := e.auditCount(audit.CLIAccountConnected); n != 2 {
		t.Fatalf("a check that reconnected the account recorded %d connected events, want 2", n)
	}
	expect(t, c.do(http.MethodPost, base+"/antigravity/check", map[string]any{}), http.StatusOK)
	if n := e.auditCount(audit.CLIAccountConnected); n != 2 {
		t.Fatalf("a second check recorded another event: %d", n)
	}
}

func TestStartingAnAntigravityLoginOnAComputerIsServerOnlyBeforeAnythingElse(t *testing.T) {
	e := newAgyTurnEnv(t)
	for _, body := range []any{map[string]any{"node_id": 7}, map[string]any{"node_id": 1}} {
		rec := e.owner.do(http.MethodPost, base+"/antigravity/login", body)
		if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"cli_server_only"`) {
			t.Fatalf("%v = %d %s", body, rec.Code, rec.Body.String())
		}
	}
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	rec := e.owner.do(http.MethodPost, base+"/antigravity/login", map[string]any{"node_id": 7})
	if rec.Code != http.StatusConflict || !strings.Contains(rec.Body.String(), `"code":"cli_server_only"`) {
		t.Fatalf("with the account connected = %d %s", rec.Code, rec.Body.String())
	}
}
