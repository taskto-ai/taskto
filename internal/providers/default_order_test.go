package providers

import (
	"context"
	"fmt"
	"net/http"
	"slices"
	"testing"
)

var openCodeFirst = []CLIProvider{
	{CLI: "opencode", Name: "OpenCode", Models: []ModelChoice{{ID: "default", Name: "OpenCode"}}},
	{CLI: "claude", Name: "Claude Code", Models: []ModelChoice{{ID: "default", Name: "Claude Code"}}},
}

func readyVia(via map[string]Via) Readiness {
	return func(_ context.Context, _, _ int64, choices []Choice) ([]Choice, error) {
		out := make([]Choice, len(choices))
		for i, c := range choices {
			v := Ready
			if via[c.Provider] == "unready" {
				v = Verdict{State: StateNeedsSetup, Reason: ReasonCLINotConnected}
			}
			out[i] = c.With(func(ModelChoice) Verdict { return v })
			out[i].Via = via[c.Provider]
		}
		return out, nil
	}
}

func TestTheOrderOfDefaults(t *testing.T) {
	m := []ModelChoice{{ID: "m"}}
	free := Choice{Provider: "cli-opencode", Scope: ScopeCLI, Models: m, Via: ViaFreeModels}
	operator := Choice{Provider: "gateway", Scope: ScopeInstance, Models: m}
	login := Choice{Provider: "cli-claude", Scope: ScopeCLI, Models: m}
	shared := Choice{Provider: "cli-codex", Scope: ScopeCLI, Models: m, Via: ViaSharedAccount}
	consent := Choice{Provider: "cli-antigravity", Scope: ScopeCLI, Models: m, Via: ViaConsent}
	team := Choice{Provider: "ws1-team", Scope: ScopeWorkspace, Models: m}
	own := Choice{Provider: "u1-own", Scope: ScopeUser, Models: m}
	computer := Choice{Provider: "u1-_computer1", Scope: ScopeComputer, Models: m}
	empty := Choice{Provider: "ws1-empty", Scope: ScopeWorkspace, Models: []ModelChoice{}}
	for _, c := range []struct {
		name    string
		choices []Choice
		want    string
	}{
		{"the operator's model", []Choice{operator, free, login, team, own}, "gateway"},
		{"a person's coding agent login", []Choice{free, login, team, own}, "cli-claude"},
		{"the workspace's shared account", []Choice{free, shared, team}, "cli-codex"},
		{"the workspace's service", []Choice{free, team, own}, "ws1-team"},
		{"the person's own service", []Choice{free, own}, "u1-own"},
		{"a service before an agent that can't ask", []Choice{free, consent, team}, "ws1-team"},
		{"the free models before an agent that can't ask", []Choice{free, consent}, "cli-opencode"},
		{"an agent that can't ask, alone", []Choice{consent}, "cli-antigravity"},
		{"nothing connected", []Choice{free, empty, computer}, "cli-opencode"},
	} {
		if d := DefaultOf(c.choices); d == nil || d.Provider != c.want {
			t.Errorf("%s: default = %+v, want %s", c.name, d, c.want)
		}
	}
	if d := DefaultOf([]Choice{computer, empty}); d != nil {
		t.Errorf("a computer's model and an empty account = %+v, want none", d)
	}
}

func (e *env) defaultFor(c *client, ws int64) string {
	e.t.Helper()
	rec := c.do(http.MethodGet, wsPath(ws, "models"), nil)
	expect(e.t, rec, http.StatusOK)
	if d := decode[ModelsReply](e.t, rec).Default; d != nil {
		return d.Provider
	}
	return ""
}

