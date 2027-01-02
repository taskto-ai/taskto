package conversations

import (
	"context"
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
	"taskto.ai/taskto/internal/apierr"
	"taskto.ai/taskto/internal/providers"
)

func (e *env) allowOnly(workspace, admin int64, models ...string) {
	e.t.Helper()
	e.setPolicy(workspace, admin, agentpolicy.Update{AllowedModels: &models})
}

func (e *env) setPolicy(workspace, admin int64, in agentpolicy.Update) {
	e.t.Helper()
	service := policytest.Recording(e.db)
	current, err := service.Get(context.Background(), workspace)
	if err != nil {
		e.t.Fatal(err)
	}
	if in.Version == nil {
		in.Version = &current.Version
	}
	if in.DeniedClasses == nil {
		in.DeniedClasses = &current.DeniedClasses
	}
	if in.ApprovalClasses == nil {
		in.ApprovalClasses = &current.ApprovalClasses
	}
	if in.AllowedModels == nil {
		in.AllowedModels = &current.AllowedModels
	}
	if in.DenyPersonalProviders == nil {
		in.DenyPersonalProviders = &current.DenyPersonalProviders
	}
	if in.DenyPersonalCLILogins == nil {
		in.DenyPersonalCLILogins = &current.DenyPersonalCLILogins
	}
	if in.AllowAll == nil {
		in.AllowAll = &current.AllowAll
	}
	if in.DeniedSpaces == nil {
		in.DeniedSpaces = &current.DeniedSpaces
	}
	if _, _, err := service.Save(context.Background(), workspace, admin, in); err != nil {
		e.t.Fatal(err)
	}
	e.svc.SetPolicy(service)
}

func (e *env) denials(user int64, rule agentpolicy.Reason) int64 {
	e.t.Helper()
	return policytest.Denials(e.t, e.db, user, rule)
}

func (e *env) wantDenials(user int64, rule agentpolicy.Reason, want int64) {
	e.t.Helper()
	if got := e.denials(user, rule); got != want {
		e.t.Fatalf("%s denials = %d, want %d", rule, got, want)
	}
}

func wantDenied(t *testing.T, body map[string]any, reason string) {
	t.Helper()
	params, _ := body["params"].(map[string]any)
	if body["code"] != string(apierr.CodeAgentPolicyModelDenied) || params["reason"] != reason {
		t.Fatalf("body = %v, want %s with reason %s", body, apierr.CodeAgentPolicyModelDenied, reason)
	}
}

func TestPolicyRefusesADeniedModelWhenItIsChosen(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.allowOnly(ws, owner.id, "backup/b-1")

	denied := map[string]any{"provider": "script", "model_id": "script-1"}
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, ""), map[string]any{"model": denied})), "model_not_allowed")
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPut, path(ws, fmt.Sprintf("/%d/model", c.ID)), denied)), "model_not_allowed")

	e.wantDenials(owner.id, agentpolicy.ReasonModel, 2)

	owner.expect(http.StatusOK, http.MethodPut, path(ws, fmt.Sprintf("/%d/model", c.ID)), map[string]any{"provider": "backup", "model_id": "b-1"})
	if got := e.modelOf(c); got != (agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}) {
		t.Fatalf("the model is %+v", got)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 2)
}

func TestPolicyRefusesAMentionOfADeniedModel(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, map[string]any{"model": map[string]any{"provider": "backup", "model_id": "b-1"}})
	e.allowOnly(ws, owner.id, "backup/b-1")
	before := len(e.rt.inputs[c.agentID])

	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)),
		map[string]any{"content": "@[Scripted](agent:script/script-1) hello"})), "model_not_allowed")
	if got := e.modelOf(c); got != (agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}) {
		t.Fatalf("the model is %+v, want it unchanged", got)
	}
	if len(e.rt.inputs[c.agentID]) != before {
		t.Fatal("a message was sent")
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 1)
}

func TestAConversationOnAModelDeniedLaterRefusesItsNextMessage(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	send := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "first"})
	sent := len(e.rt.inputs[c.agentID])

	e.allowOnly(ws, owner.id, "backup/b-1")
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, send, map[string]any{"content": "second"})), "model_not_allowed")
	if len(e.rt.inputs[c.agentID]) != sent {
		t.Fatal("the message reached the agent")
	}
	if got := e.modelOf(c); got != defaultModel {
		t.Fatalf("the model is %+v, want it left as it was", got)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 1)

	e.allowOnly(ws, owner.id, "script/script-1")
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "third"})
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 1)
}

