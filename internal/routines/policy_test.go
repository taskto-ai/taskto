package routines

import (
	"context"
	"errors"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

func (w *runWorld) allowOnly(workspace, admin int64, models ...string) {
	w.t.Helper()
	service := agentpolicy.New(w.db)
	none, off, never := []string{}, false, agentpolicy.AllowAllOwnerMay
	spaces := []agentpolicy.SpaceRef{}
	version := int64(0)
	if _, _, err := service.Save(context.Background(), workspace, admin, agentpolicy.Update{
		Version: &version, DeniedClasses: &none, AllowedModels: &models, DenyPersonalProviders: &off, DenyPersonalCLILogins: &off, AllowAll: &never, DeniedSpaces: &spaces,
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

	in.Model = Model{Provider: "acme", ModelID: "inst"}
	r, err := w.svc.Create(context.Background(), w.ws, w.ann, in)
	if err != nil {
		t.Fatal(err)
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
