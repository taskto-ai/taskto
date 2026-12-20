package routines

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

func (w *runWorld) limitGroup(member int64, models ...string) (leave func()) {
	w.t.Helper()
	service := policytest.Recording(w.db)
	group := policytest.Group(w.t, w.db, w.ws, "Team", member)
	policytest.GroupModels(w.t, service, w.ws, w.ann, group, models...)
	w.svc.SetPolicy(service)
	return func() { policytest.Leave(w.t, w.db, group, member) }
}

func wantDenial(t *testing.T, err error) {
	t.Helper()
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeAgentPolicyModelDenied || api.Status != http.StatusForbidden || api.Params["reason"] != "model_not_allowed" {
		t.Fatalf("err = %v, want a denial", err)
	}
}

func TestARoutineOnAModelTheOwnersGroupDoesNotAllowIsRefusedWhenSavedAndWhenChanged(t *testing.T) {
	w := newRunWorld(t)
	leave := w.limitGroup(w.ann, "acme/inst")
	in := input("Limited")
	in.Model = Model{Provider: "acme", ModelID: "other"}

	_, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	wantDenial(t, err)
	if got := policytest.Denials(t, w.db, w.ann, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("denials = %d, want 1", got)
	}
	in.Model = Model{Provider: "acme", ModelID: "inst"}
	r, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	if err != nil {
		t.Fatal(err)
	}
	denied := Model{Provider: "acme", ModelID: "other"}
	_, err = w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Model: &denied})
	wantDenial(t, err)
	if got := policytest.Denials(t, w.db, w.ann, agentpolicy.ReasonModel); got != 2 {
		t.Fatalf("denials = %d, want 2", got)
	}
	if _, err := w.svc.Create(context.Background(), w.ws, w.bob, withModel(input("Other person"), denied)); err != nil {
		t.Fatalf("a person in no group: %v", err)
	}
	leave()
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Model: &denied}); err != nil {
		t.Fatalf("after leaving the group: %v", err)
	}
}

func withModel(in Input, m Model) Input {
	in.Model = m
	return in
}

func TestARoutineWithoutAModelSkipsModelsTheOwnersGroupDoesNotAllow(t *testing.T) {
	w := newRunWorld(t)
	w.offer(choice("acme", providers.ScopeInstance, "blocked"), choice("backup", providers.ScopeInstance, "fine"))
	w.limitGroup(w.ann, "backup/fine")
	w.create(w.ann, "Default")
	w.at(firstDue)
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: "backup", ModelID: "fine"})
	if got := policytest.AllDenials(t, w.db); got != 0 {
		t.Fatalf("skipping a model recorded %d denials", got)
	}
}
