//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"errors"
	"fmt"
	"net/http"
	"net/http/httptest"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/apitypes/nonnull"
	"taskto.ai/taskto/internal/auth"
	"taskto.ai/taskto/internal/cliworker"
)

type holdingLink struct {
	*fakeLink
	paused, refuses bool
	err             error
}

func (h *holdingLink) Holding(context.Context, int64, int64) (bool, bool, error) {
	return h.paused, h.refuses, h.err
}

func (e *turnEnv) agentsPath() string { return fmt.Sprintf("/api/workspaces/%d/computer-agents", e.ws) }

func (e *turnEnv) computerAgents(c *client) ComputerAgents {
	e.t.Helper()
	rec := c.do(http.MethodGet, e.agentsPath()+"?fresh=1", nil)
	expect(e.t, rec, http.StatusOK)
	var out ComputerAgents
	if err := json.Unmarshal(rec.Body.Bytes(), &out); err != nil {
		e.t.Fatal(err)
	}
	nonnull.Require(e.t, out)
	return out
}

func (e *turnEnv) onlyComputer(c *client) AgentComputer {
	e.t.Helper()
	out := e.computerAgents(c)
	if out.Blocked != "" || len(out.Computers) != 1 {
		e.t.Fatalf("computers = %+v", out)
	}
	return out.Computers[0]
}

func agentOf(t *testing.T, c AgentComputer, cli cliworker.CLI) ComputerAgent {
	t.Helper()
	for _, a := range c.Agents {
		if a.CLI == cli {
			return a
		}
	}
	t.Fatalf("no %s in %+v", cli, c)
	return ComputerAgent{}
}

func (c *fakeComputer) installs(clis ...cliworker.CLI) {
	c.mu.Lock()
	defer c.mu.Unlock()
	c.found = map[cliworker.CLI]bool{}
	for _, cli := range clis {
		c.found[cli] = true
	}
}

func TestAComputersAgentsSayWhichAreInstalledAndSignedIn(t *testing.T) {
	e := newTurnEnv(t)
	c, node := e.computer(e.owner.id)
	c.installs(cliworker.Claude, cliworker.Codex)
	c.signedIn(false)

	got := e.onlyComputer(e.owner)
	if got.ID != node || got.Name != "Laptop" || got.State != "ready" {
		t.Fatalf("computer = %+v", got)
	}
	if len(got.Agents) != 3 {
		t.Fatalf("agents = %+v", got.Agents)
	}
	claude := agentOf(t, got, cliworker.Claude)
	if claude.State != "signed_out" || claude.Account != "claude" || claude.Selection != "" || claude.Model != "default" {
		t.Fatalf("claude = %+v", claude)
	}
	if grok := agentOf(t, got, cliworker.Grok); grok.State != "not_installed" {
		t.Fatalf("grok = %+v", grok)
	}

	c.signedIn(true)
	if claude = agentOf(t, e.onlyComputer(e.owner), cliworker.Claude); claude.State != "signed_in" || claude.Selection != "" {
		t.Fatalf("claude = %+v", claude)
	}
	if e.hasRow(e.owner.id, cliworker.Claude, 1) {
		t.Fatal("reading the list saved an account")
	}

	expect(t, e.owner.do(http.MethodPost, base+"/claude/check", map[string]any{"node_id": node}), http.StatusOK)
	claude = agentOf(t, e.onlyComputer(e.owner), cliworker.Claude)
	if want := e.rowOf(e.owner.id, cliworker.Claude, 1).selection(); claude.State != "connected" || want == "" || claude.Selection != want {
		t.Fatalf("claude = %+v, want the selection %q", claude, want)
	}

	if _, err := e.db.Exec(`UPDATE cli_accounts SET state = 'reconnect'`); err != nil {
		t.Fatal(err)
	}
	if claude = agentOf(t, e.onlyComputer(e.owner), cliworker.Claude); claude.State != "reconnect" || claude.Selection != "" {
		t.Fatalf("claude = %+v", claude)
	}
}

func TestAnAccountElsewhereLeavesTheComputerTheNextFreeHandle(t *testing.T) {
	e := newTurnEnv(t)
	e.computer(e.owner.id)
	e.addAccount(e.owner.id, cliworker.Claude, 1, "connected")
	if a := agentOf(t, e.onlyComputer(e.owner), cliworker.Claude); a.Account != "claude-2" || a.Slot != 2 {
		t.Fatalf("claude = %+v", a)
	}
	for slot := 2; slot <= maxSlot; slot++ {
		e.addAccount(e.owner.id, cliworker.Claude, slot, "connected")
	}
	if a := agentOf(t, e.onlyComputer(e.owner), cliworker.Claude); a.State != "no_room" || a.Account != "" {
		t.Fatalf("claude = %+v", a)
	}
}