func TestPolicyDeniesPersonalProvidersOnSelectionAndSend(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	provider := fmt.Sprintf("u%d-gateway", owner.id)
	put := path(ws, fmt.Sprintf("/%d/model", c.ID))
	owner.expect(http.StatusOK, http.MethodPut, put, map[string]any{"provider": provider, "model_id": "mine"})

	yes := true
	e.setPolicy(ws, owner.id, agentpolicy.Update{DenyPersonalProviders: &yes})
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPut, put, map[string]any{"provider": provider, "model_id": "other"})), "personal_provider_denied")
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})), "personal_provider_denied")
	e.wantDenials(owner.id, agentpolicy.ReasonPersonalProvider, 2)
}

func TestPolicyOfOneWorkspaceNeverBindsAnother(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.workspace(owner)
	e.allowOnly(ws, owner.id, "backup/b-1")

	c := owner.create(other, nil)
	owner.expect(http.StatusAccepted, http.MethodPost, path(other, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})
	owner.expect(http.StatusOK, http.MethodPut, path(other, fmt.Sprintf("/%d/model", c.ID)), map[string]any{"provider": "script", "model_id": "script-1"})
	if _, err := e.svc.Start(context.Background(), Start{Workspace: other, User: owner.id, Origin: Origin{Kind: "routine", Key: "r:1"}, Title: "T", Prompt: "go",
		Model: agentrt.ModelRef{Provider: "script", ModelID: "script-1"}}); err != nil {
		t.Fatal(err)
	}
}

func TestAPolicyThatCannotBeReadRefusesEveryEntryPoint(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	c := owner.create(ws, nil)
	e.svc.SetPolicy(policytest.Failing{})
	before := len(e.rt.inputs[c.agentID])

	owner.expect(http.StatusInternalServerError, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", c.ID)), map[string]any{"content": "hi"})
	owner.expect(http.StatusInternalServerError, http.MethodPut, path(ws, fmt.Sprintf("/%d/model", c.ID)), map[string]any{"provider": "backup", "model_id": "b-1"})
	if len(e.rt.inputs[c.agentID]) != before {
		t.Fatal("a message was sent")
	}
	_, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "a:1"}, Title: "T", Prompt: "go",
		Model: agentrt.ModelRef{Provider: "script", ModelID: "script-1"}})
	if err == nil || len(e.rt.created) != 1 {
		t.Fatalf("start = %v with %d conversations created", err, len(e.rt.created))
	}
}

func TestStartRefusesADeniedModelForRoutinesAndApps(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.allowOnly(ws, owner.id, "backup/b-1")
	created := len(e.rt.created)

	for _, kind := range []string{"routine", "app"} {
		_, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: kind, Key: kind + ":1"}, Title: "T", Prompt: "go",
			Model: agentrt.ModelRef{Provider: "script", ModelID: "script-1"}})
		if denied, ok := agentpolicy.AsDenied(err); !ok || denied.Reason != agentpolicy.ReasonModel {
			t.Fatalf("%s: %v, want a denial", kind, err)
		}
	}
	if len(e.rt.created) != created {
		t.Fatalf("%d conversations were created for refused starts", len(e.rt.created)-created)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 2)
	if _, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "app", Key: "app:3"}, Title: "T", Prompt: "go",
		Model: agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}}); err != nil {
		t.Fatal(err)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 2)
}

func TestAStartWithNoModelIsRefusedBeforeAnythingIsCreatedOrUsesAnAllowedDefault(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.allowOnly(ws, owner.id, "other/none")
	created := len(e.rt.created)

	_, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "routine", Key: "routine:2"}, Title: "T", Prompt: "go"})
	if _, ok := agentpolicy.AsDenied(err); !ok {
		t.Fatalf("a start with no model, whose default the policy denies: %v", err)
	}
	if len(e.rt.created) != created {
		t.Fatalf("%d conversations were created for a refused start", len(e.rt.created)-created)
	}
	var rows int
	if err := e.db.QueryRow(`SELECT count(*) FROM conversations WHERE origin = 'routine:2'`).Scan(&rows); err != nil || rows != 0 {
		t.Fatalf("%d conversation rows for a refused start, %v", rows, err)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 1)

	e.allowOnly(ws, owner.id, "backup/b-1")
	started, err := e.svc.Start(context.Background(), Start{Workspace: ws, User: owner.id, Origin: Origin{Kind: "routine", Key: "routine:3"}, Title: "T", Prompt: "go"})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.rt.models[started.Conversation.agentID]; got != (agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}) {
		t.Fatalf("the start used %+v, want the one model the policy allows", got)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 1)
}

