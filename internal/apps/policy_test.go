package apps

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
	spendcap "taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/instancelimits"
)

func (w *world) allowOnly(workspace int64, models ...string) {
	w.e.t.Helper()
	service := policytest.Recording(w.e.db)
	none, off := []string{}, false
	keep := agentpolicy.AllowAllOwnerMay
	spaces := []agentpolicy.SpaceRef{}
	version := int64(0)
	if _, _, err := service.Save(context.Background(), workspace, w.owner.id, agentpolicy.Update{
		Version: &version, DeniedClasses: &none, ApprovalClasses: &none, AllowedModels: &models, DenyPersonalProviders: &off, DenyPersonalCLILogins: &off, AllowAll: &keep, DeniedSpaces: &spaces,
	}); err != nil {
		w.e.t.Fatal(err)
	}
	w.e.s.SetPolicy(service)
}

func TestAConsentToADeniedModelIsRefusedWithTheCode(t *testing.T) {
	c := newConsentWorld(t)
	c.allowOnly(c.ws, mine(c.alice, "own")+"/large")

	rec := c.grant(c.alice, mine(c.alice, "own"), "small")
	expect(t, rec, http.StatusForbidden)
	body := decode[map[string]any](t, rec)
	params, _ := body["params"].(map[string]any)
	if body["code"] != string(apierr.CodeAgentPolicyModelDenied) || params["reason"] != "model_not_allowed" {
		t.Fatalf("body = %v", body)
	}
	if c.rows() != 0 || c.audited() != 0 {
		t.Fatalf("%d consents and %d audit rows after a refusal", c.rows(), c.audited())
	}
	if got := policytest.Denials(t, c.e.db, c.alice.id, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("a refused consent recorded %d denials, want 1", got)
	}
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "large"), http.StatusOK)
	if got := policytest.AllDenials(t, c.e.db); got != 1 {
		t.Fatalf("an allowed consent recorded a denial: %d in all", got)
	}
}

func TestAConsentOfAnotherWorkspaceIsNotBoundByThisWorkspacesPolicy(t *testing.T) {
	c := newConsentWorld(t)
	if _, err := c.e.db.Exec(`INSERT INTO memberships (workspace_id, user_id, role) VALUES (?, ?, 'admin') ON CONFLICT (workspace_id, user_id) DO UPDATE SET role = 'admin'`, c.other, c.owner.id); err != nil {
		t.Fatal(err)
	}
	c.allowOnly(c.other, "nothing/useful")
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
}

func TestAnAppTurnOnAModelDeniedAfterConsentFailsWithTheCodeAndSendsNothing(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.allowOnly(a.ws, a.own(a.alice)+"/large")
	a.add(a.alice, "x")
	a.work()
	if e := a.entry(); e.State != StateFailed || e.Code != string(apierr.CodeAgentPolicyModelDenied) {
		t.Fatalf("entry = %+v", e)
	}
	if a.turns.called() != 0 || a.turnRows() != 0 {
		t.Fatalf("%d calls and %d rows for a denied model", a.turns.called(), a.turnRows())
	}
	if got := policytest.Denials(t, a.e.db, a.alice.id, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("a refused app turn recorded %d denials, want 1", got)
	}
}

func TestAnAppTurnRefusedByTheStartIsFailedWithTheCodeAndReleasesItsPlace(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.turns.failNext(&agentpolicy.DeniedError{Reason: agentpolicy.ReasonPersonalProvider})
	a.work()
	if e := a.entry(); e.State != StateFailed || e.Code != string(apierr.CodeAgentPolicyModelDenied) {
		t.Fatalf("entry = %+v", e)
	}
	if a.turnRows() != 0 {
		t.Fatalf("%d rows left by a refusal that sent nothing", a.turnRows())
	}
}

type brokenPolicy struct{}

func (brokenPolicy) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{}, errors.New("the policy can't be read")
}

func TestAnAppTurnIsNotStartedWhenThePolicyCannotBeRead(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.e.s.SetPolicy(brokenPolicy{})
	a.add(a.alice, "x")
	a.work()
	if a.turns.called() != 0 || a.turnRows() != 0 {
		t.Fatalf("%d calls and %d rows while the policy could not be read", a.turns.called(), a.turnRows())
	}
	if e := a.entry(); e.State == StateDone {
		t.Fatalf("entry = %+v", e)
	}
}

func TestAnAppTurnRefusedByTheMonthlyCapIsFailedWithTheCodeAndReleasesItsPlace(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.turns.failNext(&spendcap.ExceededError{Cap: "1", Currency: "USD", Resets: "2027-01-01"})
	a.work()
	if e := a.entry(); e.State != StateFailed || e.Code != string(apierr.CodeBudgetExceeded) {
		t.Fatalf("entry = %+v", e)
	}
	if a.turnRows() != 0 {
		t.Fatalf("%d rows left by a refusal that sent nothing", a.turnRows())
	}
}

func TestAnAppTurnOnAFullInstanceWaitsKeepsItsPlaceFreeAndRunsOnceASlotFrees(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	a.turns.failNext(&instancelimits.FullError{Resource: instancelimits.Turns, Limit: 3})
	a.work()
	e := a.entry()
	if e.State != StatePending || e.Code != string(apierr.CodeInstanceTurnsBusy) || e.Attempts != 0 {
		t.Fatalf("entry = %+v", e)
	}
	if a.turnRows() != 0 {
		t.Fatalf("%d rows left by a turn that did not start", a.turnRows())
	}
	a.later(2 * agentWait)
	a.work()
	a.settle()
	if e := a.entry(); e.State != StateDone || a.turns.conversations() != 1 {
		t.Fatalf("entry = %+v, %d conversations", e, a.turns.conversations())
	}
}

func TestAnAppTurnOnAFullInstanceNeverRunsOutOfAttempts(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.add(a.alice, "x")
	for i := 0; i < maxAttempts+2; i++ {
		a.turns.failNext(&instancelimits.FullError{Resource: instancelimits.Turns, Limit: 3})
		a.work()
		a.later(2 * agentWait)
	}
	if e := a.entry(); e.State != StatePending || e.Code != string(apierr.CodeInstanceTurnsBusy) || e.Attempts != 0 {
		t.Fatalf("entry = %+v", e)
	}
}
