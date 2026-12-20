package conversations

import (
	"fmt"
	"net/http"
	"testing"

	"taskto.ai/taskto/internal/agentpolicy"
	"taskto.ai/taskto/internal/agentpolicy/policytest"
	"taskto.ai/taskto/internal/agentrt"
)

func (e *env) limitGroup(workspace, admin, member int64, models ...string) (leave func()) {
	e.t.Helper()
	service := policytest.Recording(e.db)
	group := policytest.Group(e.t, e.db, workspace, "Team", member)
	policytest.GroupModels(e.t, service, workspace, admin, group, models...)
	e.svc.SetPolicy(service)
	return func() { policytest.Leave(e.t, e.db, group, member) }
}

func TestAMemberWhoseGroupDoesNotAllowAModelIsRefusedWhereverAModelIsChosenOrSent(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	other := e.invite(owner, ws, "other@example.com")
	c := owner.create(ws, nil)
	send := path(ws, fmt.Sprintf("/%d/messages", c.ID))
	one := path(ws, fmt.Sprintf("/%d", c.ID))
	sent, made := len(e.rt.inputs[c.agentID]), len(e.rt.created)
	leave := e.limitGroup(ws, owner.id, owner.id, "backup/b-1")

	denied := map[string]any{"provider": "script", "model_id": "script-1"}
	for name, call := range map[string]func() map[string]any{
		"create": func() map[string]any {
			return decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, ""), map[string]any{"model": denied}))
		},
		"select": func() map[string]any {
			return decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPut, one+"/model", denied))
		},
		"send": func() map[string]any {
			return decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, send, map[string]any{"content": "hi"}))
		},
		"mention": func() map[string]any {
			return decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, send, map[string]any{"content": "@[Scripted](agent:script/script-1) hi"}))
		},
	} {
		t.Run(name, func(t *testing.T) { wantDenied(t, call(), "model_not_allowed") })
	}
	if len(e.rt.inputs[c.agentID]) != sent || len(e.rt.created) != made {
		t.Fatal("something reached the runtime")
	}
	if got := e.modelOf(c); got != defaultModel {
		t.Fatalf("the model is %+v, want it left as it was", got)
	}
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 4)

	otherChat := other.create(ws, nil)
	other.expect(http.StatusAccepted, http.MethodPost, path(ws, fmt.Sprintf("/%d/messages", otherChat.ID)), map[string]any{"content": "hi"})
	e.wantDenials(other.id, agentpolicy.ReasonModel, 0)

	leave()
	owner.expect(http.StatusAccepted, http.MethodPost, send, map[string]any{"content": "back"})
	e.wantDenials(owner.id, agentpolicy.ReasonModel, 4)
}

func TestAChatWithNoModelIsMadeOnAModelTheMembersGroupAllows(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.limitGroup(ws, owner.id, owner.id, "backup/b-1")
	c := owner.create(ws, nil)
	if got := e.modelOf(c); got != (agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}) {
		t.Fatalf("the chat's model is %+v, want the one the group allows", got)
	}
}

func TestAChatWithNoModelIsRefusedWhenTheMembersGroupAllowsNoneOfTheCatalogue(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.limitGroup(ws, owner.id, owner.id, "other/none")
	created := len(e.rt.created)
	wantDenied(t, decode[map[string]any](t, owner.expect(http.StatusForbidden, http.MethodPost, path(ws, ""), map[string]any{})), "model_not_allowed")
	if len(e.rt.created) != created {
		t.Fatal("a conversation was made on a model the group denies")
	}
}

func TestAStartForAMemberWhoseGroupDoesNotAllowTheModelIsRefusedAndSendsNothing(t *testing.T) {
	e := newEnv(t, false)
	owner, ws := e.setup()
	e.limitGroup(ws, owner.id, owner.id, "backup/b-1")
	made, sent := len(e.rt.created), len(e.rt.inputs)
	_, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Prompt: "go", Model: defaultModel, Origin: Origin{Kind: "app", Key: "app:1"}})
	if _, ok := agentpolicy.AsDenied(err); !ok {
		t.Fatalf("a start on a denied model: %v", err)
	}
	if len(e.rt.created) != made || len(e.rt.inputs) != sent {
		t.Fatal("a conversation was made or a prompt sent")
	}
	started, err := e.svc.Start(t.Context(), Start{Workspace: ws, User: owner.id, Prompt: "go", Origin: Origin{Kind: "app", Key: "app:2"}})
	if err != nil {
		t.Fatal(err)
	}
	if got := e.modelOf(started.Conversation); got != (agentrt.ModelRef{Provider: "backup", ModelID: "b-1"}) {
		t.Fatalf("a start with no model is on %+v", got)
	}
}

func TestAChildOnAModelTheOwnersGroupDoesNotAllowIsRefused(t *testing.T) {
	f := newChildEnv(t)
	f.delegate()
	f.limitGroup(f.p.Workspace, f.owner.id, f.owner.id, "backup/b-1")

	if _, err := f.svc.OpenChild(f.t.Context(), f.p, f.sub, f.request("inherits")); err == nil {
		t.Fatal("a child that inherits a denied model was opened")
	} else if _, ok := agentpolicy.AsDenied(err); !ok {
		t.Fatalf("inherits: %v", err)
	}
	named := f.request("named")
	named.Model = agentrt.ModelRef{Provider: "script", ModelID: "script-1"}
	if _, err := f.svc.OpenChild(f.t.Context(), f.p, f.sub, named); err == nil {
		t.Fatal("a child on a named denied model was opened")
	} else if _, ok := agentpolicy.AsDenied(err); !ok {
		t.Fatalf("named: %v", err)
	}
	f.wantDenials(f.owner.id, agentpolicy.ReasonModel, 2)
}

func TestARoutineWaitIsNotResumedOnAModelTheOwnersGroupDoesNotAllow(t *testing.T) {
	for name, allow := range map[string]string{"denied": "backup/b-1", "allowed": "ws%d-main/m1"} {
		t.Run(name, func(t *testing.T) {
			r := newRoutineWait(t)
			r.arm()
			if name == "allowed" {
				allow = fmt.Sprintf(allow, r.ws)
			}
			r.limitGroup(r.ws, r.owner.id, r.owner.id, allow)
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
