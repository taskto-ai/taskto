//go:build unix

package cliaccounts

import (
	"context"
	"encoding/json"
	"net/http"
	"net/http/httptest"
	"os"
	"path/filepath"
	"slices"
	"strings"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agenttools"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/cliworker"
	"taskto.ai/taskto/internal/cliworker/clitest"
	"taskto.ai/taskto/internal/conversations"
)

func (e *turnEnv) policy(workspace int64, change func(u *agentpolicy.Update)) {
	e.t.Helper()
	service := policytest.Recording(e.db)
	current, err := service.Get(context.Background(), workspace)
	if err != nil {
		e.t.Fatal(err)
	}
	u := agentpolicy.Update{
		Version: &current.Version, DeniedClasses: &current.DeniedClasses, ApprovalClasses: &current.ApprovalClasses, AllowedModels: &current.AllowedModels,
		DenyPersonalProviders: &current.DenyPersonalProviders, DenyPersonalCLILogins: &current.DenyPersonalCLILogins,
		AllowAll: &current.AllowAll, DeniedSpaces: &current.DeniedSpaces,
	}
	change(&u)
	if _, _, err := service.Save(context.Background(), workspace, e.owner.id, u); err != nil {
		e.t.Fatal(err)
	}
	e.svc.SetPolicy(service)
}

func allowModels(models ...string) func(*agentpolicy.Update) {
	return func(u *agentpolicy.Update) { u.AllowedModels = &models }
}

func denyPersonalLogins(u *agentpolicy.Update) {
	on := true
	u.DenyPersonalCLILogins = &on
}

func wantTurnDenied(t *testing.T, code int, body, reason string) {
	t.Helper()
	var got struct {
		Code   string         `json:"code"`
		Params map[string]any `json:"params"`
	}
	if err := json.Unmarshal([]byte(body), &got); err != nil || code != http.StatusForbidden ||
		got.Code != string(apierr.CodeAgentPolicyModelDenied) || got.Params["reason"] != reason {
		t.Fatalf("turn = %d %s, want %s with reason %s", code, body, apierr.CodeAgentPolicyModelDenied, reason)
	}
}

func TestATurnOnAPersonalLoginIsRefusedWhenThePolicyDeniesPersonalLogins(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.policy(e.ws, denyPersonalLogins)

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnDenied(t, code, body, "personal_cli_denied")
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
	if got := policytest.Denials(t, e.db, e.owner.id, agentpolicy.ReasonPersonalCLI); got != 1 {
		t.Fatalf("a refused turn recorded %d denials, want 1", got)
	}
}

func TestATurnOnAModelOutsideTheAllowListIsRefused(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.policy(e.ws, allowModels("cli-codex/default"))

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	wantTurnDenied(t, code, body, "model_not_allowed")

	if got := policytest.Denials(t, e.db, e.owner.id, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("a refused turn recorded %d denials, want 1", got)
	}

	e.policy(e.ws, allowModels("cli-claude/default"))
	if d := done(e.turn(conv, turnBody{Turn: "t2", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
	if got := policytest.AllDenials(t, e.db); got != 1 {
		t.Fatalf("an allowed turn recorded a denial: %d in all", got)
	}
}

func TestAnotherWorkspacesPolicyNeverBindsATurn(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	other := e.secondWorkspace(e.owner)
	if _, err := e.db.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, other, e.owner.id); err != nil {
		t.Fatal(err)
	}
	e.policy(other, func(u *agentpolicy.Update) {
		denyPersonalLogins(u)
		allowModels("cli-codex/default")(u)
	})
	if d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})); d.Status != cliworker.StatusOK {
		t.Fatalf("done = %+v", d)
	}
}

func TestATurnIsRefusedWhenThePolicyCannotBeRead(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	e.svc.SetPolicy(policytest.Failing{})

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "hello"})
	if code != http.StatusInternalServerError {
		t.Fatalf("turn = %d %s", code, body)
	}
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Claude)); len(calls) != 0 {
		t.Fatalf("the CLI ran %d times", len(calls))
	}
}