func TestAConnectedServiceIsTheDefaultOfItsOwnWorkspaceAndPersonOnly(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	member := e.invite(owner, ws, "member@example.com", "member")
	other := e.invite(owner, ws, "other@example.com", "member")
	e.modelsFeed("", openCodeFirst)
	e.api.SetReadiness(readyVia(map[string]Via{"cli-opencode": ViaFreeModels, "cli-claude": "unready"}))
	if got := e.defaultFor(member, ws); got != "cli-opencode" {
		t.Fatalf("with nothing connected the default is %q", got)
	}

	mine := decode[Account](t, member.do(http.MethodPost, "/api/me/providers", account("mine", localURL, nil)))
	if got := e.defaultFor(member, ws); got != mine.Provider {
		t.Fatalf("the person's default is %q, want their own service", got)
	}
	if got := e.defaultFor(other, ws); got != "cli-opencode" {
		t.Fatalf("another person's default is %q, want the free models", got)
	}

	team := decode[Account](t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", localURL, nil)))
	for _, c := range []*client{member, other} {
		if got := e.defaultFor(c, ws); got != team.Provider {
			t.Fatalf("the default is %q, want the workspace's service", got)
		}
	}
	second := e.secondWorkspace(other)
	if reply, err := e.api.Models(t.Context(), second, other.id); err != nil || reply.Default == nil || reply.Default.Provider != "cli-opencode" {
		t.Fatalf("another workspace's default = %+v, %v, want the free models", reply.Default, err)
	}
}

func (e *env) secondWorkspace(c *client) int64 {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRow(`INSERT INTO workspaces (name) VALUES ('Second') RETURNING id`).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	if _, err := e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'member')`, id, c.id); err != nil {
		e.t.Fatal(err)
	}
	return id
}

func TestAWorkspaceServiceThePolicyRefusesNeverLeavesTheFreeModelsAsTheDefault(t *testing.T) {
	e := newEnv(t)
	owner, ws := e.setup()
	e.modelsFeed("", openCodeFirst)
	via := map[string]Via{"cli-opencode": ViaFreeModels, "cli-claude": "unready"}
	e.api.SetReadiness(readyVia(via))
	refused := ""
	e.api.SetFilter(func(_ context.Context, _, _ int64, choices []Choice) ([]Choice, error) {
		return slices.DeleteFunc(choices, func(c Choice) bool { return c.Provider == refused }), nil
	})
	own := decode[Account](t, owner.do(http.MethodPost, "/api/me/providers", account("mine", localURL, nil)))
	refused = own.Provider
	if got := e.defaultFor(owner, ws); got != "cli-opencode" {
		t.Fatalf("with a refused personal service the default is %q, want the free models as before", got)
	}
	if reach, err := e.api.Reach(t.Context(), ws, owner.id); err != nil || reach != ReachFreeModels {
		t.Fatalf("reach = %s, %v", reach, err)
	}
	expect(t, owner.do(http.MethodDelete, fmt.Sprintf("/api/me/providers/%d", own.ID), nil), http.StatusNoContent)

	refused = decode[Account](t, owner.do(http.MethodPost, wsPath(ws, "providers"), account("team", localURL, nil))).Provider
	if got := e.defaultFor(owner, ws); got != "" {
		t.Fatalf("with the workspace's service refused the default is %q, want none", got)
	}
	if reach, err := e.api.Reach(t.Context(), ws, owner.id); err != nil || reach != ReachNone {
		t.Fatalf("reach = %s, %v: chats don't start on the free models here", reach, err)
	}

	via["cli-claude"], refused = ViaSharedAccount, "cli-claude"
	expect(t, owner.do(http.MethodDelete, wsPath(ws, fmt.Sprintf("providers/%d", e.onlyAccount())), nil), http.StatusNoContent)
	if got := e.defaultFor(owner, ws); got != "" {
		t.Fatalf("with the workspace's shared account refused the default is %q, want none", got)
	}
}

func (e *env) onlyAccount() int64 {
	e.t.Helper()
	var id int64
	if err := e.db.QueryRow(`SELECT id FROM provider_accounts`).Scan(&id); err != nil {
		e.t.Fatal(err)
	}
	return id
}
