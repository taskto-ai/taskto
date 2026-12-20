package apps

import (
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/apierr"
)

func (w *world) limitGroup(workspace int64, member *user, models ...string) (leave func()) {
	w.e.t.Helper()
	service := policytest.Recording(w.e.db)
	group := policytest.Group(w.e.t, w.e.db, workspace, "Team", member.id)
	policytest.GroupModels(w.e.t, service, workspace, w.owner.id, group, models...)
	w.e.s.SetPolicy(service)
	return func() { policytest.Leave(w.e.t, w.e.db, group, member.id) }
}

func TestAConsentToAModelTheWorkspaceAllowsButTheMembersGroupDoesNotIsRefused(t *testing.T) {
	c := newConsentWorld(t)
	c.allowOnly(c.ws, mine(c.alice, "own")+"/large", mine(c.alice, "own")+"/small", mine(c.mallory, "own")+"/small")
	leave := c.limitGroup(c.ws, c.alice, mine(c.alice, "own")+"/large")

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
		t.Fatalf("denials = %d, want 1", got)
	}
	expect(t, c.grant(c.mallory, mine(c.mallory, "own"), "small"), http.StatusOK)
	leave()
	expect(t, c.grant(c.alice, mine(c.alice, "own"), "small"), http.StatusOK)
}

func TestAnAppTurnOnAModelTheMembersGroupDoesNotAllowFailsWithTheCodeAndSendsNothing(t *testing.T) {
	a := newAgentFX(t)
	a.allow(a.alice)
	a.limitGroup(a.ws, a.alice, a.own(a.alice)+"/large")
	a.add(a.alice, "x")
	a.work()
	if e := a.entry(); e.State != StateFailed || e.Code != string(apierr.CodeAgentPolicyModelDenied) {
		t.Fatalf("entry = %+v", e)
	}
	if a.turns.called() != 0 || a.turnRows() != 0 {
		t.Fatalf("%d calls and %d rows for a denied model", a.turns.called(), a.turnRows())
	}
	if got := policytest.Denials(t, a.e.db, a.alice.id, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("denials = %d, want 1", got)
	}
}