func TestAComputerThatCantWorkNowSaysWhy(t *testing.T) {
	e := newTurnEnv(t)
	_, node := e.computer(e.owner.id)
	link := &holdingLink{fakeLink: e.link()}
	e.svc.SetNodes(link)
	state := func(want string) AgentComputer {
		t.Helper()
		got := e.onlyComputer(e.owner)
		if got.State != want {
			t.Fatalf("state = %q, want %q", got.State, want)
		}
		return got
	}
	state("ready")
	link.limited.Store(true)
	if !state("ready").Restricted {
		t.Fatal("a restricted computer isn't marked")
	}
	link.paused = true
	state("paused")
	link.paused, link.refuses = false, true
	state("unsafe")
	link.refuses, link.err = false, errors.New("no answer")
	state("unanswered")
	link.err = nil

	remote := link.remotes[node]
	link.set(node, nil)
	if got := state("offline"); got.Restricted {
		t.Fatal("an offline computer is said to be restricted")
	}
	link.set(node, remote)

	if _, err := e.db.Exec(`DELETE FROM node_workspaces`); err != nil {
		t.Fatal(err)
	}
	if got := state("not_here"); len(got.Agents) != 0 {
		t.Fatalf("agents = %+v", got.Agents)
	}
	if _, err := e.db.Exec(`UPDATE nodes SET confirmed_at = NULL, expires_at = ?`, e.svc.clock().UnixMilli()+60_000); err != nil {
		t.Fatal(err)
	}
	state("waiting")
	if _, err := e.db.Exec(`UPDATE nodes SET expires_at = 1`); err != nil {
		t.Fatal(err)
	}
	if got := e.computerAgents(e.owner); len(got.Computers) != 0 {
		t.Fatalf("an expired pairing is listed: %+v", got)
	}
}

func TestAPausedComputerIsNotAskedWhichLoginsItHas(t *testing.T) {
	e := newTurnEnv(t)
	c, _ := e.computer(e.owner.id)
	e.svc.SetNodes(&holdingLink{fakeLink: e.link(), paused: true})
	e.onlyComputer(e.owner)
	if n := c.count("", "/status/"); n != 0 {
		t.Fatalf("a paused computer was asked %d times", n)
	}
}

func TestLoginsAreAskedOfTheComputerOnceWhileFresh(t *testing.T) {
	e := newTurnEnv(t)
	clock := e.clock()
	c, _ := e.computer(e.owner.id)
	c.installs(cliworker.Claude)
	read := func(query string) {
		t.Helper()
		expect(t, e.owner.do(http.MethodGet, e.agentsPath()+query, nil), http.StatusOK)
	}
	asked := func(want int) {
		t.Helper()
		if n := c.count("", "/status/"); n != want {
			t.Fatalf("asked %d times, want %d", n, want)
		}
	}
	read("")
	read("")
	asked(1)
	read("?fresh=1")
	asked(2)
	clock.advance(probeTTL)
	read("")
	asked(3)
}

func TestAnotherPersonNeverSeesOrAsksMyComputer(t *testing.T) {
	e := newTurnEnv(t)
	c, _ := e.computer(e.owner.id)
	if got := e.computerAgents(e.other); len(got.Computers) != 0 {
		t.Fatalf("another person's list = %+v", got)
	}
	if n := len(c.all()); n != 0 {
		t.Fatalf("%d requests reached the owner's computer", n)
	}
	outsider := e.invite(e.owner, e.ws, "outsider@example.com")
	if _, err := e.db.Exec(`DELETE FROM memberships WHERE user_id = ?`, outsider.id); err != nil {
		t.Fatal(err)
	}
	rec := outsider.do(http.MethodGet, e.agentsPath(), nil)
	if rec.Code != http.StatusNotFound && rec.Code != http.StatusForbidden {
		t.Fatalf("an outsider got %d %s", rec.Code, rec.Body)
	}
	if strings.Contains(rec.Body.String(), "Laptop") {
		t.Fatal("an outsider saw the computer's name")
	}
}

