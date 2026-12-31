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
	"taskto.ai/taskto/internal/budgets"
	"taskto.ai/taskto/internal/providers"
)

func (w *runWorld) allowOnly(workspace, admin int64, models ...string) {
	w.t.Helper()
	w.savePolicy(workspace, admin, []string{}, models)
}

func (w *runWorld) denyClass(class string) {
	w.t.Helper()
	w.savePolicy(w.ws, w.ann, []string{class}, []string{})
}

func (w *runWorld) savePolicy(workspace, admin int64, denied, models []string) {
	w.t.Helper()
	service := policytest.Recording(w.db)
	none, off, never := []string{}, false, agentpolicy.AllowAllOwnerMay
	spaces := []agentpolicy.SpaceRef{}
	version := int64(0)
	if _, _, err := service.Save(context.Background(), workspace, admin, agentpolicy.Update{
		Version: &version, DeniedClasses: &denied, ApprovalClasses: &none, AllowedModels: &models, DenyPersonalProviders: &off, DenyPersonalCLILogins: &off, AllowAll: &never, DeniedSpaces: &spaces,
	}); err != nil {
		w.t.Fatal(err)
	}
	w.svc.SetPolicy(service)
}

func TestARoutineWithADeniedModelCannotBeSavedAndFailsWithTheCodeWhenItRuns(t *testing.T) {
	w := newRunWorld(t)
	w.allowOnly(w.ws, w.ann, "acme/inst")

	in := input("Denied")
	in.Model = Model{Provider: "acme", ModelID: "other"}
	_, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeAgentPolicyModelDenied || api.Status != http.StatusForbidden || api.Params["reason"] != "model_not_allowed" {
		t.Fatalf("create = %v, want a denial", err)
	}
	if got := policytest.Denials(t, w.db, w.ann, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("a refused save recorded %d denials, want 1", got)
	}

	in.Model = Model{Provider: "acme", ModelID: "inst"}
	r, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	if err != nil {
		t.Fatal(err)
	}
	if got := policytest.AllDenials(t, w.db); got != 1 {
		t.Fatalf("an allowed save recorded a denial: %d in all", got)
	}
	w.st.startErr = &agentpolicy.DeniedError{Reason: agentpolicy.ReasonModel}
	w.at(firstDue)
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || apierr.Code(run.code) != apierr.CodeAgentPolicyModelDenied || run.conversation != nil {
		t.Fatalf("run = %+v, want failed with %s", run, apierr.CodeAgentPolicyModelDenied)
	}
	if w.st.submitted != 0 {
		t.Fatal("a prompt was sent")
	}
}

func TestARoutineWithoutAModelSkipsModelsThePolicyDenies(t *testing.T) {
	w := newRunWorld(t)
	w.offer(choice("acme", providers.ScopeInstance, "blocked"), choice("backup", providers.ScopeInstance, "fine"))
	w.allowOnly(w.ws, w.ann, "backup/fine")
	w.create(w.ann, "Default")
	w.at(firstDue)
	w.runDue()
	w.wantModel(agentrt.ModelRef{Provider: "backup", ModelID: "fine"})
	if got := policytest.AllDenials(t, w.db); got != 0 {
		t.Fatalf("skipping a denied default model recorded %d denials", got)
	}
}

func TestAWorkspacesPolicyNeverBindsARoutineOfAnotherWorkspace(t *testing.T) {
	w := newRunWorld(t)
	w.allowOnly(w.ws, w.ann, "acme/inst")

	in := input("Elsewhere")
	in.Model = Model{Provider: "acme", ModelID: "other"}
	if _, err := w.svc.Create(context.Background(), w.other, w.dave, in); err != nil {
		t.Fatalf("a routine of the other workspace: %v", err)
	}
}

type brokenPolicy struct{}

func (brokenPolicy) Admit(context.Context, agentpolicy.Request) (agentpolicy.Decision, error) {
	return agentpolicy.Decision{}, errors.New("the policy can't be read")
}

func TestARoutineIsRefusedWhenThePolicyCannotBeRead(t *testing.T) {
	w := newRunWorld(t)
	w.svc.SetPolicy(brokenPolicy{})
	in := input("Unreadable")
	in.Model = Model{Provider: "acme", ModelID: "inst"}
	if _, err := w.svc.Create(context.Background(), w.ws, w.ann, in); err == nil {
		t.Fatal("a routine was saved while the policy could not be read")
	}
}

func TestARoutineOnAModelDeniedLaterCanStillBePausedRenamedAndEdited(t *testing.T) {
	w := newRunWorld(t)
	in := input("Kept")
	in.Model = Model{Provider: "acme", ModelID: "inst"}
	r, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	if err != nil {
		t.Fatal(err)
	}
	w.allowOnly(w.ws, w.ann, "acme/other")

	title, paused, notify := "Renamed", true, "on_error"
	for _, p := range []Patch{{Title: &title}, {Notify: &notify}, {Paused: &paused}} {
		if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, p); err != nil {
			t.Fatalf("patch %+v of a routine whose model is denied: %v", p, err)
		}
	}
	got, err := w.svc.Get(context.Background(), w.ws, w.ann, r.ID)
	if err != nil || got.Title != title || got.PausedAt == nil || got.Model != in.Model {
		t.Fatalf("routine = %+v, %v", got, err)
	}

	same := in.Model
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Model: &same}); err != nil {
		t.Fatalf("setting the model it already has: %v", err)
	}
	denied := Model{Provider: "acme", ModelID: "elsewhere"}
	_, err = w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Model: &denied})
	var api *apierr.Error
	if !errors.As(err, &api) || api.Code != apierr.CodeAgentPolicyModelDenied {
		t.Fatalf("changing the model to a denied one = %v, want a denial", err)
	}
	if got := policytest.Denials(t, w.db, w.ann, agentpolicy.ReasonModel); got != 1 {
		t.Fatalf("a refused model change recorded %d denials, want 1", got)
	}
	allowed := Model{Provider: "acme", ModelID: "other"}
	if _, err := w.svc.Update(context.Background(), w.ws, w.ann, r.ID, Patch{Model: &allowed}); err != nil {
		t.Fatalf("changing the model to an allowed one: %v", err)
	}
}

func TestARoutineRunRefusedByTheOwnersMonthlyCapFailsWithTheCodeAndSendsNothing(t *testing.T) {
	w := newRunWorld(t)
	r := w.create(w.ann, "Capped")
	w.st.startErr = &budgets.ExceededError{Cap: "1", Currency: "USD", Resets: "2027-01-01"}
	w.at(firstDue)
	w.runDue()
	if run := w.onlyRun(r.ID); run.state != RunFailed || apierr.Code(run.code) != apierr.CodeRoutineBudgetHit || run.conversation != nil {
		t.Fatalf("run = %+v, want failed with %s", run, apierr.CodeRoutineBudgetHit)
	}
	if w.st.submitted != 0 {
		t.Fatal("a prompt was sent")
	}
}