func TestSwitchingNeverMovesATurnToAnAccountThePolicyDenies(t *testing.T) {
	e, conv, models := limitedClaudeEnv(t, true)
	e.owner.connect(cliworker.Codex)
	e.owner.setSwitching(map[string]any{"queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	e.policy(e.ws, allowModels("cli-claude/default"))

	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Status == cliworker.StatusOK || len(models.refs) != 0 {
		t.Fatalf("done = %+v, model changes %v", d, models.refs)
	}
	if calls := clitest.Calls(t, e.dirs(e.owner.id).Config(cliworker.Codex)); len(calls) != 0 {
		t.Fatalf("a denied account ran %d times", len(calls))
	}
}

func TestSwitchingNeverMovesATurnToAPersonalLoginWhenThePolicyDeniesThem(t *testing.T) {
	e, conv, models := limitedClaudeEnv(t, true)
	e.owner.connect(cliworker.Codex)
	e.owner.setSwitching(map[string]any{"queue": []map[string]any{{"account": "claude"}, {"account": "codex"}}})
	e.policy(e.ws, denyPersonalLogins)

	code, _, body := e.post(conv, "/cli/turn", turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"})
	wantTurnDenied(t, code, body, "personal_cli_denied")
	if len(models.refs) != 0 {
		t.Fatalf("model changes %v", models.refs)
	}
}

func TestSwitchingNeverMovesATurnToAModelThePolicyDenies(t *testing.T) {
	e, conv, models := limitedClaudeEnv(t, true)
	e.provide(mine(e, "api"), "big")
	e.owner.setSwitching(map[string]any{"queue": []map[string]any{{"account": "claude"}, modelEntry(mine(e, "api"), "big")}})
	e.policy(e.ws, allowModels("cli-claude/default"))

	d := done(e.turn(conv, turnBody{Turn: "t1", CLI: "claude", Model: "default", Prompt: "do it"}))
	if d.Continue || len(models.refs) != 0 {
		t.Fatalf("done = %+v, model changes %v", d, models.refs)
	}
}

func TestAModelThePolicyDeniesIsNotQueueable(t *testing.T) {
	e := newTurnEnv(t)
	e.provide(mine(e, "api"), "big")
	ok, err := e.svc.modelQueueable(context.Background(), e.owner.id, mine(e, "api"), "big")
	if err != nil || !ok {
		t.Fatalf("queueable before the policy = %v, %v", ok, err)
	}
	e.policy(e.ws, allowModels("cli-claude/default"))
	ok, err = e.svc.modelQueueable(context.Background(), e.owner.id, mine(e, "api"), "big")
	if err != nil || ok {
		t.Fatalf("queueable under the policy = %v, %v", ok, err)
	}
}

func TestAPersonalAccountTheWorkspaceDeniesCannotBeSelected(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	conv := e.conversation(e.owner)
	p, err := conversations.PrincipalOf(context.Background(), e.db, conv)
	if err != nil {
		t.Fatal(err)
	}
	selection := e.owner.accountByID("claude").Selection
	ok, err := e.svc.CanSelect(context.Background(), p, "cli-claude", "default", selection)
	if err != nil || !ok {
		t.Fatalf("selectable before the policy = %v, %v", ok, err)
	}
	if err := e.svc.AdmitTurn(context.Background(), p, "cli-claude", "default", selection); err != nil {
		t.Fatalf("admitted before the policy: %v", err)
	}
	e.policy(e.ws, denyPersonalLogins)
	ok, err = e.svc.CanSelect(context.Background(), p, "cli-claude", "default", selection)
	if denied, isDenied := agentpolicy.AsDenied(err); ok || !isDenied || denied.Reason != agentpolicy.ReasonPersonalCLI {
		t.Fatalf("selectable under the policy = %v, %v, want the denial", ok, err)
	}
	for _, account := range []string{selection, ""} {
		err = e.svc.AdmitTurn(context.Background(), p, "cli-claude", "default", account)
		if denied, isDenied := agentpolicy.AsDenied(err); !isDenied || denied.Reason != agentpolicy.ReasonPersonalCLI {
			t.Fatalf("a turn on account %q under the policy = %v, want the denial", account, err)
		}
	}
	if err := e.svc.AdmitTurn(context.Background(), p, "script", "x", ""); err != nil {
		t.Fatalf("a provider that is not a CLI: %v", err)
	}
}

func TestAnAllowEverythingConversationAsksAgainAtItsNextTurnUnderANeverPolicy(t *testing.T) {
	e := newAgyTurnEnv(t)
	policy := policytest.Recording(e.db)
	e.svc.SetPolicy(policy)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	ctx := context.Background()
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.AllowAll {
		t.Fatalf("before the policy: %q, %v", got, err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "never")
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.Ask {
		t.Fatalf("under a never policy: %q, %v", got, err)
	}
	var stored string
	if err := e.db.QueryRow(`SELECT cli_permissions FROM conversations WHERE id = ?`, conv).Scan(&stored); err != nil || stored != "allow_all" {
		t.Fatalf("the owner's choice was rewritten instead of capped: %q, %v", stored, err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "owner_may")
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.AllowAll {
		t.Fatalf("after the policy was lifted: %q, %v", got, err)
	}
	e.svc.SetPolicy(policytest.Failing{})
	if got, err := e.svc.conversationPermissions(ctx, conv); err != nil || got != cliworker.Ask {
		t.Fatalf("with an unreadable policy: %q, %v", got, err)
	}
}

func TestAntigravityIsRefusedWithItsOwnCodeUnderANeverPolicy(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	policy := policytest.Recording(e.db)
	e.svc.SetPolicy(policy)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "never")
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	var notice bool
	for _, ev := range events {
		notice = notice || (ev.Type == cliworker.EventNotice && ev.Code == cliworker.NoticeAgentAntigravityDenied)
	}
	if d := done(events); d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "agent policy") || !notice {
		t.Fatalf("done = %+v, notice %v", d, notice)
	}
	if calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("the CLI ran under a never policy: %+v", calls)
	}
	if got := policytest.Denials(t, e.db, e.owner.id, agentpolicy.ReasonAllowAll); got != 1 {
		t.Fatalf("a refused Antigravity turn recorded %d denials, want 1", got)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, nil, "owner_may")
	events = e.turn(conv, turnBody{Turn: "t2", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusOK {
		t.Fatalf("after the policy was lifted: %+v", d)
	}
}

func TestADeniedExternalClassRefusesACodingAgentTurn(t *testing.T) {
	e := newAgyTurnEnv(t)
	e.connectAntigravity(e.owner, agyUsageAt("0.5"))
	policy := policytest.Recording(e.db)
	e.svc.SetPolicy(policy)
	conv := e.conversation(e.owner)
	if _, err := e.db.Exec(`UPDATE conversations SET cli_permissions = 'allow_all' WHERE id = ?`, conv); err != nil {
		t.Fatal(err)
	}
	policytest.Put(t, policy, e.ws, e.owner.id, []string{"external"}, "owner_may")
	events := e.turn(conv, turnBody{Turn: "t1", CLI: "antigravity", Model: agyModel, Prompt: "hello"})
	if d := done(events); d.Status != cliworker.StatusFailed || !strings.Contains(d.Text, "external tools") {
		t.Fatalf("done = %+v", d)
	}
	if got := policytest.Denials(t, e.db, e.owner.id, agentpolicy.ReasonToolClass); got != 1 {
		t.Fatalf("a refused turn recorded %d denials, want 1", got)
	}
	if calls := clitest.Calls(t, e.agyHome(e.owner).Config(cliworker.Antigravity)); len(calls) != 0 {
		t.Fatalf("the CLI ran with external denied: %+v", calls)
	}
}

func TestAComputersAdmissionCapsAllowEverythingByThePolicy(t *testing.T) {
	c := newComputerTools(t)
	policy := agentpolicy.New(c.db)
	c.svc.SetPolicy(policy)
	c.allowAll()
	claims, ok := c.svc.readNodeToolsToken(c.token)
	if !ok {
		t.Fatal("the token is not readable")
	}
	admission := func() string {
		a, err := c.svc.admitNodeRead(context.Background(), claims, c.svc.clock().UnixMilli())
		if err != nil {
			t.Fatal(err)
		}
		return a.permissions
	}
	if got := admission(); got != "allow_all" {
		t.Fatalf("before the policy: %q", got)
	}
	policytest.Put(t, policy, c.ws, c.owner.id, nil, "never")
	if got := admission(); got != "ask" {
		t.Fatalf("under a never policy: %q", got)
	}
}

func TestAComputersLastCheckStopsAllowEverythingThatThePolicyEndedAfterTheAdmission(t *testing.T) {
	c := newComputerTools(t)
	policy := agentpolicy.New(c.db)
	c.svc.SetPolicy(policy)
	c.allowAll()
	admit := c.admit(c.token, c.n.id)
	if w := c.post(admit, c.writeCall("before.md")); !ran(w) {
		t.Fatalf("before the policy: %d %s", w.Code, w.Body)
	}
	changed, _ := c.changeAfterAdmission(admit, 1, func() { policytest.Put(t, policy, c.ws, c.owner.id, nil, "never") })
	if w := c.post(changed, c.writeCall("after.md")); !c.refusedAfterCheck(w) {
		t.Fatalf("a never policy set after the admission: %d %s", w.Code, w.Body)
	}
	if w := c.post(admit, c.readCall("after.md")); ran(w) {
		t.Fatalf("the refused write left a document: %s", w.Body)
	}
}

func TestAComputersChangeIsAdmittedAgainInTheTransactionThatAsksOrClaims(t *testing.T) {
	c := newComputerTools(t)
	admit := c.admit(c.token, c.n.id)
	call := c.writeCall("shared.md")
	id := c.allowed(admit, call)
	gate := c.svc.nodeSpaceGate
	meanwhile := func(ctx context.Context, caller agenttools.Caller, space int64) error {
		c.exec(`INSERT INTO conversation_members (conversation_id, user_id, role, added_by) VALUES (?, ?, 'participant', ?)`, c.conv, c.other.id, c.owner.id)
		return gate(ctx, caller, space)
	}
	for name, try := range map[string]func() *httptest.ResponseRecorder{
		"asking":   func() *httptest.ResponseRecorder { return c.post(admit, c.writeCall("another.md")) },
		"claiming": func() *httptest.ResponseRecorder { return c.postApproved(admit, call, id) },
	} {
		c.exec(`DELETE FROM conversation_members WHERE conversation_id = ?`, c.conv)
		c.svc.SetNodeSpaceGate(meanwhile)
		w := try()
		c.svc.SetNodeSpaceGate(gate)
		if code, _ := structured(w); ran(w) || code != string(errToolsConversation.Code) {
			t.Errorf("%s in a conversation shared after the first admission: %d %s", name, w.Code, w.Body)
		}
	}
	if n, state := c.approvalRows(), c.state(id); n != 1 || state != "allowed" {
		t.Fatalf("%d questions, and the allowed one is %q", n, state)
	}
}

func TestAClassThatNeedsApprovalIsAskedOnAComputerBeforeAnyRun(t *testing.T) {
	c := newComputerTools(t)
	policy := policytest.Recording(c.db)
	c.svc.SetPolicy(policy)
	admit := c.admit(c.token, c.n.id)
	call := diskWrite(c.n.id, "plan.md")
	policytest.PutApprovals(t, policy, c.ws, c.owner.id, nil, []string{"computer"}, "owner_may")
	w := c.post(admit, call)
	code, id := structured(w)
	if ran(w) || code != string(apierr.CodeNodeToolApproval) || !validApprovalID(id) || strings.Contains(w.Body.String(), string(apierr.CodeAgentApprovalUnavailable)) {
		t.Fatalf("a class needing approval on a computer: %d %s", w.Code, w.Body)
	}
	if n := c.count(`SELECT count(*) FROM node_tool_approvals`); n != 1 {
		t.Fatalf("the question left %d approval rows", n)
	}
	if _, err := os.Stat(filepath.Join(c.disk.dir, "plan.md")); err == nil {
		t.Fatal("the write ran")
	}
	policytest.PutApprovals(t, policy, c.ws, c.owner.id, nil, nil, "owner_may")
	if w := c.post(admit, call); strings.Contains(w.Body.String(), string(apierr.CodeAgentApprovalUnavailable)) {
		t.Fatalf("after the requirement was lifted: %d %s", w.Code, w.Body)
	}
}

func TestADeniedClassAsksNoApprovalOnAComputer(t *testing.T) {
	c := newComputerTools(t)
	policy := policytest.Recording(c.db)
	c.svc.SetPolicy(policy)
	admit := c.admit(c.token, c.n.id)
	call := diskWrite(c.n.id, "plan.md")
	policytest.Put(t, policy, c.ws, c.owner.id, []string{"computer"}, "owner_may")
	w := c.post(admit, call)
	if ran(w) || !strings.Contains(w.Body.String(), string(apierr.CodeAgentToolDenied)) {
		t.Fatalf("a denied class on a computer: %d %s", w.Code, w.Body)
	}
	if code, id := structured(w); code == string(apierr.CodeNodeToolApproval) || id != "" {
		t.Fatalf("the owner was asked to approve a call that can never run: %d %s", w.Code, w.Body)
	}
	if n := c.count(`SELECT count(*) FROM node_tool_approvals`); n != 0 {
		t.Fatalf("a denied call left %d approval rows", n)
	}
	if got := policytest.Denials(t, c.db, c.owner.id, agentpolicy.ReasonToolClass); got != 1 {
		t.Fatalf("a refused computer call recorded %d denials, want 1", got)
	}
	c.svc.SetPolicy(policytest.Failing{})
	w = c.post(admit, call)
	if ran(w) || c.count(`SELECT count(*) FROM node_tool_approvals`) != 0 {
		t.Fatalf("an unreadable policy: %d %s", w.Code, w.Body)
	}
	c.svc.SetPolicy(policy)
	policytest.Put(t, policy, c.ws, c.owner.id, nil, "owner_may")
	c.ask(admit, call)
}

func TestOfferedCLIModelsFollowThePolicyOfThePersonsAccounts(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	ctx := context.Background()
	all := cliChoices(cliworker.Claude, cliworker.Codex)

	got, err := e.svc.PermitChoices(ctx, e.ws, e.owner.id, all)
	if err != nil || !slices.Equal(providerIDs(got), []string{"cli-claude", "cli-codex"}) {
		t.Fatalf("with no policy: %v, %v", providerIDs(got), err)
	}

	e.policy(e.ws, denyPersonalLogins)
	got, err = e.svc.PermitChoices(ctx, e.ws, e.owner.id, all)
	if err != nil || !slices.Equal(providerIDs(got), []string{"cli-codex"}) {
		t.Fatalf("with personal logins denied: %v, %v: the connected personal login is hidden and a CLI the person has not connected stays to be set up", providerIDs(got), err)
	}
	if n := policytest.AllDenials(t, e.db); n != 0 {
		t.Fatalf("listing recorded %d denials", n)
	}

	e.policy(e.ws, allowModels("cli-codex/default"))
	got, err = e.svc.PermitChoices(ctx, e.ws, e.owner.id, all)
	if err != nil || !slices.Equal(providerIDs(got), []string{"cli-codex"}) {
		t.Fatalf("with one model allowed: %v, %v", providerIDs(got), err)
	}
}

func TestAnotherWorkspacesPolicyNeverFiltersTheOfferedCLIModels(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	other := e.secondWorkspace(e.owner)
	if _, err := e.db.Exec(`UPDATE memberships SET role = 'admin' WHERE workspace_id = ? AND user_id = ?`, other, e.owner.id); err != nil {
		t.Fatal(err)
	}
	e.policy(other, denyPersonalLogins)
	got, err := e.svc.PermitChoices(context.Background(), e.ws, e.owner.id, cliChoices(cliworker.Claude))
	if err != nil || !slices.Equal(providerIDs(got), []string{"cli-claude"}) {
		t.Fatalf("offered %v, %v", providerIDs(got), err)
	}
}

func TestAnUnreadablePolicyFailsTheOfferedCLIModels(t *testing.T) {
	e := newTurnEnv(t)
	e.owner.connect(cliworker.Claude)
	e.svc.SetPolicy(policytest.Failing{})
	got, err := e.svc.PermitChoices(context.Background(), e.ws, e.owner.id, cliChoices(cliworker.Claude))
	if err == nil || got != nil {
		t.Fatalf("offered %v, %v", providerIDs(got), err)
	}
}