func TestTheWorkspaceDecidesWhetherAComputersLoginsAreOffered(t *testing.T) {
	blocked := func(t *testing.T, e *turnEnv, c *fakeComputer, want string) {
		t.Helper()
		got := e.computerAgents(e.owner)
		if got.Blocked != want || len(got.Computers) != 0 {
			t.Fatalf("got %+v, want it blocked by %q", got, want)
		}
		if n := len(c.all()); n != 0 {
			t.Fatalf("%d requests reached the computer", n)
		}
	}
	t.Run("computers are off", func(t *testing.T) {
		e := newTurnEnv(t)
		c, _ := e.computer(e.owner.id)
		if _, err := e.db.Exec(`UPDATE workspaces SET nodes = 'off'`); err != nil {
			t.Fatal(err)
		}
		blocked(t, e, c, "workspace_off")
	})
	t.Run("only shared accounts", func(t *testing.T) {
		e := newTurnEnv(t)
		c, _ := e.computer(e.owner.id)
		if _, err := e.db.Exec(`INSERT INTO cli_workspace_modes (workspace_id, default_mode) VALUES (?, 'shared')`, e.ws); err != nil {
			t.Fatal(err)
		}
		blocked(t, e, c, "shared_only")
	})
	t.Run("coding agents are denied", func(t *testing.T) {
		e := newTurnEnv(t)
		c, _ := e.computer(e.owner.id)
		policy := policytest.Recording(e.db)
		policytest.Put(t, policy, e.ws, e.owner.id, []string{"external"}, "owner_may")
		e.svc.SetPolicy(policy)
		blocked(t, e, c, "policy")
		if n := policytest.AllDenials(t, e.db); n != 0 {
			t.Fatalf("reading the list recorded %d refusals", n)
		}
	})
	t.Run("a model list", func(t *testing.T) {
		e := newTurnEnv(t)
		e.computer(e.owner.id)
		e.limitGroup("cli-claude/sonnet")
		got := e.onlyComputer(e.owner)
		if a := agentOf(t, got, cliworker.Claude); a.State != "signed_in" || a.Model != "sonnet" {
			t.Fatalf("claude = %+v", a)
		}
		if a := agentOf(t, got, cliworker.Codex); a.State != "not_allowed" || a.Model != "" || a.Selection != "" {
			t.Fatalf("codex = %+v", a)
		}
		if n := policytest.AllDenials(t, e.db); n != 0 {
			t.Fatalf("reading the list recorded %d refusals", n)
		}
	})
	t.Run("a policy that can't be read", func(t *testing.T) {
		e := newTurnEnv(t)
		c, _ := e.computer(e.owner.id)
		e.svc.SetPolicy(policytest.Failing{})
		expect(t, e.owner.do(http.MethodGet, e.agentsPath(), nil), http.StatusInternalServerError)
		if n := len(c.all()); n != 0 {
			t.Fatalf("%d requests reached the computer", n)
		}
	})
	t.Run("no computers on this server", func(t *testing.T) {
		e := newTurnEnv(t)
		if got := e.computerAgents(e.owner); got.Blocked != "off" {
			t.Fatalf("got %+v", got)
		}
	})
}

func TestAnAccessTokenIsRefusedTheListOfComputers(t *testing.T) {
	e := newTurnEnv(t)
	e.computer(e.owner.id)
	made := e.owner.do(http.MethodPost, fmt.Sprintf("/api/workspaces/%d/tokens", e.ws), map[string]any{"name": "script"})
	expect(t, made, http.StatusCreated)
	var token struct {
		Secret string `json:"token"`
	}
	if err := json.Unmarshal(made.Body.Bytes(), &token); err != nil || token.Secret == "" {
		t.Fatalf("no token was made: %v", err)
	}
	for name, h := range map[string]http.Handler{"the route": e.h, "the route if it took tokens": auth.AcceptTokens(e.h)} {
		r := httptest.NewRequest(http.MethodGet, e.agentsPath(), nil)
		r.Header.Set("Authorization", "Bearer "+token.Secret)
		rec := httptest.NewRecorder()
		h.ServeHTTP(rec, r)
		if rec.Code != http.StatusForbidden || errorCode(t, rec) != string(apierr.CodeTokenRefused) {
			t.Fatalf("%s: %d %s", name, rec.Code, rec.Body)
		}
	}
}

func TestAntigravityIsNeverOfferedOnAComputer(t *testing.T) {
	e := newTurnEnv(t)
	c, _ := e.computer(e.owner.id)
	c.installs(cliworker.Claude, cliworker.Codex, cliworker.Grok, cliworker.Antigravity)
	for _, a := range e.onlyComputer(e.owner).Agents {
		if !a.CLI.OnComputer() || a.CLI == cliworker.Antigravity || a.CLI == cliworker.OpenCode {
			t.Fatalf("offered %s", a.CLI)
		}
	}
}