func TestAChatWithNoModelIsMadeOnAModelThePolicyAllows(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.allowOnly(ws, owner.id, "backup/b-1")
	c := owner.create(ws, nil)
	if got := e.modelOf(c); got != (agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}) {
		t.Fatalf("the chat's model is %+v, want the one model the policy allows", got)
	}

	e.allowOnly(ws, owner.id, "other/none")
	created := len(e.rt.created)
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, ""), map[string]any{})), "model_not_allowed")
	if len(e.rt.created) != created {
		t.Fatal("a conversation was made on a model the policy denies")
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 1)
}

type deniedSelection struct {
	testSelection
	reason agentpolicy.Reason
	on     *bool
}

func (d deniedSelection) CanSelect(ctx context.Context, p Principal, provider, model, selection string) (bool, error) {
	if *d.on {
		return false, &agentpolicy.DeniedError{Reason: d.reason}
	}
	return d.testSelection.CanSelect(ctx, p, provider, model, selection)
}

func (d deniedSelection) CheckTurn(_ context.Context, _ Principal, provider, _, _ string) error {
	if *d.on && isCLIProvider(provider) {
		return &agentpolicy.DeniedError{Reason: d.reason}
	}
	return nil
}

func (d deniedSelection) AdmitTurn(context.Context, Principal, string, string, string) error {
	if *d.on {
		return &agentpolicy.DeniedError{Reason: d.reason}
	}
	return nil
}

func TestAPersonalCLILoginThePolicyDeniesIsRefusedWhenChosenAndWhenSentNotAtTheTurn(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	on := false
	e.svc.SetAccountSelector(deniedSelection{testSelection{owner.id}, agentpolicy.ReasonPersonalCLI, &on})
	e.runnable = []providers.Choice{}
	cli := map[string]any{"provider": "cli-claude", "model_id": "default"}
	withAccount := map[string]any{"provider": "cli-claude", "model_id": "default", "account": "claude.1"}
	c := owner.create(ws, map[string]any{"model": cli})
	one := path(ws, fmt.Sprintf("/%d", c.ID))
	sent := len(e.rt.inputs[c.agentID])

	on = true
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPut, one+"/model", withAccount)), "personal_cli_denied")
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPut, one+"/model", cli)), "personal_cli_denied")
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, ""), map[string]any{"model": withAccount})), "personal_cli_denied")
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, one+"/messages", map[string]any{"content": "hi"})), "personal_cli_denied")
	if len(e.rt.inputs[c.agentID]) != sent {
		t.Fatal("a message reached the agent")
	}

	on = false
	owner.expect(http.StatusAccepted, http.MethodPost, one+"/messages", map[string]any{"content": "hi"})
}

func TestAChildOnADeniedModelIsRefused(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	f.allowOnly(f.p.Workspace, f.owner.id, "backup/b-1")

	_, err := f.svc.OpenChild(f.t.Context(), f.p, f.sub, f.request("inherits"))
	if _, ok := agentpolicy.AsDenied(err); !ok {
		t.Fatalf("a child that inherits the parent's model: %v", err)
	}
	named := f.request("named")
	named.Model = agentrt.ModelRef{Provider: "script", ModelID: "script-1"}
	if _, err := f.svc.OpenChild(f.t.Context(), f.p, f.sub, named); err == nil {
		t.Fatal("a child on a named denied model was opened")
	} else if _, ok := agentpolicy.AsDenied(err); !ok {
		t.Fatalf("a child on a named denied model: %v", err)
	}
	f.wantDenials(f.owner.id, agentpolicy.ReasonModel, 2)
	allowed := f.request("allowed")
	allowed.Model = agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}
	if _, err := f.svc.OpenChild(f.t.Context(), f.p, f.sub, allowed); err != nil {
		t.Fatal(err)
	}
	f.wantDenials(f.owner.id, agentpolicy.ReasonModel, 2)
}

func TestARoutineWaitIsNotResumedOnAModelThePolicyDenies(t *testing.T) {
	for name, allow := range map[string]string{"denied": "backup/b-1", "allowed": "ws%d-main/m1"} {
		t.Run(name, func(t *testing.T) {
			r := newRoutineWait(t)
			r.arm()
			if name == "allowed" {
				allow = fmt.Sprintf(allow, r.ws)
			}
			r.allowOnly(r.ws, r.owner.id, allow)
			r.wake()
			if got, want := r.continues(), map[string]int{"denied": 0, "allowed": 1}[name]; got != want {
				t.Fatalf("continues = %d, want %d", got, want)
			}
			if got := policytest.AllDenials(t, r.db); got != 0 {
				t.Fatalf("a wait that was only checked recorded %d denials", got)
			}
		})
	}
}
